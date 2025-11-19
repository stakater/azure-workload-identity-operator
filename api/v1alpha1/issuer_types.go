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

// IssuerSpec defines the desired state of Issuer.
type IssuerSpec struct {
	// Credential defines how to authenticate with Azure.
	// When using secret-based auth, the operator expects the standard keys
	// "AZURE_TENANT_ID", "AZURE_SUBSCRIPTION_ID", "AZURE_CLIENT_ID" and
	// "AZURE_CLIENT_SECRET" unless keyMappings remap them.
	// +kubebuilder:validation:Required
	Credential AzureCredential `json:"credential"`

	// ServiceAccountSigningSecret is the secret containing the service account signing key.
	// By default the operator reads the key named "SERVICE_ACCOUNT_SIGNING_KEY" unless overridden via keyMappings.
	// +kubebuilder:validation:Required
	ServiceAccountSigningSecret SecretReference `json:"serviceAccountSigningSecret"`

	// ResourceGroup is the Azure resource group where resources will be created.
	// Defaults to "workload-identity-operator" if omitted.
	// +kubebuilder:default:=workload-identity-operator
	ResourceGroup string `json:"resourceGroup"`

	// StorageAccountName is the name of the Azure storage account where resources will be created.
	// Defaults to "wiissuer" if omitted.
	// +kubebuilder:default:=wiissuer
	StorageAccountName string `json:"storageAccountName"`

	// BlobContainerName is the name of the Azure blob container where resources will be created.
	// Defaults to "oidc" if omitted.
	// +kubebuilder:default:=oidc
	BlobContainerName string `json:"blobContainerName"`

	// Location is the Azure location where resources will be created.
	// Defaults to "swedencentral" when not specified.
	// +kubebuilder:default:=swedencentral
	Location string `json:"location"`

	// DeletionPolicy specifies how to handle resource deletion (remove or keep).
	// Defaults to "remove" (i.e. delete Azure resources) if left empty.
	// +kubebuilder:validation:Enum=remove;keep
	// +kubebuilder:default=keep
	DeletionPolicy string `json:"deletionPolicy,omitempty"`
}

type SecretReference struct {
	// SecretName is the name of the secret containing the service account signing key
	// +kubebuilder:validation:Required
	SecretName string `json:"secretName"`

	// Namespace is the namespace of the secret containing the service account signing key
	// +kubebuilder:validation:Required
	Namespace string `json:"namespace"`

	// KeyMappings allows custom key names in the secret
	// Maps from standard key names to custom key names in the secret
	// +optional
	KeyMappings map[string]string `json:"keyMappings,omitempty"`
}

// IssuerStatus defines the observed state of Issuer.
type IssuerStatus struct {
	// IssuerURL is the generated OIDC issuer URL
	// +optional
	IssuerURL string `json:"issuerURL,omitempty"`

	// Conditions represent the latest available observations of the issuer's state
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []IssuerCondition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// ObservedGeneration reflects the generation of the most recently observed Issuer
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// AzureResourcesCreated tracks the Azure resources created by this issuer
	// +optional
	AzureResourcesCreated []AzureIssuerResource `json:"azureResourcesCreated,omitempty"`
}

// IssuerCondition describes the state of the issuer at a certain point
type IssuerCondition struct {
	// Type of issuer condition
	Type IssuerConditionType `json:"type"`

	// Status of the condition, one of True, False, Unknown
	Status metav1.ConditionStatus `json:"status"`

	// Last time the condition transitioned from one status to another
	// +optional
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty"`

	// The reason for the condition's last transition
	// +optional
	Reason string `json:"reason,omitempty"`

	// A human readable message indicating details about the transition
	// +optional
	Message string `json:"message,omitempty"`
}

type AzureIssuerResource struct {
	// ID of the Azure resource
	// +optional
	ID string `json:"id,omitempty"`

	// Type of the Azure resource (e.g., "ResourceGroup", "StorageAccount", "BlobContainer")
	// +kubebuilder:validation:Required
	Type string `json:"type"`

	// Name of the Azure resource
	// +kubebuilder:validation:Required
	Name string `json:"name"`

	// ResourceGroup where the resource is located
	// +kubebuilder:validation:Required
	ResourceGroup string `json:"resourceGroup"`

	// Location of the resource (for resources that have location)
	// +optional
	Location string `json:"location,omitempty"`
}

// IssuerConditionType represents the condition type
type IssuerConditionType string

const (
	// IssuerConditionReady indicates that the issuer is ready and can be used
	IssuerConditionReady IssuerConditionType = "Ready"

	// IssuerConditionAzureResourcesCreated indicates that Azure resources have been created
	IssuerConditionAzureResourcesCreated IssuerConditionType = "AzureResourcesCreated"

	// IssuerConditionOIDCDocumentsUploaded indicates that OIDC documents have been uploaded
	IssuerConditionOIDCDocumentsUploaded IssuerConditionType = "OIDCDocumentsUploaded"

	// IssuerConditionAuthenticationUpdated indicates that the cluster Authentication resource has been updated
	IssuerConditionAuthenticationUpdated IssuerConditionType = "AuthenticationUpdated"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Issuer URL",type="string",JSONPath=".status.issuerURL"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// Issuer is the Schema for the issuers API.
type Issuer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   IssuerSpec   `json:"spec,omitempty"`
	Status IssuerStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// IssuerList contains a list of Issuer.
type IssuerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Issuer `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Issuer{}, &IssuerList{})
}
