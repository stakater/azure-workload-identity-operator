package utils

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// AzureClient wraps Azure SDK clients for resource management
type AzureClient struct {
	credential           azcore.TokenCredential
	subscriptionID       string
	resourceGroupClient  *armresources.ResourceGroupsClient
	storageClient        *armstorage.AccountsClient
	blobContainersClient *armstorage.BlobContainersClient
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

	blobContainersClient, err := armstorage.NewBlobContainersClient(subscriptionID, cred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create blob containers client: %w", err)
	}

	return &AzureClient{
		credential:           cred,
		subscriptionID:       subscriptionID,
		resourceGroupClient:  resourceGroupClient,
		storageClient:        storageClient,
		blobContainersClient: blobContainersClient,
	}, nil
}

// CreateOrUpdateResourceGroupWithTags creates or updates a resource group with issuer tags
func (c *AzureClient) CreateOrUpdateResourceGroupWithTags(ctx context.Context, resourceGroupName, location, issuerName, issuerNamespace string) error {
	// Check if resource group exists
	rg, err := c.resourceGroupClient.Get(ctx, resourceGroupName, nil)
	if err != nil {
		// Resource group doesn't exist, create it with tags
		tags := createResourceTags(issuerName, issuerNamespace, AzureResourceTypeResourceGroup)
		fmt.Printf("DEBUG: Creating resource group %s with tags: %+v\n", resourceGroupName, tags)

		_, err := c.resourceGroupClient.CreateOrUpdate(ctx, resourceGroupName, armresources.ResourceGroup{
			Location: to.Ptr(location),
			Tags:     tags,
		}, nil)
		if err != nil {
			return fmt.Errorf("failed to create resource group %s: %w", resourceGroupName, err)
		}
		fmt.Printf("DEBUG: Successfully created resource group %s with tags\n", resourceGroupName)
		return nil
	}

	// Resource group exists, check if it has operator tags
	hasOperatorTags := false
	if rg.Tags != nil && rg.Tags[TagOperatorManaged] != nil && *rg.Tags[TagOperatorManaged] == "true" {
		hasOperatorTags = true
	}

	if hasOperatorTags {
		// Resource group already has operator tags, no need to update
		fmt.Printf("DEBUG: Resource group %s already has operator tags, no update needed\n", resourceGroupName)
		return nil
	} else {
		// Resource group exists but has no operator tags, add our tags
		tags := createResourceTags(issuerName, issuerNamespace, AzureResourceTypeResourceGroup)
		fmt.Printf("DEBUG: Resource group %s exists but has no operator tags, adding tags: %+v\n", resourceGroupName, tags)
		_, err = c.resourceGroupClient.CreateOrUpdate(ctx, resourceGroupName, armresources.ResourceGroup{
			Location: to.Ptr(location),
			Tags:     tags,
		}, nil)
		if err != nil {
			return fmt.Errorf("failed to update resource group %s with tags: %w", resourceGroupName, err)
		}
		fmt.Printf("DEBUG: Successfully updated resource group %s with tags\n", resourceGroupName)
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

// CheckStorageAccountNameAvailability checks if a storage account name is available globally
func (c *AzureClient) CheckStorageAccountNameAvailability(ctx context.Context, storageAccountName string) (bool, error) {
	response, err := c.storageClient.CheckNameAvailability(ctx, armstorage.AccountCheckNameAvailabilityParameters{
		Name: to.Ptr(storageAccountName),
		Type: to.Ptr("Microsoft.Storage/storageAccounts"),
	}, nil)
	if err != nil {
		return false, fmt.Errorf("failed to check storage account name availability: %w", err)
	}
	return *response.NameAvailable, nil
}

// FindStorageAccountByName searches for a storage account by name across all resource groups
func (c *AzureClient) FindStorageAccountByName(ctx context.Context, storageAccountName string) (string, error) {
	// List all resource groups first
	rgPager := c.resourceGroupClient.NewListPager(nil)
	for rgPager.More() {
		rgPage, err := rgPager.NextPage(ctx)
		if err != nil {
			return "", fmt.Errorf("failed to list resource groups: %w", err)
		}

		for _, rg := range rgPage.Value {
			if rg.Name == nil {
				continue
			}

			// Check if storage account exists in this resource group
			exists, err := c.StorageAccountExists(ctx, *rg.Name, storageAccountName)
			if err != nil {
				continue // Skip this resource group if there's an error
			}
			if exists {
				return *rg.Name, nil // Found it!
			}
		}
	}

	return "", nil // Not found
}

// CheckStorageAccountOwnership checks if a storage account was created by the same client ID
func (c *AzureClient) CheckStorageAccountOwnership(ctx context.Context, resourceGroupName, storageAccountName, issuerName, issuerNamespace string) (bool, error) {
	// Get storage account properties
	account, err := c.storageClient.GetProperties(ctx, resourceGroupName, storageAccountName, nil)
	if err != nil {
		return false, fmt.Errorf("failed to get storage account properties: %w", err)
	}

	// Check if the storage account has our tags
	if account.Tags == nil {
		return false, nil
	}

	// Use the same tag matching logic as QueryResourcesByIssuer
	return c.matchesIssuerTags(account.Tags, issuerName, issuerNamespace), nil
}

// createStorageAccountParams creates the parameters for storage account creation
func (c *AzureClient) createStorageAccountParams(config StorageConfig, issuerName, issuerNamespace string) armstorage.AccountCreateParameters {
	return armstorage.AccountCreateParameters{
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
		Tags: createResourceTags(issuerName, issuerNamespace, AzureResourceTypeStorageAccount),
	}
}

// CreateStorageAccount creates a storage account with the specified configuration
func (c *AzureClient) CreateStorageAccount(ctx context.Context, config StorageConfig, issuerName, issuerNamespace string) error {
	// Step 1: Check if name is available globally
	available, err := c.CheckStorageAccountNameAvailability(ctx, config.StorageAccountName)
	if err != nil {
		return fmt.Errorf("failed to check name availability: %w", err)
	}

	// If yes, create it
	if available {
		poller, err := c.storageClient.BeginCreate(ctx, config.ResourceGroup, config.StorageAccountName, c.createStorageAccountParams(config, issuerName, issuerNamespace), nil)
		if err != nil {
			return fmt.Errorf("failed to create storage account %s: %w", config.StorageAccountName, err)
		}
		// Wait for storage account to be fully provisioned
		_, err = poller.PollUntilDone(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to wait for storage account creation: %w", err)
		}
		return nil
	}

	// Step 2: Name not available globally, check if it's used in same resource group
	existsInSameRG, err := c.StorageAccountExists(ctx, config.ResourceGroup, config.StorageAccountName)
	if err != nil {
		return fmt.Errorf("failed to check if storage account exists in same resource group: %w", err)
	}

	// If yes, check ownership and update it
	if existsInSameRG {
		// Check if we own this storage account
		owned, err := c.CheckStorageAccountOwnership(ctx, config.ResourceGroup, config.StorageAccountName, issuerName, issuerNamespace)
		if err != nil {
			return fmt.Errorf("failed to check storage account ownership: %w", err)
		}

		if owned {
			// We own it, just update it
			_, err = c.storageClient.Update(ctx, config.ResourceGroup, config.StorageAccountName, armstorage.AccountUpdateParameters{
				Properties: &armstorage.AccountPropertiesUpdateParameters{
					EnableHTTPSTrafficOnly: to.Ptr(true),
				},
			}, nil)
			if err != nil {
				return fmt.Errorf("failed to update storage account %s: %w", config.StorageAccountName, err)
			}
			return nil
		} else {
			// We don't own it, check creation policy
			if config.CreationPolicy == CreationPolicyReplace {
				// Delete and recreate
				err = c.DeleteStorageAccount(ctx, config.ResourceGroup, config.StorageAccountName)
				if err != nil {
					return fmt.Errorf("failed to delete existing storage account: %w", err)
				}
				// Recreate it
				poller, err := c.storageClient.BeginCreate(ctx, config.ResourceGroup, config.StorageAccountName, c.createStorageAccountParams(config, issuerName, issuerNamespace), nil)
				if err != nil {
					return fmt.Errorf("failed to create storage account %s: %w", config.StorageAccountName, err)
				}
				_, err = poller.PollUntilDone(ctx, nil)
				if err != nil {
					return fmt.Errorf("failed to wait for storage account creation: %w", err)
				}
				return nil
			} else {
				return fmt.Errorf("storage account %s exists but was not created by issuer %s/%s, use CreationPolicyReplace to force recreation", config.StorageAccountName, issuerNamespace, issuerName)
			}
		}
	}

	// Step 3: Not in same RG, check if we created it elsewhere
	foundRG, err := c.FindStorageAccountByName(ctx, config.StorageAccountName)
	if err != nil {
		return fmt.Errorf("failed to search for storage account by name: %w", err)
	}

	if foundRG == "" {
		// This shouldn't happen since availability check said it's not available
		return fmt.Errorf("storage account name %s is not available but not found in any resource group", config.StorageAccountName)
	}

	// Check if we created it
	owned, err := c.CheckStorageAccountOwnership(ctx, foundRG, config.StorageAccountName, issuerName, issuerNamespace)
	if err != nil {
		return fmt.Errorf("failed to check storage account ownership: %w", err)
	}

	// If no, return error
	if !owned {
		return fmt.Errorf("storage account %s exists in resource group %s but was not created by issuer %s/%s, use CreationPolicyReplace to force recreation", config.StorageAccountName, foundRG, issuerNamespace, issuerName)
	}

	// If yes, we move it to the correct resource group and update it
	// Since we own it, we can move it regardless of creation policy
	// Delete from the other resource group
	err = c.DeleteStorageAccount(ctx, foundRG, config.StorageAccountName)
	if err != nil {
		return fmt.Errorf("failed to delete storage account from resource group %s: %w", foundRG, err)
	}

	// Create in our target resource group
	poller, err := c.storageClient.BeginCreate(ctx, config.ResourceGroup, config.StorageAccountName, c.createStorageAccountParams(config, issuerName, issuerNamespace), nil)
	if err != nil {
		return fmt.Errorf("failed to create storage account %s: %w", config.StorageAccountName, err)
	}
	_, err = poller.PollUntilDone(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to wait for storage account creation: %w", err)
	}
	return nil
}

// CreateBlobContainer creates a blob container in the storage account
func (c *AzureClient) CreateBlobContainer(ctx context.Context, resourceGroupName, storageAccountName, containerName, issuerName, issuerNamespace string) error {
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

// DeleteBlobContainer deletes a blob container
func (c *AzureClient) DeleteBlobContainer(ctx context.Context, resourceGroupName, storageAccountName, containerName string) error {
	_, err := c.blobContainersClient.Delete(ctx, resourceGroupName, storageAccountName, containerName, nil)
	if err != nil {
		return fmt.Errorf("failed to delete blob container %s: %w", containerName, err)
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
func (c *AzureClient) CreateIssuerResources(ctx context.Context, config StorageConfig, issuerName, issuerNamespace string) (string, error) {
	// Create or update resource group
	err := c.CreateOrUpdateResourceGroupWithTags(ctx, config.ResourceGroup, config.Location, issuerName, issuerNamespace)
	if err != nil {
		return "", fmt.Errorf("failed to create resource group: %w", err)
	}

	// Create storage account with retry logic for conflicts
	err = c.CreateStorageAccount(ctx, config, issuerName, issuerNamespace)
	if err != nil {
		return "", fmt.Errorf("failed to create storage account: %w", err)
	}

	// Create blob container
	err = c.CreateBlobContainer(ctx, config.ResourceGroup, config.StorageAccountName, config.BlobContainerName, issuerName, issuerNamespace)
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

// GenerateUniqueStorageAccountName generates a unique storage account name with availability checking
// Always creates a unique name using wiissuer<hash> format
func (c *AzureClient) GenerateUniqueStorageAccountName(ctx context.Context, name, namespace string) (string, error) {
	baseName := DefaultStorageAccountName

	// Check if the base name is available
	available, err := c.CheckStorageAccountNameAvailability(ctx, baseName)
	if err != nil {
		return "", fmt.Errorf("failed to check name availability: %w", err)
	}

	if available {
		return baseName, nil
	}

	// If not available, try with a suffix (keeping wiissuer prefix)
	// Format: wiissuer<hash><suffix> where total length <= 24
	for i := 1; i <= 99; i++ {
		suffix := fmt.Sprintf("%d", i)
		// Start with base name and truncate to fit suffix
		candidateName := baseName
		maxBaseLength := 24 - len(suffix)
		if len(candidateName) > maxBaseLength {
			candidateName = candidateName[:maxBaseLength]
		}
		candidateName += suffix

		available, err := c.CheckStorageAccountNameAvailability(ctx, candidateName)
		if err != nil {
			return "", fmt.Errorf("failed to check name availability for %s: %w", candidateName, err)
		}

		if available {
			return candidateName, nil
		}
	}

	return "", fmt.Errorf("unable to generate unique storage account name after 99 attempts")
}

// DefaultStorageAccountName is the constant storage account name used for all issuers
// This allows multiple issuers to share the same storage account
const DefaultStorageAccountName = "wiissuer"

// Resource tagging constants
const (
	TagOperatorManaged = "workload-identity-operator"
	TagIssuerName      = "issuer-name"
	TagIssuerNamespace = "issuer-namespace"
	TagResourceType    = "resource-type"
)

// AzureResourceType constants for tracking resource types
const (
	AzureResourceTypeResourceGroup  = "ResourceGroup"
	AzureResourceTypeStorageAccount = "StorageAccount"
	AzureResourceTypeBlobContainer  = "BlobContainer"
)

// createResourceTags creates consistent tags for all resources created by the operator
func createResourceTags(issuerName, issuerNamespace, resourceType string) map[string]*string {
	return map[string]*string{
		TagOperatorManaged: to.Ptr("true"),
		TagIssuerName:      to.Ptr(issuerName),
		TagIssuerNamespace: to.Ptr(issuerNamespace),
		TagResourceType:    to.Ptr(resourceType),
	}
}

// QueryResourcesByIssuer finds all Azure resources created by the operator for a specific issuer
func (c *AzureClient) QueryResourcesByIssuer(ctx context.Context, issuerName, issuerNamespace string) ([]workloadidentityv1alpha1.AzureResource, error) {
	var resources []workloadidentityv1alpha1.AzureResource

	// Query resource groups
	resourceGroups, err := c.queryResourceGroupsByTags(ctx, issuerName, issuerNamespace)
	if err != nil {
		return nil, fmt.Errorf("failed to query resource groups: %w", err)
	}
	resources = append(resources, resourceGroups...)

	// Query storage accounts
	storageAccounts, err := c.queryStorageAccountsByTags(ctx, issuerName, issuerNamespace)
	if err != nil {
		return nil, fmt.Errorf("failed to query storage accounts: %w", err)
	}
	resources = append(resources, storageAccounts...)

	// Query blob containers
	blobContainers, err := c.queryBlobContainersByTags(ctx, issuerName, issuerNamespace)
	if err != nil {
		return nil, fmt.Errorf("failed to query blob containers: %w", err)
	}
	resources = append(resources, blobContainers...)

	return resources, nil
}

// queryStorageAccountsByTags finds storage accounts created by the operator for a specific issuer
func (c *AzureClient) queryStorageAccountsByTags(ctx context.Context, issuerName, issuerNamespace string) ([]workloadidentityv1alpha1.AzureResource, error) {
	var resources []workloadidentityv1alpha1.AzureResource

	// List all storage accounts in the subscription
	pager := c.storageClient.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list storage accounts: %w", err)
		}

		for _, account := range page.Value {
			if account.Tags == nil {
				continue
			}

			// Check if this storage account was created by our operator for this issuer
			if c.matchesIssuerTags(account.Tags, issuerName, issuerNamespace) {
				resource := workloadidentityv1alpha1.AzureResource{
					Type:          AzureResourceTypeStorageAccount,
					Name:          *account.Name,
					ResourceGroup: *account.ID, // Extract RG from ID
					Location:      *account.Location,
					Metadata: map[string]string{
						"storage-account-name": *account.Name,
						"issuer-name":          issuerName,
						"issuer-namespace":     issuerNamespace,
					},
				}
				resources = append(resources, resource)
			}
		}
	}

	return resources, nil
}

// queryBlobContainersByTags finds blob containers created by the operator for a specific issuer
func (c *AzureClient) queryBlobContainersByTags(ctx context.Context, issuerName, issuerNamespace string) ([]workloadidentityv1alpha1.AzureResource, error) {
	var resources []workloadidentityv1alpha1.AzureResource

	// List all storage accounts first to find containers
	pager := c.storageClient.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list storage accounts for container search: %w", err)
		}

		for _, account := range page.Value {
			if account.Tags == nil {
				continue
			}

			// Only check containers in storage accounts we created
			if !c.matchesIssuerTags(account.Tags, issuerName, issuerNamespace) {
				continue
			}

			// List containers in this storage account
			// Extract resource group from account ID
			resourceGroup := c.extractResourceGroupFromID(*account.ID)
			if resourceGroup == "" {
				continue
			}

			containerPager := c.blobContainersClient.NewListPager(resourceGroup, *account.Name, nil)
			for containerPager.More() {
				containerPage, err := containerPager.NextPage(ctx)
				if err != nil {
					return nil, fmt.Errorf("failed to list containers in storage account %s: %w", *account.Name, err)
				}

				for _, container := range containerPage.Value {
					// For now, we'll include all containers in storage accounts we created
					// In the future, we could add container-level tagging if needed
					resource := workloadidentityv1alpha1.AzureResource{
						Type:          AzureResourceTypeBlobContainer,
						Name:          *container.Name,
						ResourceGroup: resourceGroup,
						Metadata: map[string]string{
							"container-name":  *container.Name,
							"storage-account": *account.Name,
						},
					}
					resources = append(resources, resource)
				}
			}
		}
	}

	return resources, nil
}

// queryResourceGroupsByTags finds resource groups created by the operator for a specific issuer
func (c *AzureClient) queryResourceGroupsByTags(ctx context.Context, issuerName, issuerNamespace string) ([]workloadidentityv1alpha1.AzureResource, error) {
	var resources []workloadidentityv1alpha1.AzureResource

	// List all resource groups
	pager := c.resourceGroupClient.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list resource groups: %w", err)
		}

		for _, rg := range page.Value {
			if rg.Tags == nil {
				continue
			}

			// Check if this resource group was created by our operator for this issuer
			if c.matchesIssuerTags(rg.Tags, issuerName, issuerNamespace) {
				resource := workloadidentityv1alpha1.AzureResource{
					Type:          AzureResourceTypeResourceGroup,
					Name:          *rg.Name,
					ResourceGroup: *rg.Name, // Resource group name is the same as the resource group
					Location:      *rg.Location,
					Metadata: map[string]string{
						"resource-group-name": *rg.Name,
					},
				}
				resources = append(resources, resource)
			}
		}
	}

	return resources, nil
}

