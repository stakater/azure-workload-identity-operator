package utils

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// UpdateOpenShiftAuthenticationIssuer updates the OpenShift Authentication configuration with the issuer URL
func UpdateOpenShiftAuthenticationIssuer(ctx context.Context, k8sClient client.Client, issuerURL string) error {
	// First check if we're on an OpenShift cluster
	if !IsOpenShiftCluster(ctx, k8sClient) {
		return fmt.Errorf("not running on an OpenShift cluster or insufficient permissions")
	}

	// Get the cluster Authentication resource
	auth := &unstructured.Unstructured{}
	auth.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "config.openshift.io",
		Version: "v1",
		Kind:    "Authentication",
	})
	auth.SetName("cluster")

	err := k8sClient.Get(ctx, client.ObjectKey{Name: "cluster"}, auth)
	if err != nil {
		return fmt.Errorf("failed to get OpenShift Authentication resource: %w", err)
	}

	// Update the serviceAccountIssuer field
	err = unstructured.SetNestedField(auth.Object, issuerURL, "spec", "serviceAccountIssuer")
	if err != nil {
		return fmt.Errorf("failed to set serviceAccountIssuer: %w", err)
	}

	// Update the Authentication resource
	err = k8sClient.Update(ctx, auth)
	if err != nil {
		// Check if this is a managed OpenShift cluster where Authentication is protected
		if strings.Contains(err.Error(), "ValidatingAdmissionPolicy") && strings.Contains(err.Error(), "config-binding") {
			return fmt.Errorf("managed OpenShift cluster detected: Authentication resource is protected and cannot be modified directly. Please contact your cluster administrator to update the serviceAccountIssuer in the HostedCluster object to: %s", issuerURL)
		}
		return fmt.Errorf("failed to update OpenShift Authentication resource: %w", err)
	}

	return nil
}

// RestoreOpenShiftAuthenticationIssuer restores the OpenShift Authentication configuration to the default issuer
func RestoreOpenShiftAuthenticationIssuer(ctx context.Context, k8sClient client.Client) error {
	// First check if we're on an OpenShift cluster
	if !IsOpenShiftCluster(ctx, k8sClient) {
		return fmt.Errorf("not running on an OpenShift cluster or insufficient permissions")
	}

	// Get the cluster Authentication resource
	auth := &unstructured.Unstructured{}
	auth.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "config.openshift.io",
		Version: "v1",
		Kind:    "Authentication",
	})
	auth.SetName("cluster")

	err := k8sClient.Get(ctx, client.ObjectKey{Name: "cluster"}, auth)
	if err != nil {
		return fmt.Errorf("failed to get OpenShift Authentication resource: %w", err)
	}

	// Restore the default serviceAccountIssuer
	defaultIssuer := "https://kubernetes.default.svc"
	err = unstructured.SetNestedField(auth.Object, defaultIssuer, "spec", "serviceAccountIssuer")
	if err != nil {
		return fmt.Errorf("failed to set default serviceAccountIssuer: %w", err)
	}

	// Update the Authentication resource
	err = k8sClient.Update(ctx, auth)
	if err != nil {
		// Check if this is a managed OpenShift cluster where Authentication is protected
		if strings.Contains(err.Error(), "ValidatingAdmissionPolicy") && strings.Contains(err.Error(), "config-binding") {
			return fmt.Errorf("managed OpenShift cluster detected: Authentication resource is protected and cannot be modified directly. Please contact your cluster administrator to restore the serviceAccountIssuer to the default value in the HostedCluster object")
		}
		return fmt.Errorf("failed to update OpenShift Authentication resource: %w", err)
	}

	return nil
}

// IsOpenShiftCluster checks if the cluster is an OpenShift cluster by trying to get the Authentication resource
func IsOpenShiftCluster(ctx context.Context, k8sClient client.Client) bool {
	auth := &unstructured.Unstructured{}
	auth.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "config.openshift.io",
		Version: "v1",
		Kind:    "Authentication",
	})
	auth.SetName("cluster")

	err := k8sClient.Get(ctx, client.ObjectKey{Name: "cluster"}, auth)
	// Return true only if the resource exists and we can access it
	return err == nil
}
