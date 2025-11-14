package utils

import (
	"context"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/msi/armmsi"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// AzureClientConfig holds configuration for creating Azure clients
type AzureClientConfig struct {
	SubscriptionID string
	TenantID       string
	ClientID       string
	ClientSecret   string
	Cloud          cloud.Configuration
}

// AzureClient provides Azure SDK clients for resource management
type AzureClient struct {
	MSI           *armmsi.UserAssignedIdentitiesClient
	Authorization *armauthorization.RoleAssignmentsClient
	Config        AzureClientConfig
	Credential    azcore.TokenCredential
}

// NewAzureClient creates Azure clients for resource management
// Supports client secret and workload identity authentication
func NewAzureClient(ctx context.Context, k8sClient client.Client, credential v1alpha1.AzureCredential, subscriptionID, tenantID, namespace string) (*AzureClient, error) {
	azureCred, clientID, err := createAzureCredential(ctx, k8sClient, credential, tenantID, namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to create Azure credential: %w", err)
	}

	msiClient, err := armmsi.NewUserAssignedIdentitiesClient(subscriptionID, azureCred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create MSI client: %w", err)
	}

	authClient, err := armauthorization.NewRoleAssignmentsClient(subscriptionID, azureCred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create authorization client: %w", err)
	}

	return &AzureClient{
		MSI:           msiClient,
		Authorization: authClient,
		Config: AzureClientConfig{
			SubscriptionID: subscriptionID,
			TenantID:       tenantID,
			ClientID:       clientID,
			ClientSecret:   "", // Not stored for security
			Cloud:          cloud.AzurePublic,
		},
		Credential: azureCred,
	}, nil
}

// createAzureCredential creates Azure credentials for resource management
func createAzureCredential(ctx context.Context, k8sClient client.Client, credential v1alpha1.AzureCredential, tenantID, namespace string) (azcore.TokenCredential, string, error) {
	if credential.ServiceAccountCredential != nil {
		return createWorkloadIdentityCredential(ctx, k8sClient, credential.ServiceAccountCredential, tenantID, namespace)
	}

	if credential.SecretCredential != nil {
		return createClientSecretCredential(ctx, k8sClient, credential.SecretCredential, tenantID, namespace)
	}

	return nil, "", fmt.Errorf("no valid credential configuration provided")
}

// createWorkloadIdentityCredential creates workload identity credential using federated credentials
func createWorkloadIdentityCredential(ctx context.Context, k8sClient client.Client, saCred *v1alpha1.ServiceAccountCredential, tenantID, namespace string) (azcore.TokenCredential, string, error) {
	serviceAccount := &corev1.ServiceAccount{}
	saKey := types.NamespacedName{
		Name:      saCred.ServiceAccountName,
		Namespace: namespace,
	}

	if err := k8sClient.Get(ctx, saKey, serviceAccount); err != nil {
		return nil, "", fmt.Errorf("failed to get service account %s: %w", saCred.ServiceAccountName, err)
	}

	azureClientID := serviceAccount.Annotations["azure.workload.identity/client-id"]
	if azureClientID == "" {
		return nil, "", fmt.Errorf("service account %s missing azure.workload.identity/client-id annotation", saCred.ServiceAccountName)
	}

	// Use ClientAssertionCredential with Kubernetes TokenRequest API
	cred, err := createWorkloadIdentityCredentialWithTokenRequest(k8sClient, serviceAccount, azureClientID, tenantID)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create workload identity credential: %w", err)
	}

	return cred, azureClientID, nil
}

