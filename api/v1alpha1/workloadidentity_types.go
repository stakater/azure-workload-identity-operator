/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

// WorkloadidentitySpec defines the desired state of Workloadidentity.
type WorkloadidentitySpec struct {
	// TargetNamespace is the namespace where the service account will be created
	// +kubebuilder:validation:Required
	TargetNamespace string `json:"targetNamespace"`

	// ServiceAccountName is the name of the service account to create in the target namespace
	// +kubebuilder:validation:Required
	ServiceAccountName string `json:"serviceAccountName"`

	// Credential defines how to authenticate with Azure
	// +kubebuilder:validation:Required
	Credential AzureCredential `json:"credential"`

	// Permissions defines the Azure roles and permissions to assign to the workload identity
	// +optional
	Permissions []WorkloadIdentityPermission `json:"permissions,omitempty"`

	// ResourceGroup is the Azure resource group where the workload identity will be created. Defaults to "workload-identity-operator" if omitted.
	// +kubebuilder:validation:optional
	// +kubebuilder:default:=workload-identity-operator
	ResourceGroup string `json:"resourceGroup"`

	// Location is the Azure location where the workload identity will be created. Defaults to "swedencentral" if omitted.
	// +kubebuilder:validation:optional
	// +kubebuilder:default:=swedencentral
	Location string `json:"location"`

	// CreationPolicy specifies how to handle Azure resource creation
	// +kubebuilder:validation:Enum=create;update;migrate
	// +kubebuilder:default=create
	CreationPolicy string `json:"creationPolicy,omitempty"`

	// DeletionPolicy specifies how to handle Azure resource deletion
	// +kubebuilder:validation:Enum=remove;keep
	// +kubebuilder:default=remove
	DeletionPolicy string `json:"deletionPolicy,omitempty"`

	// IssuerRef references the Issuer resource that provides Azure credentials
	// +kubebuilder:validation:Required
	IssuerRef IssuerReference `json:"issuerRef"`
}

// AzureCredential defines how to authenticate with Azure
type AzureCredential struct {
	// ServiceAccountCredential uses an existing service account for authentication
	// +optional
	ServiceAccountCredential *ServiceAccountCredential `json:"serviceAccountCredential,omitempty"`

	// SecretCredential uses a secret containing Azure credentials
	// +optional
	SecretCredential *SecretCredential `json:"secretCredential,omitempty"`
}

// ServiceAccountCredential uses an existing service account for authentication
type ServiceAccountCredential struct {
	// ServiceAccountName is the name of the existing service account
	// +kubebuilder:validation:Required
	ServiceAccountName string `json:"serviceAccountName"`
}

// SecretCredential uses a secret containing Azure credentials
type SecretCredential struct {
	// SecretName is the name of the secret containing Azure credentials
	// +kubebuilder:validation:Required
	SecretName string `json:"secretName"`

	// KeyMappings allows custom key names in the secret
	// Maps from standard key names to custom key names in the secret
	// +optional
	KeyMappings map[string]string `json:"keyMappings,omitempty"`
}

// WorkloadIdentityPermission defines Azure roles and permissions
type WorkloadIdentityPermission struct {
	// Name is the name of the role assignment
	// +kubebuilder:validation:optional
	Name string `json:"name"`

	// Description is an optional description for the role assignment
	// Supports Go templating with data from secrets/configmaps
	// +optional
	Description string `json:"description,omitempty"`

	// RoleDefinitionId is the Azure role definition ID to assign
	// Supports Go templating with data from secrets/configmaps
	// +kubebuilder:validation:Required
	RoleDefinitionId string `json:"roleDefinitionId"`

	// Scope is the Azure scope where the role should be assigned
	// Supports Go templating with data from secrets/configmaps
	// +kubebuilder:validation:Required
	Scope string `json:"scope"`

	// TemplateDataSources defines data sources for Go templating
	// +optional
	TemplateDataSources *TemplateDataSources `json:"templateDataSources,omitempty"`
}

// TemplateDataSources defines data sources for Go templating in permissions
type TemplateDataSources struct {
	// Secrets is a list of secrets to use as template data sources
	// +optional
	Secrets []TemplateDataSource `json:"secrets,omitempty"`

	// ConfigMaps is a list of configmaps to use as template data sources
	// +optional
	ConfigMaps []TemplateDataSource `json:"configMaps,omitempty"`
}

// TemplateDataSource defines a single data source for templating
type TemplateDataSource struct {
	// Name is the name of the secret or configmap
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Keys is a list of keys to use as template data sources
	// +optional
	Keys []string `json:"keys,omitempty"`
}

// IssuerReference references an Issuer resource
type IssuerReference struct {
	// Name is the name of the Issuer resource
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Namespace is the namespace of the Issuer resource
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// WorkloadidentityStatus defines the observed state of Workloadidentity.
type WorkloadidentityStatus struct {
	// WorkloadIdentityId is the Azure workload identity ID
	// +optional
	WorkloadIdentityId string `json:"workloadIdentityId,omitempty"`

	// ServiceAccountCreated indicates if the service account was created successfully
	// +optional
	ServiceAccountCreated bool `json:"serviceAccountCreated,omitempty"`

	// Conditions represent the latest available observations of the workload identity's state
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// ObservedGeneration reflects the generation of the most recently observed WorkloadIdentity
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// AzureResourcesCreated tracks the Azure resources created by this workload identity
	// +optional
	AzureResourcesCreated []AzureWorkloadIdentityResource `json:"azureResourcesCreated,omitempty"`
}

type AzureWorkloadIdentityResource struct {
	// ID of the Azure resource
	// +kubebuilder:validation:Required
	ID string `json:"id"`

	// Name of the Azure resource
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// Type of the Azure resource
	// +kubebuilder:validation:Required
	Type string `json:"type"`
}

// WorkloadIdentityConditionType represents the condition type
type WorkloadIdentityConditionType string

const (
	// WorkloadIdentityConditionReady indicates that the workload identity is ready
	WorkloadIdentityConditionReady WorkloadIdentityConditionType = "Ready"

	// WorkloadIdentityConditionAzureResourcesCreated indicates that Azure resources have been created
	WorkloadIdentityConditionAzureResourcesCreated WorkloadIdentityConditionType = "AzureResourcesCreated"

	// WorkloadIdentityConditionServiceAccountCreated indicates that the service account has been created
	WorkloadIdentityConditionServiceAccountCreated WorkloadIdentityConditionType = "ServiceAccountCreated"

	// WorkloadIdentityConditionPermissionsAssigned indicates that permissions have been assigned
	WorkloadIdentityConditionPermissionsAssigned WorkloadIdentityConditionType = "PermissionsAssigned"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Target Namespace",type="string",JSONPath=".spec.targetNamespace"
// +kubebuilder:printcolumn:name="Service Account",type="string",JSONPath=".spec.serviceAccountName"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// Workloadidentity is the Schema for the workloadidentities API.
type Workloadidentity struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkloadidentitySpec   `json:"spec,omitempty"`
	Status WorkloadidentityStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WorkloadidentityList contains a list of Workloadidentity.
type WorkloadidentityList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Workloadidentity `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Workloadidentity{}, &WorkloadidentityList{})
}
