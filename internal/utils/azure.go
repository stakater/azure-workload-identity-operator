package utils

import (
	"context"
	"fmt"
	"os"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// AzureClient wraps Azure SDK clients for resource management
type AzureClient struct {
	credential          azcore.TokenCredential
	subscriptionID      string
	resourceGroupClient *armresources.ResourceGroupsClient
	storageClient       *armstorage.AccountsClient
}

// AzureCredentials represents Azure authentication credentials
type AzureCredentials struct {
	ClientID     string
	ClientSecret string
	TenantID     string
}

// CreationPolicy defines how resources should be created
type CreationPolicy string

const (
	CreationPolicyReplace  CreationPolicy = "replace"
	CreationPolicyOverride CreationPolicy = "override"
)

// StorageConfig holds configuration for storage account creation
type StorageConfig struct {
	StorageAccountName string
	ResourceGroup      string
	Location           string
	BlobContainerName  string
	CreationPolicy     CreationPolicy
}

// GetAzureCredentials retrieves Azure credentials from the secret referenced in the Issuer CR.
// Returns the credentials needed to authenticate with Azure.
func GetAzureCredentials(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer) (*AzureCredentials, error) {
	secretRef := issuer.Spec.AzureCredentialsSecretRef
	namespace := secretRef.Namespace
	if namespace == "" {
		namespace = issuer.Namespace
	}

	secret := &corev1.Secret{}
	key := client.ObjectKey{
		Namespace: namespace,
		Name:      secretRef.Name,
	}

	if err := k8sClient.Get(ctx, key, secret); err != nil {
		return nil, fmt.Errorf("failed to get Azure credentials secret: %w", err)
	}

	// Extract ClientID
	clientID, exists := secret.Data["AZURE_CLIENT_ID"]
	if !exists {
		return nil, fmt.Errorf("AZURE_CLIENT_ID not found in secret %s/%s", namespace, secretRef.Name)
	}

	// Extract ClientSecret
	clientSecret, exists := secret.Data["AZURE_CLIENT_SECRET"]
	if !exists {
		return nil, fmt.Errorf("AZURE_CLIENT_SECRET not found in secret %s/%s", namespace, secretRef.Name)
	}

	// Extract TenantID
	tenantID, exists := secret.Data["AZURE_TENANT_ID"]
	if !exists {
		return nil, fmt.Errorf("AZURE_TENANT_ID not found in secret %s/%s", namespace, secretRef.Name)
	}

	return &AzureCredentials{
		ClientID:     string(clientID),
		ClientSecret: string(clientSecret),
		TenantID:     string(tenantID),
	}, nil
}

// GetSecretValue retrieves a value from a secret
func GetSecretValue(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer, secretRef *workloadidentityv1alpha1.SecretReference) (string, error) {
	namespace := secretRef.Namespace
	if namespace == "" {
		namespace = issuer.Namespace
	}

	secret := &corev1.Secret{}
	key := client.ObjectKey{
		Namespace: namespace,
		Name:      secretRef.Name,
	}

	if err := k8sClient.Get(ctx, key, secret); err != nil {
		return "", fmt.Errorf("failed to get secret: %w", err)
	}

	value, exists := secret.Data[secretRef.Key]
	if !exists {
		return "", fmt.Errorf("key %s not found in secret %s/%s", secretRef.Key, namespace, secretRef.Name)
	}

	return string(value), nil
}

// ResolveValueOrSecretRef resolves a ValueOrSecretRef to a string value
// It can resolve from plain value or secret reference
func ResolveValueOrSecretRef(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer, valueOrRef workloadidentityv1alpha1.ValueOrSecretRef) (string, error) {
	// Check if it's a plain value
	if valueOrRef.Value != nil {
		return *valueOrRef.Value, nil
	}

	// Check if it's a secret reference
	if valueOrRef.SecretRef != nil {
		return GetSecretValue(ctx, k8sClient, issuer, valueOrRef.SecretRef)
	}

	return "", fmt.Errorf("no value or secret reference specified")
}

// NewAzureClient creates a new Azure client using explicit client credentials
func NewAzureClient(tenantID, clientID, clientSecret, subscriptionID string) (*AzureClient, error) {
	cred, err := azidentity.NewClientSecretCredential(tenantID, clientID, clientSecret, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create client secret credential: %w", err)
	}

	resourceGroupClient, err := armresources.NewResourceGroupsClient(subscriptionID, cred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create resource group client: %w", err)
	}

	storageClient, err := armstorage.NewAccountsClient(subscriptionID, cred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create storage client: %w", err)
	}

	return &AzureClient{
		credential:          cred,
		subscriptionID:      subscriptionID,
		resourceGroupClient: resourceGroupClient,
		storageClient:       storageClient,
	}, nil
}

// CreateOrUpdateResourceGroup creates or updates a resource group
func (c *AzureClient) CreateOrUpdateResourceGroup(ctx context.Context, resourceGroupName, location string) error {
	_, err := c.resourceGroupClient.CreateOrUpdate(ctx, resourceGroupName, armresources.ResourceGroup{
		Location: to.Ptr(location),
	}, nil)
	if err != nil {
		return fmt.Errorf("failed to create/update resource group %s: %w", resourceGroupName, err)
	}
	return nil
}

// DeleteResourceGroup deletes a resource group
func (c *AzureClient) DeleteResourceGroup(ctx context.Context, resourceGroupName string) error {
	poller, err := c.resourceGroupClient.BeginDelete(ctx, resourceGroupName, nil)
	if err != nil {
		return fmt.Errorf("failed to begin deletion of resource group %s: %w", resourceGroupName, err)
	}

	_, err = poller.PollUntilDone(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to delete resource group %s: %w", resourceGroupName, err)
	}
	return nil
}

// StorageAccountExists checks if a storage account exists
func (c *AzureClient) StorageAccountExists(ctx context.Context, resourceGroupName, storageAccountName string) (bool, error) {
	_, err := c.storageClient.GetProperties(ctx, resourceGroupName, storageAccountName, nil)
	if err != nil {
		// If we get a 404, the account doesn't exist
		return false, nil
	}
	return true, nil
}

// DeleteStorageAccount deletes a storage account
func (c *AzureClient) DeleteStorageAccount(ctx context.Context, resourceGroupName, storageAccountName string) error {
	_, err := c.storageClient.Delete(ctx, resourceGroupName, storageAccountName, nil)
	if err != nil {
		return fmt.Errorf("failed to delete storage account %s: %w", storageAccountName, err)
	}
	return nil
}

// CreateStorageAccount creates a storage account with the specified configuration
func (c *AzureClient) CreateStorageAccount(ctx context.Context, config StorageConfig) error {
	// Check if storage account exists
	exists, err := c.StorageAccountExists(ctx, config.ResourceGroup, config.StorageAccountName)
	if err != nil {
		return fmt.Errorf("failed to check if storage account exists: %w", err)
	}

	// Handle creation policy
	if config.CreationPolicy == CreationPolicyReplace && exists {
		err = c.DeleteStorageAccount(ctx, config.ResourceGroup, config.StorageAccountName)
		if err != nil {
			return fmt.Errorf("failed to delete existing storage account: %w", err)
		}
		exists = false
	}

	// Create storage account if it doesn't exist
	if !exists {
		poller, err := c.storageClient.BeginCreate(ctx, config.ResourceGroup, config.StorageAccountName, armstorage.AccountCreateParameters{
			Location: to.Ptr(config.Location),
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
		}, nil)
		if err != nil {
			return fmt.Errorf("failed to create storage account %s: %w", config.StorageAccountName, err)
		}
		// Wait for storage account to be fully provisioned
		_, err = poller.PollUntilDone(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to wait for storage account creation: %w", err)
		}
	} else if config.CreationPolicy == CreationPolicyOverride {
		// Update existing storage account
		_, err = c.storageClient.Update(ctx, config.ResourceGroup, config.StorageAccountName, armstorage.AccountUpdateParameters{
			Properties: &armstorage.AccountPropertiesUpdateParameters{
				EnableHTTPSTrafficOnly: to.Ptr(true),
			},
		}, nil)
		if err != nil {
			return fmt.Errorf("failed to update storage account %s: %w", config.StorageAccountName, err)
		}
	}

	return nil
}

// CreateBlobContainer creates a blob container in the storage account
func (c *AzureClient) CreateBlobContainer(ctx context.Context, resourceGroupName, storageAccountName, containerName string) error {
	// Get storage account keys
	keys, err := c.storageClient.ListKeys(ctx, resourceGroupName, storageAccountName, nil)
	if err != nil {
		return fmt.Errorf("failed to get storage account keys: %w", err)
	}

	if len(keys.Keys) == 0 {
		return fmt.Errorf("no keys found for storage account %s", storageAccountName)
	}

	// Create blob service client
	blobClient, err := armstorage.NewBlobContainersClient(c.subscriptionID, c.credential, nil)
	if err != nil {
		return fmt.Errorf("failed to create blob containers client: %w", err)
	}

	// Create container
	_, err = blobClient.Create(ctx, resourceGroupName, storageAccountName, containerName, armstorage.BlobContainer{
		ContainerProperties: &armstorage.ContainerProperties{
			PublicAccess: to.Ptr(armstorage.PublicAccessBlob),
		},
	}, nil)
	if err != nil {
		return fmt.Errorf("failed to create blob container %s: %w", containerName, err)
	}

	return nil
}

// UploadFileToBlob uploads a file to a blob container
func (c *AzureClient) UploadFileToBlob(ctx context.Context, resourceGroupName, storageAccountName, containerName, blobName, filePath string) error {
	// Get storage account keys
	keys, err := c.storageClient.ListKeys(ctx, resourceGroupName, storageAccountName, nil)
	if err != nil {
		return fmt.Errorf("failed to get storage account keys: %w", err)
	}

	if len(keys.Keys) == 0 {
		return fmt.Errorf("no keys found for storage account %s", storageAccountName)
	}

	// Read file content
	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("failed to open file %s: %w", filePath, err)
	}
	defer file.Close()

	// Create blob service URL
	blobServiceURL := fmt.Sprintf("https://%s.blob.core.windows.net/", storageAccountName)

	// Create blob client using the storage account key
	credential, err := azblob.NewSharedKeyCredential(storageAccountName, *keys.Keys[0].Value)
	if err != nil {
		return fmt.Errorf("failed to create shared key credential: %w", err)
	}

	client, err := azblob.NewClientWithSharedKeyCredential(blobServiceURL, credential, nil)
	if err != nil {
		return fmt.Errorf("failed to create blob client: %w", err)
	}

	// Upload the file
	_, err = client.UploadFile(ctx, containerName, blobName, file, nil)
	if err != nil {
		return fmt.Errorf("failed to upload file %s to blob %s: %w", filePath, blobName, err)
	}

	return nil
}