// createClientSecretCredential creates client secret credential from Kubernetes secret
func createClientSecretCredential(ctx context.Context, k8sClient client.Client, secretCred *v1alpha1.SecretCredential, tenantID, namespace string) (azcore.TokenCredential, string, error) {
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{
		Name:      secretCred.SecretName,
		Namespace: namespace,
	}

	if err := k8sClient.Get(ctx, secretKey, secret); err != nil {
		return nil, "", fmt.Errorf("failed to get secret %s: %w", secretCred.SecretName, err)
	}

	clientIDKey := "client-id"
	clientSecretKey := "client-secret"

	if secretCred.KeyMappings != nil {
		if mappedKey, exists := secretCred.KeyMappings["client-id"]; exists {
			clientIDKey = mappedKey
		}
		if mappedKey, exists := secretCred.KeyMappings["client-secret"]; exists {
			clientSecretKey = mappedKey
		}
	}

	clientIDBytes, exists := secret.Data[clientIDKey]
	if !exists {
		return nil, "", fmt.Errorf("client-id not found in secret %s (key: %s)", secretCred.SecretName, clientIDKey)
	}

	clientSecretBytes, exists := secret.Data[clientSecretKey]
	if !exists {
		return nil, "", fmt.Errorf("client-secret not found in secret %s (key: %s)", secretCred.SecretName, clientSecretKey)
	}

	clientID := string(clientIDBytes)
	clientSecret := string(clientSecretBytes)

	credOptions := &azidentity.ClientSecretCredentialOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.AzurePublic,
		},
	}

	cred, err := azidentity.NewClientSecretCredential(tenantID, clientID, clientSecret, credOptions)
	if err != nil {
		return nil, "", fmt.Errorf("failed to create client secret credential: %w", err)
	}

	return cred, clientID, nil
}

// NewAzureClientFromConfig creates Azure clients from a pre-configured AzureClientConfig
func NewAzureClientFromConfig(config AzureClientConfig) (*AzureClient, error) {
	// Create credential
	clientSecretCred, err := azidentity.NewClientSecretCredential(
		config.TenantID,
		config.ClientID,
		config.ClientSecret,
		&azidentity.ClientSecretCredentialOptions{
			ClientOptions: azcore.ClientOptions{
				Cloud: config.Cloud,
			},
		},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create client secret credential: %w", err)
	}

	// Create MSI client
	msiClient, err := armmsi.NewUserAssignedIdentitiesClient(config.SubscriptionID, clientSecretCred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create MSI client: %w", err)
	}

	// Create Authorization client
	authClient, err := armauthorization.NewRoleAssignmentsClient(config.SubscriptionID, clientSecretCred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create authorization client: %w", err)
	}

	return &AzureClient{
		MSI:           msiClient,
		Authorization: authClient,
		Config:        config,
		Credential:    clientSecretCred,
	}, nil
}

// GetSubscriptionID returns the Azure subscription ID
func (c *AzureClient) GetSubscriptionID() string {
	return c.Config.SubscriptionID
}

// GetTenantID returns the Azure tenant ID
func (c *AzureClient) GetTenantID() string {
	return c.Config.TenantID
}

// GetClientID returns the Azure client ID used for authentication
func (c *AzureClient) GetClientID() string {
	return c.Config.ClientID
}

// GetCredential returns the Azure credential for creating additional clients
func (c *AzureClient) GetCredential() azcore.TokenCredential {
	return c.Credential
}

// createWorkloadIdentityCredentialWithTokenRequest creates a workload identity credential using Kubernetes TokenRequest API
func createWorkloadIdentityCredentialWithTokenRequest(k8sClient client.Client, serviceAccount *corev1.ServiceAccount, clientID, tenantID string) (azcore.TokenCredential, error) {
	// Create Azure credential using ClientAssertionCredential with token refresh capability
	cred, err := azidentity.NewClientAssertionCredential(
		tenantID,
		clientID,
		func(ctx context.Context) (string, error) {
			// Request a fresh token from Kubernetes API using controller-runtime client
			return getServiceAccountToken(ctx, k8sClient, serviceAccount.Namespace, serviceAccount.Name)
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create Azure credential: %w", err)
	}

	return cred, nil
}

// getServiceAccountToken requests a token from Kubernetes API using controller-runtime client
func getServiceAccountToken(ctx context.Context, k8sClient client.Client, namespace, serviceAccountName string) (string, error) {
	expirationSeconds := int64(3600) // 1 hour

	tokenRequest := &authv1.TokenRequest{
		Spec: authv1.TokenRequestSpec{
			Audiences:         []string{"api://AzureADTokenExchange"},
			ExpirationSeconds: &expirationSeconds,
		},
	}

	// Use SubResource to create token
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      serviceAccountName,
			Namespace: namespace,
		},
	}

	if err := k8sClient.SubResource("token").Create(ctx, sa, tokenRequest); err != nil {
		return "", fmt.Errorf("failed to create token for SA %s/%s: %w", namespace, serviceAccountName, err)
	}

	return tokenRequest.Status.Token, nil
}
