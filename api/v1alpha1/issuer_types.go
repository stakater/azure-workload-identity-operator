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
	// SecretSelector selects secrets that contain required configuration
	// All secrets with this label will be merged to provide: AZURE_TENANT_ID, AZURE_CLIENT_ID,
	// AZURE_CLIENT_SECRET, AZURE_SUBSCRIPTION_ID, AZURE_RESOURCE_GROUP, AZURE_LOCATION,
	// and SERVICE_ACCOUNT_SIGNING_KEY
	// +kubebuilder:validation:Required
	SecretSelector *SecretSelector `json:"secretSelector"`

	// CreationPolicy specifies how to handle resource creation (override or replace)
	// +kubebuilder:validation:Enum=override;replace
	// +kubebuilder:default=override
	CreationPolicy string `json:"creationPolicy,omitempty"`

	// DeletionPolicy specifies how to handle resource deletion (remove or keep)
	// +kubebuilder:validation:Enum=remove;keep
	// +kubebuilder:default=remove
	DeletionPolicy string `json:"deletionPolicy,omitempty"`
}

// SecretSelector selects secrets based on labels across all namespaces
type SecretSelector struct {
	// MatchLabels is a map of {key,value} pairs to match secrets
	// All secrets matching these labels across all namespaces will be used
	// +kubebuilder:validation:Required
	MatchLabels map[string]string `json:"matchLabels"`

	// KeyMappings allows custom key names in secrets
	// Maps from standard key names to custom key names in secrets
	// Example: {"AZURE_TENANT_ID": "tenantid"} will look for "tenantid" in secrets
	// If not specified, uses standard key names:
	//   AZURE_TENANT_ID, AZURE_CLIENT_ID, AZURE_CLIENT_SECRET,
	//   AZURE_SUBSCRIPTION_ID, AZURE_RESOURCE_GROUP, AZURE_LOCATION,
	//   SERVICE_ACCOUNT_SIGNING_KEY
	// +optional
	KeyMappings map[string]string `json:"keyMappings,omitempty"`
}

// AzureResource represents an Azure resource created by the issuer
type AzureResource struct {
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

	// Additional metadata about the resource
	// +optional
	Metadata map[string]string `json:"metadata,omitempty"`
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
	AzureResourcesCreated []AzureResource `json:"azureResourcesCreated,omitempty"`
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