// UploadContentToBlob uploads raw content to a blob (no temp files involved)
func (c *AzureClient) UploadContentToBlob(ctx context.Context, resourceGroupName, storageAccountName, containerName, blobName string, content []byte) error {
	// Get storage account keys
	keys, err := c.storageClient.ListKeys(ctx, resourceGroupName, storageAccountName, nil)
	if err != nil {
		return fmt.Errorf("failed to get storage account keys: %w", err)
	}

	if len(keys.Keys) == 0 {
		return fmt.Errorf("no keys found for storage account %s", storageAccountName)
	}

	// Create blob service URL
	blobServiceURL := fmt.Sprintf("https://%s.blob.core.windows.net/", storageAccountName)

	// Create blob client using the storage account key
	credential, err := azblob.NewSharedKeyCredential(storageAccountName, *keys.Keys[0].Value)
	if err != nil {
		return fmt.Errorf("failed to create shared key credential: %w", err)
	}

	client, err := azblob.NewClientWithSharedKeyCredential(blobServiceURL, credential, nil)
	if err != nil {
		return fmt.Errorf("failed to create blob client: %w", err)
	}

	// Upload the content
	_, err = client.UploadBuffer(ctx, containerName, blobName, content, nil)
	if err != nil {
		return fmt.Errorf("failed to upload content to blob %s: %w", blobName, err)
	}

	return nil
}