// matchesIssuerTags checks if resource tags match the issuer criteria
func (c *AzureClient) matchesIssuerTags(tags map[string]*string, issuerName, issuerNamespace string) bool {
	if tags == nil {
		return false
	}

	// Check if managed by our operator
	if tags[TagOperatorManaged] == nil || *tags[TagOperatorManaged] != "true" {
		return false
	}

	// Check if for the same issuer
	if tags[TagIssuerName] == nil || *tags[TagIssuerName] != issuerName {
		return false
	}

	if tags[TagIssuerNamespace] == nil || *tags[TagIssuerNamespace] != issuerNamespace {
		return false
	}

	return true
}

// DeleteResourcesByIssuer deletes all Azure resources created by the operator for a specific issuer
func (c *AzureClient) DeleteResourcesByIssuer(ctx context.Context, issuerName, issuerNamespace string) error {
	// Query all resources first
	resources, err := c.QueryResourcesByIssuer(ctx, issuerName, issuerNamespace)
	if err != nil {
		return fmt.Errorf("failed to query resources for deletion: %w", err)
	}

	// Delete resources in reverse order (containers first, then storage accounts, then resource groups)
	for i := len(resources) - 1; i >= 0; i-- {
		resource := resources[i]
		switch resource.Type {
		case AzureResourceTypeBlobContainer:
			// Extract storage account name from metadata
			storageAccountName, exists := resource.Metadata["storage-account"]
			if !exists {
				continue
			}
			// Extract resource group from resource group field
			resourceGroup := c.extractResourceGroupFromID(resource.ResourceGroup)
			if resourceGroup == "" {
				continue
			}
			err := c.DeleteBlobContainer(ctx, resourceGroup, storageAccountName, resource.Name)
			if err != nil {
				return fmt.Errorf("failed to delete blob container %s: %w", resource.Name, err)
			}
		case AzureResourceTypeStorageAccount:
			// Extract resource group from resource group field
			resourceGroup := c.extractResourceGroupFromID(resource.ResourceGroup)
			if resourceGroup == "" {
				continue
			}
			err := c.DeleteStorageAccount(ctx, resourceGroup, resource.Name)
			if err != nil {
				return fmt.Errorf("failed to delete storage account %s: %w", resource.Name, err)
			}
		case AzureResourceTypeResourceGroup:
			// Delete resource group (this will delete all resources within it)
			err := c.DeleteResourceGroup(ctx, resource.Name)
			if err != nil {
				return fmt.Errorf("failed to delete resource group %s: %w", resource.Name, err)
			}
		}
	}

	return nil
}

