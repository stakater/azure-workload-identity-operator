package utils

import (
	"context"
	"errors"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"sigs.k8s.io/controller-runtime/pkg/client"

	wi "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

type AzureIssuerClient struct {
	Issuer               *wi.Issuer
	Credential           *AzureClientCredential
	resourceGroupClient  *armresources.ResourceGroupsClient
	storageClient        *armstorage.AccountsClient
	blobContainersClient *armstorage.BlobContainersClient
}

func NewAzureIssuerClient(credential *AzureClientCredential, issuer *wi.Issuer) (*AzureIssuerClient, error) {

	resourceGroupClient, err := armresources.NewResourceGroupsClient(credential.Credential.SubscriptionID, credential.Credential.Token, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create resource group client: %w", err)
	}

	storageClient, err := armstorage.NewAccountsClient(credential.Credential.SubscriptionID, credential.Credential.Token, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create storage client: %w", err)
	}

	blobContainersClient, err := armstorage.NewBlobContainersClient(credential.Credential.SubscriptionID, credential.Credential.Token, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create blob containers client: %w", err)
	}

	return &AzureIssuerClient{
		Issuer:               issuer,
		Credential:           credential,
		resourceGroupClient:  resourceGroupClient,
		storageClient:        storageClient,
		blobContainersClient: blobContainersClient,
	}, nil
}

func (c *AzureIssuerClient) Delete(ctx context.Context) error {
	resourceGroup, owned, err := c.isResourceGroupExists(ctx)
	if err != nil {
		return fmt.Errorf("failed to check if resource group exists: %w", err)
	}

	if resourceGroup == nil {
		return nil
	}

	if owned {
		poller, err := c.resourceGroupClient.BeginDelete(ctx, c.getResourceGroupName(), nil)
		if err != nil {
			return err
		}
		if _, err = poller.PollUntilDone(ctx, nil); err != nil {
			return err
		}
	}

	storageAccount, owned, err := c.isStorageAccountExists(ctx)
	if err != nil {
		return err
	}

	if storageAccount == nil {
		return nil
	}

	if owned {
		_, err = c.storageClient.Delete(ctx, c.getResourceGroupName(), c.getStorageAccountName(), nil)
		if err != nil {
			return err
		}
	}

	return nil
}

func (c *AzureIssuerClient) CreateOrUpdateResourceGroup(ctx context.Context) (resourceGroup *armresources.ResourceGroup, err error) {
	resourceGroup, owned, err := c.isResourceGroupExists(ctx)
	if err != nil {
		return nil, err
	}

	// If resource group exists and is owned by us, we're good
	if resourceGroup != nil && owned {
		return resourceGroup, nil
	}

	// Resource group doesn't exist, create it
	result, err := c.resourceGroupClient.CreateOrUpdate(ctx, c.getResourceGroupName(), armresources.ResourceGroup{
		Location: to.Ptr(c.Issuer.Spec.Location),
		Tags:     c.getResourceTags(),
	}, nil)
	if err != nil {
		return nil, err
	}

	return &result.ResourceGroup, nil
}

func (c *AzureIssuerClient) CreateStorageAccount(ctx context.Context) (storageAccount *armstorage.Account, err error) {
	storageAccount, owned, err := c.isStorageAccountExists(ctx)
	if err != nil {
		return nil, err
	}

	// If storage account exists and is owned by us, we're good
	if storageAccount != nil && owned {
		return storageAccount, nil
	}

	// Storage account doesn't exist, create it
	poller, err := c.storageClient.BeginCreate(ctx, c.getResourceGroupName(), c.getStorageAccountName(), armstorage.AccountCreateParameters{
		Location: to.Ptr(c.Issuer.Spec.Location),
		Kind:     to.Ptr(armstorage.KindStorageV2),
		SKU: &armstorage.SKU{
			Name: to.Ptr(armstorage.SKUNameStandardLRS),
		},
		Properties: &armstorage.AccountPropertiesCreateParameters{
			AccessTier:             to.Ptr(armstorage.AccessTierHot),
			EnableHTTPSTrafficOnly: to.Ptr(true),
			AllowBlobPublicAccess:  to.Ptr(true),
			MinimumTLSVersion:      to.Ptr(armstorage.MinimumTLSVersionTLS12),
		},
		Tags: c.getResourceTags(),
	}, nil)
	if err != nil {
		return nil, err
	}

	// Wait for the storage account to be fully provisioned before returning
	// This ensures the account is in 'Succeeded' state before we try to create blob containers
	result, err := poller.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, err
	}

	return &result.Account, nil
}

