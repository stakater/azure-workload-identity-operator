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

// WorkloadIdentityOutputSourceKind defines allowed source kinds
type WorkloadIdentityOutputSourceKind string

const (
	// WorkloadIdentityOutputSourceKindSecret means the source is a Secret
	WorkloadIdentityOutputSourceKindSecret WorkloadIdentityOutputSourceKind = "Secret"
	// WorkloadIdentityOutputSourceKindConfigMap means the source is a ConfigMap
	WorkloadIdentityOutputSourceKindConfigMap WorkloadIdentityOutputSourceKind = "ConfigMap"
)

// WorkloadIdentityOutputSource defines where to read identity data from.
// The source is always in the same namespace as the WorkloadIdentityOutput resource.
// The source must contain keys "clientId" or "AZURE_CLIENT_ID" and "tenantId" or "AZURE_TENANT_ID" in its data.
// ASO standard format uses "AZURE_CLIENT_ID" and "AZURE_TENANT_ID", but "clientId" and "tenantId" are also supported.
type WorkloadIdentityOutputSource struct {
	// Kind is the type of Kubernetes object that contains the identity data.
	// Currently supported kinds are "Secret" and "ConfigMap".
	// +kubebuilder:validation:Enum=Secret;ConfigMap
	Kind WorkloadIdentityOutputSourceKind `json:"kind"`

	// Name is the name of the Secret or ConfigMap in the same namespace as this resource.
	// +kubebuilder:validation:Required
	Name string `json:"name"`
}

// WorkloadIdentityOutputTarget defines where the ServiceAccount will be created.
type WorkloadIdentityOutputTarget struct {
	// Namespace is the namespace where the ServiceAccount will be created.
	// +kubebuilder:validation:Required
	Namespace string `json:"namespace"`

	// ServiceAccountName is the name of the ServiceAccount to create in the target namespace.
	// +kubebuilder:validation:Required
	ServiceAccountName string `json:"serviceAccountName"`
}

// WorkloadIdentityOutputSpec defines the desired state of WorkloadIdentityOutput.
type WorkloadIdentityOutputSpec struct {
	// Source describes the Secret or ConfigMap that contains the Azure Workload Identity details.
	// The source must be in the same namespace as this WorkloadIdentityOutput resource.
	// +kubebuilder:validation:Required
	Source WorkloadIdentityOutputSource `json:"source"`

	// Target defines where the ServiceAccount will be created.
	// +kubebuilder:validation:Required
	Target WorkloadIdentityOutputTarget `json:"target"`
}

// WorkloadIdentityOutputConditionType represents the condition type for WorkloadIdentityOutput.
type WorkloadIdentityOutputConditionType string

const (
	// WorkloadIdentityOutputConditionReady indicates that the output is ready.
	WorkloadIdentityOutputConditionReady WorkloadIdentityOutputConditionType = "Ready"
	// WorkloadIdentityOutputConditionSourceAvailable indicates that the source Secret/ConfigMap is available.
	WorkloadIdentityOutputConditionSourceAvailable WorkloadIdentityOutputConditionType = "SourceAvailable"
	// WorkloadIdentityOutputConditionServiceAccountSynced indicates that the ServiceAccount has been created/updated.
	WorkloadIdentityOutputConditionServiceAccountSynced WorkloadIdentityOutputConditionType = "ServiceAccountSynced"
)

// WorkloadIdentityOutputStatus defines the observed state of WorkloadIdentityOutput.
type WorkloadIdentityOutputStatus struct {
	// ServiceAccountCreated indicates if the ServiceAccount was successfully created at least once.
	// +optional
	ServiceAccountCreated bool `json:"serviceAccountCreated,omitempty"`

	// Conditions represent the latest observations of the WorkloadIdentityOutput's state.
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`

	// ObservedGeneration reflects the generation of the most recently observed WorkloadIdentityOutput.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// LastSourceResourceVersion stores the last observed resourceVersion of the source Secret/ConfigMap.
	// +optional
	LastSourceResourceVersion string `json:"lastSourceResourceVersion,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Source Kind",type="string",JSONPath=".spec.source.kind"
// +kubebuilder:printcolumn:name="Source Name",type="string",JSONPath=".spec.source.name"
// +kubebuilder:printcolumn:name="Target Namespace",type="string",JSONPath=".spec.target.namespace"
// +kubebuilder:printcolumn:name="Service Account",type="string",JSONPath=".spec.target.serviceAccountName"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// WorkloadIdentityOutput is the Schema for the workloadidentityoutputs API.
type WorkloadIdentityOutput struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkloadIdentityOutputSpec   `json:"spec,omitempty"`
	Status WorkloadIdentityOutputStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WorkloadIdentityOutputList contains a list of WorkloadIdentityOutput.
type WorkloadIdentityOutputList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WorkloadIdentityOutput `json:"items"`
}

func init() {
	SchemeBuilder.Register(&WorkloadIdentityOutput{}, &WorkloadIdentityOutputList{})
}
