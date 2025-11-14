package utils

import (
	"context"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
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

func NewAzureIssuerClient(credential *AzureClientCredential) (*AzureIssuerClient, error) {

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
		Credential:           credential,
		resourceGroupClient:  resourceGroupClient,
		storageClient:        storageClient,
		blobContainersClient: blobContainersClient,
	}, nil
}

// Find all resources created with the issuer tags
func (c *AzureIssuerClient) GetAllCreatedResources(ctx context.Context) ([]wi.AzureIssuerResource, error) {
	var resources []wi.AzureIssuerResource

	client, err := armresourcegraph.NewClient(c.Credential.Credential.Token, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create resource graph client: %w", err)
	}

	// Build where clauses using getResourceTags
	tagFilters := c.getResourceTags()
	where := ""
	first := true
	for k, v := range tagFilters {
		clause := fmt.Sprintf("tostring(tags[\"%s\"]) == \"%s\"", k, *v)
		if first {
			where = clause
			first = false
		} else {
			where += "\n  and " + clause
		}
	}

	query := fmt.Sprintf("Resources\n| where %s\n| project type, name, resourceGroup, location\n", where)

	resp, err := client.Resources(ctx, armresourcegraph.QueryRequest{
		Subscriptions: []*string{to.Ptr(c.Credential.Credential.SubscriptionID)},
		Query:         to.Ptr(query),
		Options: &armresourcegraph.QueryRequestOptions{
			ResultFormat: to.Ptr(armresourcegraph.ResultFormatObjectArray),
		},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("resource graph query failed: %w", err)
	}

	// Parse results
	switch rows := resp.Data.(type) {
	case []interface{}:
		for _, r := range rows {
			m, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			resources = append(resources, wi.AzureIssuerResource{
				Type:          fmt.Sprint(m["type"]),
				Name:          fmt.Sprint(m["name"]),
				ResourceGroup: fmt.Sprint(m["resourceGroup"]),
				Location:      fmt.Sprint(m["location"]),
			})
		}
	case []map[string]interface{}:
		for _, m := range rows {
			resources = append(resources, wi.AzureIssuerResource{
				Type:          fmt.Sprint(m["type"]),
				Name:          fmt.Sprint(m["name"]),
				ResourceGroup: fmt.Sprint(m["resourceGroup"]),
				Location:      fmt.Sprint(m["location"]),
			})
		}
	default:
		// No results or unexpected format
	}

	return resources, nil
}

func (c *AzureIssuerClient) Delete(ctx context.Context) error {
	exists, owned, err := c.isResourceGroupExists(ctx)
	if err != nil {
		return fmt.Errorf("failed to check if resource group exists: %w", err)
	}

	if exists && owned {
		_, err = c.resourceGroupClient.BeginDelete(ctx, c.getResourceGroupName(), nil)
		if err != nil {
			return fmt.Errorf("failed to delete resource group: %w", err)
		}
		return nil
	}

	exists, owned, err = c.isStorageAccountExists(ctx)
	if err != nil {
		return fmt.Errorf("failed to check if storage account exists: %w", err)
	}

	if exists && owned {
		_, err = c.storageClient.Delete(ctx, c.getResourceGroupName(), c.getStorageAccountName(), nil)
		if err != nil {
			return fmt.Errorf("failed to delete storage account: %w", err)
		}
		return nil
	}

	return nil
}

func (c *AzureIssuerClient) CreateOrUpdateResourceGroup(ctx context.Context, creationPolicy string) error {
	exists, owned, err := c.isResourceGroupExists(ctx)
	if err != nil {
		return err
	}

	if exists && owned {
		return nil
	}

	if exists && creationPolicy == "replace" {
		_, err = c.resourceGroupClient.BeginDelete(ctx, c.getResourceGroupName(), nil)
		if err != nil {
			return err
		}
	}

	_, err = c.resourceGroupClient.CreateOrUpdate(ctx, c.getResourceGroupName(), armresources.ResourceGroup{
		Location: to.Ptr(c.Issuer.Spec.Location),
		Tags:     c.getResourceTags(),
	}, nil)

	return err
}

func (c *AzureIssuerClient) CreateStorageAccount(ctx context.Context, creationPolicy string) error {
	exists, owned, err := c.isStorageAccountExists(ctx)
	if err != nil {
		return err
	}

	if exists && owned {
		return nil
	}

	if exists && creationPolicy == "replace" {
		_, err = c.storageClient.Delete(ctx, c.getResourceGroupName(), c.getStorageAccountName(), nil)
		if err != nil {
			return err
		}
	}

	_, err = c.storageClient.BeginCreate(ctx, c.getResourceGroupName(), c.getStorageAccountName(), armstorage.AccountCreateParameters{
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

	return err
}

func (c *AzureIssuerClient) CreateBlobContainer(ctx context.Context, createPolicy string) error {
	exists, err := c.isBlobContainerExists(ctx)
	if err != nil {
		return err
	}

	if exists && createPolicy == "replace" {
		_, err = c.blobContainersClient.Delete(ctx, c.getResourceGroupName(), c.getStorageAccountName(), c.getBlobContainerName(), nil)
		if err != nil {
			return err
		}
	}

	_, err = c.blobContainersClient.Create(ctx, c.getResourceGroupName(), c.getStorageAccountName(), c.getBlobContainerName(), armstorage.BlobContainer{
		ContainerProperties: &armstorage.ContainerProperties{
			PublicAccess: to.Ptr(armstorage.PublicAccessBlob),
		},
	}, nil)

	return err
}

func (c *AzureIssuerClient) UploadOIDCDocuments(ctx context.Context, k8sClient client.Client) error {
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

	err = c.uploadFileToBlob(ctx, ".well-known/jwks.json", []byte(jwksJSON))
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

	client, err := azblob.NewClientWithSharedKeyCredential(blobServiceURL, credential, nil)
	if err != nil {
		return fmt.Errorf("failed to create blob client: %w", err)
	}

	// Upload the content
	_, err = client.UploadBuffer(ctx, c.getBlobContainerName(), filePath, content, nil)
	if err != nil {
		return fmt.Errorf("failed to upload content to blob %s: %w", filePath, err)
	}

	return nil
}

func (c *AzureIssuerClient) GetIssuerURL() string {
	return fmt.Sprintf("https://%s.blob.core.windows.net/%s", c.getStorageAccountName(), c.getBlobContainerName())
}

func (c *AzureIssuerClient) isStorageAccountExists(ctx context.Context) (bool, bool, error) {
	account, err := c.storageClient.GetProperties(ctx, c.getResourceGroupName(), c.getStorageAccountName(), nil)
	if err != nil {
		return false, false, err
	}
	return true, c.matchesIssuerTags(account.Tags), nil
}

func (c *AzureIssuerClient) isBlobContainerExists(ctx context.Context) (bool, error) {
	_, err := c.blobContainersClient.Get(ctx, c.getResourceGroupName(), c.getStorageAccountName(), c.getBlobContainerName(), nil)
	if err != nil {
		return false, err
	}

	return true, nil
}

func (c *AzureIssuerClient) isResourceGroupExists(ctx context.Context) (bool, bool, error) {
	rg, err := c.resourceGroupClient.Get(ctx, c.getResourceGroupName(), nil)
	if err != nil {
		return false, false, err
	}

	return true, c.matchesIssuerTags(rg.Tags), nil
}

func (c *AzureIssuerClient) getResourceGroupName() string {
	return c.Issuer.Name
}

func (c *AzureIssuerClient) getStorageAccountName() string {
	return c.Issuer.Name
}

func (c *AzureIssuerClient) getBlobContainerName() string {
	return "oidc"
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
