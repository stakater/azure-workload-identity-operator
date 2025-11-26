package utils

import (
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"strings"
	"text/template"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/msi/armmsi"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// AzureWorkloadIdentityClient wraps Azure SDK clients for workload identity management
type AzureWorkloadIdentityClient struct {
	workloadIdentity                   *workloadidentityv1alpha1.Workloadidentity
	credential                         *AzureClientCredential
	userAssignedIdentityClient         *armmsi.UserAssignedIdentitiesClient
	roleAssignmentsClient              *armauthorization.RoleAssignmentsClient
	federatedIdentityCredentialsClient *armmsi.FederatedIdentityCredentialsClient
}

// NewAzureWorkloadIdentityClient creates a new Azure workload identity client using AzureClient
func NewAzureWorkloadIdentityClient(credential *AzureClientCredential, workloadIdentity *workloadidentityv1alpha1.Workloadidentity) (*AzureWorkloadIdentityClient, error) {
	userAssignedIdentityClient, err := armmsi.NewUserAssignedIdentitiesClient(credential.Credential.SubscriptionID, credential.Credential.Token, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create user assigned identity client: %w", err)
	}

	roleAssignmentsClient, err := armauthorization.NewRoleAssignmentsClient(credential.Credential.SubscriptionID, credential.Credential.Token, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create role assignments client: %w", err)
	}

	federatedIdentityCredentialsClient, err := armmsi.NewFederatedIdentityCredentialsClient(credential.Credential.SubscriptionID, credential.Credential.Token, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create federated identity credentials client: %w", err)
	}

	return &AzureWorkloadIdentityClient{
		workloadIdentity:                   workloadIdentity,
		credential:                         credential,
		userAssignedIdentityClient:         userAssignedIdentityClient,
		roleAssignmentsClient:              roleAssignmentsClient,
		federatedIdentityCredentialsClient: federatedIdentityCredentialsClient,
	}, nil
}

// EnsureWorkloadIdentity ensures that the Azure workload identity exists
func (c *AzureWorkloadIdentityClient) EnsureWorkloadIdentity(ctx context.Context) (*armmsi.UserAssignedIdentitiesClientCreateOrUpdateResponse, error) {
	result, err := c.userAssignedIdentityClient.CreateOrUpdate(
		ctx,
		c.workloadIdentity.Spec.ResourceGroup,
		c.workloadIdentity.Name,
		armmsi.Identity{
			Location: to.Ptr(c.workloadIdentity.Spec.Location),
			Tags:     c.getWITags(),
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create workload identity: %w", err)
	}

	return &result, nil
}

// GetWorkloadIdentity retrieves an existing workload identity
func (c *AzureWorkloadIdentityClient) GetWorkloadIdentity(ctx context.Context) (*armmsi.Identity, error) {
	identity, err := c.userAssignedIdentityClient.Get(ctx, c.workloadIdentity.Spec.ResourceGroup, c.workloadIdentity.Name, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get workload identity: %w", err)
	}

	return &identity.Identity, nil
}

// DeleteFederatedIdentityCredential deletes the federated identity credential
func (c *AzureWorkloadIdentityClient) DeleteFederatedIdentityCredential(ctx context.Context) error {
	credentialName := fmt.Sprintf("%s-%s", c.workloadIdentity.Name, c.workloadIdentity.Namespace)
	_, err := c.federatedIdentityCredentialsClient.Delete(ctx, c.workloadIdentity.Spec.ResourceGroup, c.workloadIdentity.Name, credentialName, nil)
	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == 404 {
			// Federated credential doesn't exist, nothing to delete
			return nil
		}
		return fmt.Errorf("failed to delete federated identity credential: %w", err)
	}
	return nil
}

// DeleteWorkloadIdentity deletes a workload identity and all associated resources
func (c *AzureWorkloadIdentityClient) DeleteWorkloadIdentity(ctx context.Context, k8sClient client.Client) error {
	// Delete role assignments - use predictable names from spec
	for _, permission := range c.workloadIdentity.Spec.Permissions {
		roleAssignmentName := c.getRoleAssignmentName(permission.Name)
		scope, err := c.ProcessTemplate(ctx, k8sClient, permission.Scope, permission.TemplateDataSources)
		if err != nil {
			// Skip if template processing fails - scope might not be available during deletion
			continue
		}
		_, _ = c.roleAssignmentsClient.Delete(ctx, scope, roleAssignmentName, nil)
	}

	// Delete federated identity credential
	// Per Microsoft documentation: federated identity credentials are NOT automatically deleted
	// when a managed identity is deleted and must be manually removed to prevent orphaned credentials
	// Reference: https://learn.microsoft.com/en-us/entra/identity/managed-identities-azure-resources/managed-identity-best-practice-recommendations
	_ = c.DeleteFederatedIdentityCredential(ctx)

	// Delete managed identity - handle 404 if it doesn't exist
	_, err := c.userAssignedIdentityClient.Delete(ctx, c.workloadIdentity.Spec.ResourceGroup, c.workloadIdentity.Name, nil)
	if err != nil {
		var respErr *azcore.ResponseError
		if errors.As(err, &respErr) && respErr.StatusCode == 404 {
			// Workload identity doesn't exist, nothing to delete
			return nil
		}
		return fmt.Errorf("failed to delete workload identity: %w", err)
	}

	return nil
}

func (c *AzureWorkloadIdentityClient) ensurePermission(ctx context.Context, k8sClient client.Client, permission workloadidentityv1alpha1.WorkloadIdentityPermission) (*armauthorization.RoleAssignment, error) {
	wi, err := c.GetWorkloadIdentity(ctx)
	if err != nil {
		return nil, err
	}

	roleAssignmentName := c.getRoleAssignmentName(permission.Name)
	roleDefinitionID, err := c.ProcessTemplate(ctx, k8sClient, permission.RoleDefinitionId, permission.TemplateDataSources)
	if err != nil {
		return nil, err
	}

	scope, err := c.ProcessTemplate(ctx, k8sClient, permission.Scope, permission.TemplateDataSources)
	if err != nil {
		return nil, err
	}

	createParams := armauthorization.RoleAssignmentCreateParameters{
		Properties: &armauthorization.RoleAssignmentProperties{
			RoleDefinitionID: to.Ptr(roleDefinitionID),
			PrincipalID:      to.Ptr(*wi.Properties.PrincipalID),
			PrincipalType:    to.Ptr(armauthorization.PrincipalTypeServicePrincipal),
			Description:      to.Ptr(c.getRoleAssignmentDescription()),
			Scope:            to.Ptr(scope),
		},
	}

	roleAssignment, err := c.roleAssignmentsClient.Create(ctx, scope, roleAssignmentName, createParams, nil)
	if err == nil {
		return &roleAssignment.RoleAssignment, nil
	}

	// Create failed - check if existing assignment has mismatched PrincipalID
	existing, getErr := c.roleAssignmentsClient.Get(ctx, scope, roleAssignmentName, nil)
	if getErr != nil || existing.Properties == nil || existing.Properties.PrincipalID == nil ||
		*existing.Properties.PrincipalID == *wi.Properties.PrincipalID {
		return nil, fmt.Errorf("failed to create role assignment: %w", err)
	}

	// PrincipalID mismatch - delete orphaned assignment and retry
	if existing.ID != nil {
		if _, deleteErr := c.roleAssignmentsClient.DeleteByID(ctx, *existing.ID, nil); deleteErr != nil {
			return nil, fmt.Errorf("failed to delete orphaned role assignment: %w", deleteErr)
		}
	}

	roleAssignment, err = c.roleAssignmentsClient.Create(ctx, scope, roleAssignmentName, createParams, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create role assignment after deletion: %w", err)
	}

	return &roleAssignment.RoleAssignment, nil
}

func (c *AzureWorkloadIdentityClient) EnsurePermissions(ctx context.Context, k8sClient client.Client) ([]*armauthorization.RoleAssignment, error) {
	existingRoleAssignments, err := c.ListRoleAssignments(ctx)
	if err != nil {
		return nil, err
	}

	newRoleAssignments := make([]*armauthorization.RoleAssignment, 0, len(c.workloadIdentity.Spec.Permissions))
	for _, permission := range c.workloadIdentity.Spec.Permissions {
		roleAssignment, err := c.ensurePermission(ctx, k8sClient, permission)
		if err != nil {
			return nil, fmt.Errorf("failed to ensure permission: %w", err)
		}

		newRoleAssignments = append(newRoleAssignments, roleAssignment)
		delete(existingRoleAssignments, *roleAssignment.Name)
	}

	// Delete any remaining role assignments that are not in the new role assignments
	for _, roleAssignment := range existingRoleAssignments {
		_, err := c.roleAssignmentsClient.DeleteByID(ctx, *roleAssignment.ID, nil)
		if err != nil {
			return nil, fmt.Errorf("failed to delete role assignment: %w", err)
		}
	}

	return newRoleAssignments, nil
}

// ListRoleAssignments lists role assignments for a principal
// Uses server-side filtering by principal ID for efficiency
func (c *AzureWorkloadIdentityClient) ListRoleAssignments(ctx context.Context) (map[string]*armauthorization.RoleAssignment, error) {
	wi, err := c.GetWorkloadIdentity(ctx)
	if err != nil {
		return nil, err
	}

	var roleAssignments = make(map[string]*armauthorization.RoleAssignment)
	// Use assignedTo() filter format as per Azure API requirements
	filter := fmt.Sprintf("assignedTo('%s')", *wi.Properties.PrincipalID)
	options := &armauthorization.RoleAssignmentsClientListForScopeOptions{
		Filter: &filter,
	}

	pager := c.roleAssignmentsClient.NewListForScopePager(
		fmt.Sprintf("/subscriptions/%s", c.credential.Credential.SubscriptionID),
		options,
	)

	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list role assignments: %w", err)
		}

		for _, a := range page.Value {
			// Check if this role assignment belongs to our workload identity by checking the principal ID
			if a.Properties != nil && a.Properties.PrincipalID != nil && *a.Properties.PrincipalID == *wi.Properties.PrincipalID {
				// Also check if it has our description prefix to identify operator-managed assignments
				if a.Properties.Description != nil && strings.Contains(*a.Properties.Description, OperatorName) {
					if a.Name != nil {
						roleAssignments[*a.Name] = a
					}
				}
			}
		}
	}

	return roleAssignments, nil
}

