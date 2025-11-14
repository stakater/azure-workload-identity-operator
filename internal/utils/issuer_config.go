package utils

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// IssuerConfig holds all configuration values for an Issuer
// This is fetched once and passed around to avoid redundant secret lookups
type IssuerConfig struct {
	// Azure credentials
	TenantID     string
	ClientID     string
	ClientSecret string

	// Azure configuration
	SubscriptionID string
	ResourceGroup  string
	Location       string

	// Service account signing key
	SigningKey string
}

// GetIssuerConfigFromSpec retrieves configuration directly from the Issuer spec
func GetIssuerConfigFromSpec(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer) (*IssuerConfig, error) {
	// Get signing key from the credential
	signingKey, err := getSigningKeyFromCredential(ctx, k8sClient, &issuer.Spec.Credential, issuer.Namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to get signing key: %w", err)
	}

	// Get Azure credentials from the credential (includes subscription ID)
	tenantID, clientID, clientSecret, subscriptionID, err := getAzureCredentialsFromCredential(ctx, k8sClient, &issuer.Spec.Credential, issuer.Namespace)
	if err != nil {
		return nil, fmt.Errorf("failed to get Azure credentials: %w", err)
	}

	return &IssuerConfig{
		TenantID:       tenantID,
		ClientID:       clientID,
		ClientSecret:   clientSecret,
		SubscriptionID: subscriptionID,
		ResourceGroup:  issuer.Spec.ResourceGroup,
		Location:       issuer.Spec.Location,
		SigningKey:     signingKey,
	}, nil
}

// getSigningKeyFromCredential extracts the signing key from the AzureCredential
func getSigningKeyFromCredential(ctx context.Context, k8sClient client.Client, credential *workloadidentityv1alpha1.AzureCredential, namespace string) (string, error) {
	if credential.ServiceAccountCredential != nil {
		// For service account credentials, we need to get the signing key from the service account
		// This would typically be stored in a secret referenced by the service account
		// For now, we'll return an empty string as this needs to be implemented based on your specific requirements
		return "", fmt.Errorf("service account credential signing key extraction not yet implemented")
	}

	if credential.SecretCredential != nil {
		// For secret credentials, get the signing key from the secret
		secret, err := getSecret(ctx, k8sClient, credential.SecretCredential.SecretName, namespace)
		if err != nil {
			return "", fmt.Errorf("failed to get secret %s: %w", credential.SecretCredential.SecretName, err)
		}

		// Use key mappings to find the signing key
		signingKeyKey := getKeyFromMappings(credential.SecretCredential.KeyMappings, "SERVICE_ACCOUNT_SIGNING_KEY")
		signingKey, exists := secret.Data[signingKeyKey]
		if !exists {
			return "", fmt.Errorf("signing key %s not found in secret %s", signingKeyKey, credential.SecretCredential.SecretName)
		}

		return string(signingKey), nil
	}

	return "", fmt.Errorf("no valid credential configuration provided")
}

// getAzureCredentialsFromCredential extracts Azure credentials (including subscription ID) from the AzureCredential
func getAzureCredentialsFromCredential(ctx context.Context, k8sClient client.Client, credential *workloadidentityv1alpha1.AzureCredential, namespace string) (tenantID, clientID, clientSecret, subscriptionID string, err error) {
	if credential.ServiceAccountCredential != nil {
		// For service account credentials, we need to get the Azure credentials from the service account
		// This would typically be stored in a secret referenced by the service account
		// For now, we'll return empty strings as this needs to be implemented based on your specific requirements
		return "", "", "", "", fmt.Errorf("service account credential Azure credentials extraction not yet implemented")
	}

	if credential.SecretCredential != nil {
		// For secret credentials, get the Azure credentials from the secret
		secret, err := getSecret(ctx, k8sClient, credential.SecretCredential.SecretName, namespace)
		if err != nil {
			return "", "", "", "", fmt.Errorf("failed to get secret %s: %w", credential.SecretCredential.SecretName, err)
		}

		// Use key mappings to find the Azure credentials
		tenantIDKey := getKeyFromMappings(credential.SecretCredential.KeyMappings, "AZURE_TENANT_ID")
		tenantIDBytes, exists := secret.Data[tenantIDKey]
		if !exists {
			return "", "", "", "", fmt.Errorf("tenant ID key %s not found in secret %s", tenantIDKey, credential.SecretCredential.SecretName)
		}

		clientIDKey := getKeyFromMappings(credential.SecretCredential.KeyMappings, "AZURE_CLIENT_ID")
		clientIDBytes, exists := secret.Data[clientIDKey]
		if !exists {
			return "", "", "", "", fmt.Errorf("client ID key %s not found in secret %s", clientIDKey, credential.SecretCredential.SecretName)
		}

		clientSecretKey := getKeyFromMappings(credential.SecretCredential.KeyMappings, "AZURE_CLIENT_SECRET")
		clientSecretBytes, exists := secret.Data[clientSecretKey]
		if !exists {
			return "", "", "", "", fmt.Errorf("client secret key %s not found in secret %s", clientSecretKey, credential.SecretCredential.SecretName)
		}

		subIDKey := getKeyFromMappings(credential.SecretCredential.KeyMappings, "AZURE_SUBSCRIPTION_ID")
		subIDBytes, exists := secret.Data[subIDKey]
		if !exists {
			return "", "", "", "", fmt.Errorf("subscription ID key %s not found in secret %s", subIDKey, credential.SecretCredential.SecretName)
		}

		return string(tenantIDBytes), string(clientIDBytes), string(clientSecretBytes), string(subIDBytes), nil
	}

	return "", "", "", "", fmt.Errorf("no valid credential configuration provided")
}

// getKeyFromMappings returns the mapped key name or the default key name if no mapping exists
func getKeyFromMappings(keyMappings map[string]string, defaultKey string) string {
	if keyMappings == nil {
		return defaultKey
	}
	if mappedKey, exists := keyMappings[defaultKey]; exists {
		return mappedKey
	}
	return defaultKey
}

// getSecret retrieves a secret by name and namespace
func getSecret(ctx context.Context, k8sClient client.Client, secretName, namespace string) (*corev1.Secret, error) {
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{
		Name:      secretName,
		Namespace: namespace,
	}

	if err := k8sClient.Get(ctx, secretKey, secret); err != nil {
		return nil, err
	}

	return secret, nil
}
