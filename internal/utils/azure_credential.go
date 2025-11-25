package utils

import (
	"context"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	wia "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

const (
	TokenExpirationSeconds = int64(3600) // 1 hour
)

type AzureTokenConfig struct {
	TenantID       string
	SubscriptionID string
	ClientID       string
	Token          azcore.TokenCredential
}

type AzureClientCredential struct {
	AuthMethod wia.AzureCredential
	Credential AzureTokenConfig
}

func NewAzureClientCredential(ctx context.Context, k8sClient client.Client, namespace string, authMethod wia.AzureCredential) (*AzureClientCredential, error) {
	tokenConfig, err := getClientToken(ctx, k8sClient, namespace, authMethod)
	if err != nil {
		return nil, fmt.Errorf("failed to get client token: %w", err)
	}
	return &AzureClientCredential{
		AuthMethod: authMethod,
		Credential: *tokenConfig,
	}, nil
}

func getClientToken(ctx context.Context, k8sClient client.Client, namespace string, authMethod wia.AzureCredential) (*AzureTokenConfig, error) {
	if authMethod.ServiceAccountCredential != nil {
		return getSAToken(ctx, k8sClient, namespace, authMethod.ServiceAccountCredential)
	}

	if authMethod.SecretCredential != nil {
		return getSecretToken(ctx, k8sClient, namespace, authMethod.SecretCredential)
	}

	return nil, fmt.Errorf("no valid credential configuration provided")
}

func getSAToken(ctx context.Context, k8sClient client.Client, namespace string, saCred *wia.ServiceAccountCredential) (*AzureTokenConfig, error) {
	serviceAccount := &corev1.ServiceAccount{}
	saKey := types.NamespacedName{
		Name:      saCred.ServiceAccountName,
		Namespace: namespace,
	}

	if err := k8sClient.Get(ctx, saKey, serviceAccount); err != nil {
		return nil, fmt.Errorf("failed to get service account %s: %w", saKey.Name, err)
	}

	azureClientID := serviceAccount.Annotations["azure.workload.identity/client-id"]
	if azureClientID == "" {
		return nil, fmt.Errorf("service account %s missing azure.workload.identity/client-id annotation", saCred.ServiceAccountName)
	}

	azureTenantID := serviceAccount.Annotations["azure.workload.identity/tenant-id"]
	if azureTenantID == "" {
		return nil, fmt.Errorf("service account %s missing azure.workload.identity/tenant-id annotation", saCred.ServiceAccountName)
	}

	azureSubscriptionID := serviceAccount.Annotations["azure.workload.identity/subscription-id"]
	if azureSubscriptionID == "" {
		return nil, fmt.Errorf("service account %s missing azure.workload.identity/subscription-id annotation", saCred.ServiceAccountName)
	}

	cred, err := azidentity.NewClientAssertionCredential(
		azureTenantID,
		azureClientID,
		func(ctx context.Context) (string, error) {
			expirationSeconds := TokenExpirationSeconds

			// Azure AD requires the token to have "api://AzureADTokenExchange" in the audience
			// Kubernetes will automatically add the issuer URL to the audience, but we must
			// explicitly request api://AzureADTokenExchange to ensure it's included
			tokenRequest := &authv1.TokenRequest{
				Spec: authv1.TokenRequestSpec{
					Audiences:         []string{"api://AzureADTokenExchange"},
					ExpirationSeconds: &expirationSeconds,
				},
			}

			// Use SubResource to create token
			sa := &corev1.ServiceAccount{
				ObjectMeta: metav1.ObjectMeta{
					Name:      saKey.Name,
					Namespace: saKey.Namespace,
				},
			}

			if err := k8sClient.SubResource("token").Create(ctx, sa, tokenRequest); err != nil {
				return "", fmt.Errorf("failed to create token for SA %s/%s: %w", saKey.Namespace, saKey.Name, err)
			}
			return tokenRequest.Status.Token, nil
		},
		nil,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to create Azure credential: %w", err)
	}

	return &AzureTokenConfig{
		TenantID:       azureTenantID,
		SubscriptionID: azureSubscriptionID,
		ClientID:       azureClientID,
		Token:          cred,
	}, nil
}

func getSecretToken(ctx context.Context, k8sClient client.Client, namespace string, secretCred *wia.SecretCredential) (*AzureTokenConfig, error) {
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{
		Name:      secretCred.SecretName,
		Namespace: namespace,
	}

	if err := k8sClient.Get(ctx, secretKey, secret); err != nil {
		return nil, fmt.Errorf("failed to get secret %s: %w", secretCred.SecretName, err)
	}

	requiredKeys := []string{"AZURE_TENANT_ID", "AZURE_SUBSCRIPTION_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET"}
	for _, key := range requiredKeys {
		if _, exists := secret.Data[getKeyFromMappings(secretCred.KeyMappings, key)]; !exists {
			return nil, fmt.Errorf("key %s not found in secret %s", key, secretCred.SecretName)
		}
	}

	tenantID := string(secret.Data[getKeyFromMappings(secretCred.KeyMappings, "AZURE_TENANT_ID")])
	subscriptionID := string(secret.Data[getKeyFromMappings(secretCred.KeyMappings, "AZURE_SUBSCRIPTION_ID")])
	clientID := string(secret.Data[getKeyFromMappings(secretCred.KeyMappings, "AZURE_CLIENT_ID")])
	clientSecret := string(secret.Data[getKeyFromMappings(secretCred.KeyMappings, "AZURE_CLIENT_SECRET")])

	credOptions := &azidentity.ClientSecretCredentialOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.AzurePublic,
		},
	}

	cred, err := azidentity.NewClientSecretCredential(tenantID, clientID, clientSecret, credOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to create client secret credential: %w", err)
	}

	return &AzureTokenConfig{
		TenantID:       tenantID,
		SubscriptionID: subscriptionID,
		ClientID:       clientID,
		Token:          cred,
	}, nil
}
