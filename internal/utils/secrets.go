package utils

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

type ConfigSecrets struct {
	Selector *workloadidentityv1alpha1.SecretSelector
	Keys     []string
}

func (c *ConfigSecrets) GetConfigValues(ctx context.Context, k8sClient client.Client) (map[string]string, error) {
	selector := c.Selector
	if selector == nil {
		return nil, fmt.Errorf("secretSelector is required")
	}

	// List all secrets across all namespaces matching the labels
	secretList := &corev1.SecretList{}
	listOpts := []client.ListOption{
		client.MatchingLabels(selector.MatchLabels),
	}

	if err := k8sClient.List(ctx, secretList, listOpts...); err != nil {
		return nil, fmt.Errorf("failed to list secrets: %w", err)
	}

	if len(secretList.Items) == 0 {
		return nil, fmt.Errorf("no secrets found matching labels %v across all namespaces", selector.MatchLabels)
	}

	mergedData := make(map[string]string)
	for _, standardKey := range c.Keys {
		// Determine which key to look for in secrets
		secretKey := standardKey
		if selector.KeyMappings != nil {
			if mappedKey, exists := selector.KeyMappings[standardKey]; exists {
				secretKey = mappedKey
			}
		}

		// Find the key in any of the secrets
		found := false
		for _, secret := range secretList.Items {
			if value, exists := secret.Data[secretKey]; exists {
				mergedData[standardKey] = string(value)
				found = true
				break // only one secret should contain the key
			}
		}

		if !found {
			if secretKey != standardKey {
				return nil, fmt.Errorf("required key %s (mapped to %s) not found in secrets", standardKey, secretKey)
			}
			return nil, fmt.Errorf("required key %s not found in secrets", standardKey)
		}
	}

	return mergedData, nil
}