func (c *AzureIssuerClient) CreateBlobContainer(ctx context.Context) (blobContainer *armstorage.BlobContainer, err error) {
	blobContainer, err = c.isBlobContainerExists(ctx)
	if err != nil {
		return nil, err
	}

	if blobContainer != nil {
		return blobContainer, nil
	}

	result, err := c.blobContainersClient.Create(ctx, c.getResourceGroupName(), c.getStorageAccountName(), c.getBlobContainerName(), armstorage.BlobContainer{
		ContainerProperties: &armstorage.ContainerProperties{
			PublicAccess: to.Ptr(armstorage.PublicAccessBlob),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	return &result.BlobContainer, nil
}

func (c *AzureIssuerClient) UploadOIDCDocuments(ctx context.Context, k8sClient client.Client) (err error) {
	discoveryJSON, err := GenerateDiscoveryJSON(c.GetIssuerURL())
	if err != nil {
		return fmt.Errorf("failed to generate discovery document: %w", err)
	}
	err = c.uploadFileToBlob(ctx, ".well-known/openid_configuration", []byte(discoveryJSON))
	if err != nil {
		return fmt.Errorf("failed to upload discovery document: %w", err)
	}

	publicKeyPEM, err := GenerateIssuerPublicKey(ctx, k8sClient, c.Issuer)
	if err != nil {
		return fmt.Errorf("failed to generate public key: %w", err)
	}

	jwksJSON, err := GenerateJWKSJSONFromPEM(ctx, publicKeyPEM)
	if err != nil {
		return fmt.Errorf("failed to generate JWKS document: %w", err)
	}

	err = c.uploadFileToBlob(ctx, "openid/v1/jwks", []byte(jwksJSON))
	if err != nil {
		return fmt.Errorf("failed to upload JWKS document: %w", err)
	}

	return nil
}

func (c *AzureIssuerClient) uploadFileToBlob(ctx context.Context, filePath string, content []byte) error {
	keys, err := c.storageClient.ListKeys(ctx, c.getResourceGroupName(), c.getStorageAccountName(), nil)
	if err != nil {
		return fmt.Errorf("failed to get storage account keys: %w", err)
	}

	if len(keys.Keys) == 0 {
		return fmt.Errorf("no keys found for storage account %s", c.getStorageAccountName())
	}

	// Create blob service URL
	blobServiceURL := fmt.Sprintf("https://%s.blob.core.windows.net/", c.getStorageAccountName())

	// Create blob client using the storage account key
	credential, err := azblob.NewSharedKeyCredential(c.getStorageAccountName(), *keys.Keys[0].Value)
	if err != nil {
		return fmt.Errorf("failed to create shared key credential: %w", err)
	}

	blobClient, err := azblob.NewClientWithSharedKeyCredential(blobServiceURL, credential, nil)
	if err != nil {
		return fmt.Errorf("failed to create blob client: %w", err)
	}

	// Set content type to application/json for OIDC documents per Azure documentation
	contentType := "application/json"
	opts := &azblob.UploadBufferOptions{
		HTTPHeaders: &blob.HTTPHeaders{
			BlobContentType: &contentType,
		},
	}
	_, err = blobClient.UploadBuffer(ctx, c.getBlobContainerName(), filePath, content, opts)
	if err != nil {
		return fmt.Errorf("failed to upload content to blob %s: %w", filePath, err)
	}

	return nil
}

func (c *AzureIssuerClient) GetIssuerURL() string {
	return fmt.Sprintf("https://%s.blob.core.windows.net/%s", c.getStorageAccountName(), c.getBlobContainerName())
}

func (c *AzureIssuerClient) isStorageAccountExists(ctx context.Context) (*armstorage.Account, bool, error) {
	result, err := c.storageClient.GetProperties(ctx, c.getResourceGroupName(), c.getStorageAccountName(), nil)
	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == 404 {
			// Storage account doesn't exist, which is fine
			return nil, false, nil
		}
		return nil, false, err
	}
	return &result.Account, c.matchesIssuerTags(result.Tags), nil
}

func (c *AzureIssuerClient) isBlobContainerExists(ctx context.Context) (*armstorage.BlobContainer, error) {
	result, err := c.blobContainersClient.Get(ctx, c.getResourceGroupName(), c.getStorageAccountName(), c.getBlobContainerName(), nil)
	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == 404 {
			// Blob container doesn't exist, which is fine
			return nil, nil
		}
		return nil, err
	}

	return &result.BlobContainer, nil
}

func (c *AzureIssuerClient) isResourceGroupExists(ctx context.Context) (*armresources.ResourceGroup, bool, error) {
	result, err := c.resourceGroupClient.Get(ctx, c.getResourceGroupName(), nil)
	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == 404 {
			// Resource group doesn't exist, which is fine
			return nil, false, nil
		}
		return nil, false, err
	}

	return &result.ResourceGroup, c.matchesIssuerTags(result.Tags), nil
}

func (c *AzureIssuerClient) getResourceGroupName() string {
	return c.Issuer.Spec.ResourceGroup
}

func (c *AzureIssuerClient) getBlobContainerName() string {
	return c.Issuer.Spec.BlobContainerName
}

func (c *AzureIssuerClient) getStorageAccountName() string {
	return c.Issuer.Spec.StorageAccountName
}

func (c *AzureIssuerClient) getResourceTags() map[string]*string {
	return map[string]*string{
		"issuer-name":      to.Ptr(c.Issuer.Name),
		"issuer-namespace": to.Ptr(c.Issuer.Namespace),
		"owned-by":         to.Ptr("workload-identity-operator"),
	}
}

func (c *AzureIssuerClient) matchesIssuerTags(tags map[string]*string) bool {
	defaultTags := c.getResourceTags()

	for key, value := range defaultTags {
		if tags[key] == nil || *tags[key] != *value {
			return false
		}
	}

	return true
}