// extractResourceGroupFromID extracts resource group name from Azure resource ID
func (c *AzureClient) extractResourceGroupFromID(resourceID string) string {
	// Azure resource ID format: /subscriptions/{subscription}/resourceGroups/{resourceGroup}/providers/...
	parts := strings.Split(resourceID, "/")
	for i, part := range parts {
		if part == "resourceGroups" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

// CreateAzureResource creates an AzureResource struct for tracking
func CreateAzureResource(resourceType, name, resourceGroup, location string, metadata map[string]string) workloadidentityv1alpha1.AzureResource {
	return workloadidentityv1alpha1.AzureResource{
		Type:          resourceType,
		Name:          name,
		ResourceGroup: resourceGroup,
		Location:      location,
		Metadata:      metadata,
	}
}

// FindAzureResourceByType finds a resource by type in the list
func FindAzureResourceByType(resources []workloadidentityv1alpha1.AzureResource, resourceType string) *workloadidentityv1alpha1.AzureResource {
	for i := range resources {
		if resources[i].Type == resourceType {
			return &resources[i]
		}
	}
	return nil
}

// FindAzureResourceByName finds a resource by name in the list
func FindAzureResourceByName(resources []workloadidentityv1alpha1.AzureResource, name string) *workloadidentityv1alpha1.AzureResource {
	for i := range resources {
		if resources[i].Name == name {
			return &resources[i]
		}
	}
	return nil
}