// GetIssuerURL returns the issuer URL for the OIDC discovery
func (c *AzureClient) GetIssuerURL(storageAccountName, containerName string) string {
	return fmt.Sprintf("https://%s.blob.core.windows.net/%s", storageAccountName, containerName)
}

// CreateIssuerResources creates all necessary resources for an OIDC issuer
func (c *AzureClient) CreateIssuerResources(ctx context.Context, config StorageConfig) (string, error) {
	// Create or update resource group
	err := c.CreateOrUpdateResourceGroup(ctx, config.ResourceGroup, config.Location)
	if err != nil {
		return "", fmt.Errorf("failed to create resource group: %w", err)
	}

	// Create storage account
	err = c.CreateStorageAccount(ctx, config)
	if err != nil {
		return "", fmt.Errorf("failed to create storage account: %w", err)
	}

	// Create blob container
	err = c.CreateBlobContainer(ctx, config.ResourceGroup, config.StorageAccountName, config.BlobContainerName)
	if err != nil {
		return "", fmt.Errorf("failed to create blob container: %w", err)
	}

	// Return the issuer URL
	issuerURL := c.GetIssuerURL(config.StorageAccountName, config.BlobContainerName)
	return issuerURL, nil
}

// UploadOIDCDocuments uploads OIDC discovery and JWKS documents
func (c *AzureClient) UploadOIDCDocuments(ctx context.Context, config StorageConfig, discoveryDocPath, jwksDocPath string) error {
	// Upload discovery document
	err := c.UploadFileToBlob(ctx, config.ResourceGroup, config.StorageAccountName, config.BlobContainerName, ".well-known/openid_configuration", discoveryDocPath)
	if err != nil {
		return fmt.Errorf("failed to upload discovery document: %w", err)
	}

	// Upload JWKS document
	err = c.UploadFileToBlob(ctx, config.ResourceGroup, config.StorageAccountName, config.BlobContainerName, ".well-known/jwks.json", jwksDocPath)
	if err != nil {
		return fmt.Errorf("failed to upload JWKS document: %w", err)
	}

	return nil
}

// DeleteIssuerResources deletes the storage account associated with an OIDC issuer
// This will also delete all blob containers and blobs within the storage account
func (c *AzureClient) DeleteIssuerResources(ctx context.Context, resourceGroupName, storageAccountName string) error {
	// Check if storage account exists before attempting to delete
	exists, err := c.StorageAccountExists(ctx, resourceGroupName, storageAccountName)
	if err != nil {
		return fmt.Errorf("failed to check if storage account exists: %w", err)
	}

	if !exists {
		// Storage account doesn't exist, nothing to delete
		return nil
	}

	// Delete storage account (this will also delete all containers and blobs within it)
	err = c.DeleteStorageAccount(ctx, resourceGroupName, storageAccountName)
	if err != nil {
		return fmt.Errorf("failed to delete storage account %s: %w", storageAccountName, err)
	}

	return nil
}