// ProcessTemplate processes Go templates with data from secrets and configmaps
func (c *AzureWorkloadIdentityClient) ProcessTemplate(ctx context.Context, k8sClient client.Client, templateStr string, dataSources *workloadidentityv1alpha1.TemplateDataSources) (string, error) {
	if dataSources == nil {
		return templateStr, nil
	}

	// Collect template data from secrets and configmaps
	templateData := make(map[string]interface{})

	// Process secrets
	for _, secretRef := range dataSources.Secrets {
		secret := &corev1.Secret{}
		secretKey := types.NamespacedName{Name: secretRef.Name, Namespace: c.workloadIdentity.Namespace}
		if err := k8sClient.Get(ctx, secretKey, secret); err != nil {
			return "", fmt.Errorf("failed to get secret %s: %w", secretRef.Name, err)
		}

		if len(secretRef.Keys) == 0 {
			for key, value := range secret.Data {
				templateData[key] = string(value)
			}
			continue
		}
		for _, key := range secretRef.Keys {
			if value, exists := secret.Data[key]; exists {
				templateData[key] = string(value)
			}
		}
	}

	// Process configmaps
	for _, configMapRef := range dataSources.ConfigMaps {
		configMap := &corev1.ConfigMap{}
		configMapKey := types.NamespacedName{Name: configMapRef.Name, Namespace: c.workloadIdentity.Namespace}
		if err := k8sClient.Get(ctx, configMapKey, configMap); err != nil {
			return "", fmt.Errorf("failed to get configmap %s: %w", configMapRef.Name, err)
		}

		if len(configMapRef.Keys) == 0 {
			for key, value := range configMap.Data {
				templateData[key] = value
			}
			continue
		}
		for _, key := range configMapRef.Keys {
			if value, exists := configMap.Data[key]; exists {
				templateData[key] = value
			}
		}
	}

	// Process template
	tmpl, err := template.New("permission").Parse(templateStr)
	if err != nil {
		return "", fmt.Errorf("failed to parse template: %w", err)
	}

	var result strings.Builder
	if err := tmpl.Execute(&result, templateData); err != nil {
		return "", fmt.Errorf("failed to execute template: %w", err)
	}

	return result.String(), nil
}

