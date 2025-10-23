package utils

import (
	"context"
	"fmt"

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

// GetIssuerConfig retrieves all required configuration from labeled secrets in one go
// This should be called once per reconciliation and the result passed to other functions
func GetIssuerConfig(ctx context.Context, k8sClient client.Client, issuer *workloadidentityv1alpha1.Issuer) (*IssuerConfig, error) {
	// Define all required keys
	requiredKeys := []string{
		"AZURE_TENANT_ID",
		"AZURE_CLIENT_ID",
		"AZURE_CLIENT_SECRET",
		"AZURE_SUBSCRIPTION_ID",
		"AZURE_RESOURCE_GROUP",
		"AZURE_LOCATION",
		"SERVICE_ACCOUNT_SIGNING_KEY",
	}

	// Create ConfigSecrets - use the selector as-is
	configSecrets := &ConfigSecrets{
		Selector: issuer.Spec.SecretSelector,
		Keys:     requiredKeys,
	}

	// Fetch all config values
	values, err := configSecrets.GetConfigValues(ctx, k8sClient)
	if err != nil {
		return nil, fmt.Errorf("failed to get issuer configuration: %w", err)
	}

	return &IssuerConfig{
		TenantID:       values["AZURE_TENANT_ID"],
		ClientID:       values["AZURE_CLIENT_ID"],
		ClientSecret:   values["AZURE_CLIENT_SECRET"],
		SubscriptionID: values["AZURE_SUBSCRIPTION_ID"],
		ResourceGroup:  values["AZURE_RESOURCE_GROUP"],
		Location:       values["AZURE_LOCATION"],
		SigningKey:     values["SERVICE_ACCOUNT_SIGNING_KEY"],
	}, nil
}
