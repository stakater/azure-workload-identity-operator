package utils

import (
	"context"
	"fmt"
	"strings"
	"text/template"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/authorization/armauthorization"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/msi/armmsi"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// AzureWorkloadIdentityClient wraps Azure SDK clients for workload identity management
type AzureWorkloadIdentityClient struct {
	credential                 azcore.TokenCredential
	subscriptionID             string
	tenantID                   string
	userAssignedIdentityClient *armmsi.UserAssignedIdentitiesClient
	roleAssignmentsClient      *armauthorization.RoleAssignmentsClient
	k8sClient                  client.Client
}

// WorkloadIdentityConfig holds configuration for workload identity creation
type WorkloadIdentityConfig struct {
	Name          string
	ResourceGroup string
	Location      string
	Tags          map[string]*string
}

// RoleAssignmentConfig holds configuration for role assignment
type RoleAssignmentConfig struct {
	RoleDefinitionID string
	Scope            string
	PrincipalID      string
	Description      string
}

// CRReference represents a reference to a Custom Resource
type CRReference struct {
	Name      string
	Namespace string
	UID       string
}

// ResourceTag represents a tag for Azure resources
type ResourceTag struct {
	OperatorName string
	CRName       string
	Namespace    string
	CRUID        string
}

// NewAzureWorkloadIdentityClient creates a new Azure workload identity client
func NewAzureWorkloadIdentityClient(credentials AzureCredentials, subscriptionID, tenantID string, k8sClient client.Client) (*AzureWorkloadIdentityClient, error) {
	cred, err := azidentity.NewClientSecretCredential(tenantID, credentials.ClientID, credentials.ClientSecret, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create Azure credential: %w", err)
	}

	userAssignedIdentityClient, err := armmsi.NewUserAssignedIdentitiesClient(subscriptionID, cred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create user assigned identity client: %w", err)
	}

	roleAssignmentsClient, err := armauthorization.NewRoleAssignmentsClient(subscriptionID, cred, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create role assignments client: %w", err)
	}

	return &AzureWorkloadIdentityClient{
		credential:                 cred,
		subscriptionID:             subscriptionID,
		tenantID:                   tenantID,
		userAssignedIdentityClient: userAssignedIdentityClient,
		roleAssignmentsClient:      roleAssignmentsClient,
		k8sClient:                  k8sClient,
	}, nil
}

// CreateWorkloadIdentity creates a new Azure workload identity
func (c *AzureWorkloadIdentityClient) CreateWorkloadIdentity(ctx context.Context, config WorkloadIdentityConfig) (*armmsi.Identity, error) {
	identity, err := c.userAssignedIdentityClient.CreateOrUpdate(
		ctx,
		config.ResourceGroup,
		config.Name,
		armmsi.Identity{
			Location: to.Ptr(config.Location),
			Tags:     config.Tags,
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create workload identity: %w", err)
	}

	return &identity.Identity, nil
}

// GetWorkloadIdentity retrieves an existing workload identity
func (c *AzureWorkloadIdentityClient) GetWorkloadIdentity(ctx context.Context, resourceGroup, name string) (*armmsi.Identity, error) {
	identity, err := c.userAssignedIdentityClient.Get(ctx, resourceGroup, name, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to get workload identity: %w", err)
	}

	return &identity.Identity, nil
}

// UpdateWorkloadIdentity updates an existing workload identity
func (c *AzureWorkloadIdentityClient) UpdateWorkloadIdentity(ctx context.Context, config WorkloadIdentityConfig) (*armmsi.Identity, error) {
	identity, err := c.userAssignedIdentityClient.CreateOrUpdate(
		ctx,
		config.ResourceGroup,
		config.Name,
		armmsi.Identity{
			Location: to.Ptr(config.Location),
			Tags:     config.Tags,
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to update workload identity: %w", err)
	}

	return &identity.Identity, nil
}

// DeleteWorkloadIdentity deletes a workload identity
func (c *AzureWorkloadIdentityClient) DeleteWorkloadIdentity(ctx context.Context, resourceGroup, name string) error {
	_, err := c.userAssignedIdentityClient.Delete(ctx, resourceGroup, name, nil)
	if err != nil {
		return fmt.Errorf("failed to delete workload identity: %w", err)
	}

	return nil
}

// AssignRole assigns a role to the workload identity
func (c *AzureWorkloadIdentityClient) AssignRole(ctx context.Context, config RoleAssignmentConfig) (*armauthorization.RoleAssignment, error) {
	// Generate a unique role assignment name
	roleAssignmentName := generateRoleAssignmentName(config.PrincipalID, config.RoleDefinitionID)

	roleAssignment, err := c.roleAssignmentsClient.Create(
		ctx,
		config.Scope,
		roleAssignmentName,
		armauthorization.RoleAssignmentCreateParameters{
			Properties: &armauthorization.RoleAssignmentProperties{
				RoleDefinitionID: to.Ptr(config.RoleDefinitionID),
				PrincipalID:      to.Ptr(config.PrincipalID),
			},
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to assign role: %w", err)
	}

	return &roleAssignment.RoleAssignment, nil
}

// ListRoleAssignments lists role assignments for a principal
func (c *AzureWorkloadIdentityClient) ListRoleAssignments(ctx context.Context, principalID string) ([]*armauthorization.RoleAssignment, error) {
	var roleAssignments []*armauthorization.RoleAssignment

	pager := c.roleAssignmentsClient.NewListForScopePager(fmt.Sprintf("/subscriptions/%s", c.subscriptionID), nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list role assignments: %w", err)
		}

		for _, assignment := range page.Value {
			if assignment.Properties != nil && assignment.Properties.PrincipalID != nil &&
				*assignment.Properties.PrincipalID == principalID {
				roleAssignments = append(roleAssignments, assignment)
			}
		}
	}

	return roleAssignments, nil
}

// DeleteRoleAssignment deletes a role assignment
func (c *AzureWorkloadIdentityClient) DeleteRoleAssignment(ctx context.Context, scope, roleAssignmentName string) error {
	_, err := c.roleAssignmentsClient.DeleteByID(ctx, fmt.Sprintf("%s/providers/Microsoft.Authorization/roleAssignments/%s", scope, roleAssignmentName), nil)
	if err != nil {
		return fmt.Errorf("failed to delete role assignment: %w", err)
	}

	return nil
}

// ProcessTemplate processes Go templates with data from secrets and configmaps
func (c *AzureWorkloadIdentityClient) ProcessTemplate(ctx context.Context, templateStr string, dataSources *workloadidentityv1alpha1.TemplateDataSources, namespace string) (string, error) {
	if dataSources == nil {
		return templateStr, nil
	}

	// Collect template data from secrets and configmaps
	templateData := make(map[string]interface{})

	// Process secrets
	for _, secretRef := range dataSources.Secrets {
		secret := &corev1.Secret{}
		secretKey := types.NamespacedName{Name: secretRef.Name, Namespace: namespace}
		if err := c.k8sClient.Get(ctx, secretKey, secret); err != nil {
			return "", fmt.Errorf("failed to get secret %s: %w", secretRef.Name, err)
		}

		for templateVar, secretKey := range secretRef.KeyMappings {
			if value, exists := secret.Data[secretKey]; exists {
				templateData[templateVar] = string(value)
			}
		}
	}

	// Process configmaps
	for _, configMapRef := range dataSources.ConfigMaps {
		configMap := &corev1.ConfigMap{}
		configMapKey := types.NamespacedName{Name: configMapRef.Name, Namespace: namespace}
		if err := c.k8sClient.Get(ctx, configMapKey, configMap); err != nil {
			return "", fmt.Errorf("failed to get configmap %s: %w", configMapRef.Name, err)
		}

		for templateVar, configMapKey := range configMapRef.KeyMappings {
			if value, exists := configMap.Data[configMapKey]; exists {
				templateData[templateVar] = value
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

// generateRoleAssignmentName generates a unique role assignment name
func generateRoleAssignmentName(principalID, roleDefinitionID string) string {
	// Extract role definition name from the full ID
	parts := strings.Split(roleDefinitionID, "/")
	roleName := parts[len(parts)-1]

	// Create a unique name combining principal and role
	return fmt.Sprintf("%s-%s", principalID[:8], roleName)
}