func (c *AzureWorkloadIdentityClient) getWITags() map[string]*string {
	return map[string]*string{
		"workload-identity-name":      to.Ptr(c.workloadIdentity.Name),
		"workload-identity-namespace": to.Ptr(c.workloadIdentity.Namespace),
		"owned-by":                    to.Ptr("workload-identity-operator"),
	}
}

// getRoleAssignmentName generates a deterministic GUID for the role assignment
// Azure requires role assignment names to be GUIDs
func (c *AzureWorkloadIdentityClient) getRoleAssignmentName(name string) string {
	input := fmt.Sprintf("%s/%s/%s/%s", c.workloadIdentity.Namespace, c.workloadIdentity.Name, name, c.workloadIdentity.Spec.ResourceGroup)
	hash := md5.Sum([]byte(input))
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%12x", hash[0:4], hash[4:6], hash[6:8], hash[8:10], hash[10:16])
}

func (c *AzureWorkloadIdentityClient) getRoleAssignmentDescription() string {
	return fmt.Sprintf("Created for Workload identity %s in namespace %s by operator %s", c.workloadIdentity.Name, c.workloadIdentity.Namespace, OperatorName)
}

// EnsureFederatedIdentityCredential ensures that a federated identity credential exists for the workload identity
func (c *AzureWorkloadIdentityClient) EnsureFederatedIdentityCredential(ctx context.Context, issuerURL string) error {
	credentialName := fmt.Sprintf("%s-%s", c.workloadIdentity.Name, c.workloadIdentity.Namespace)
	subject := fmt.Sprintf("system:serviceaccount:%s:%s", c.workloadIdentity.Spec.TargetNamespace, c.workloadIdentity.Spec.ServiceAccountName)

	// Check if already exists
	_, err := c.federatedIdentityCredentialsClient.Get(ctx, c.workloadIdentity.Spec.ResourceGroup, c.workloadIdentity.Name, credentialName, nil)
	if err == nil {
		return nil
	}

	var respErr *azcore.ResponseError
	if errors.As(err, &respErr) && respErr.StatusCode != 404 {
		return fmt.Errorf("failed to check federated credential: %w", err)
	}

	// Create or update
	_, err = c.federatedIdentityCredentialsClient.CreateOrUpdate(ctx, c.workloadIdentity.Spec.ResourceGroup, c.workloadIdentity.Name, credentialName, armmsi.FederatedIdentityCredential{
		Properties: &armmsi.FederatedIdentityCredentialProperties{
			Issuer:    to.Ptr(issuerURL),
			Subject:   to.Ptr(subject),
			Audiences: []*string{to.Ptr("api://AzureADTokenExchange")},
		},
	}, nil)
	return err
}
