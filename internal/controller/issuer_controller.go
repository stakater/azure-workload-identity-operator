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

package controller

import (
	"context"
	"fmt"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	wi "github.com/stakater/workload-identity-operator/api/v1alpha1"
	"github.com/stakater/workload-identity-operator/internal/utils"
)

const (
	issuerFinalizer = "workloadidentity.stakater.com/issuer-finalizer"
)

// IssuerReconciler reconciles a Issuer object
type IssuerReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// issuerReconcileContext holds the context for a single reconciliation
// This avoids passing multiple parameters around
type issuerReconcileContext struct {
	reconciler  *IssuerReconciler
	ctx         context.Context
	issuer      *wi.Issuer
	config      *utils.IssuerConfig
	azureClient *utils.AzureClient
	log         logr.Logger
}

// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers/finalizers,verbs=update

// RBAC for secrets (can be in any namespace - controlled by label selector)
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch

// RBAC for OpenShift cluster authentication resource
// +kubebuilder:rbac:groups=config.openshift.io,resources=authentications,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=config.openshift.io,resources=authentications/status,verbs=get;update;patch

func (r *IssuerReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	log.Info("Reconciling Issuer", "namespace", req.Namespace, "name", req.Name)

	// Fetch the Issuer instance
	issuer := &wi.Issuer{}
	if err := r.Get(ctx, req.NamespacedName, issuer); err != nil {
		if errors.IsNotFound(err) {
			log.Info("Issuer resource not found. Ignoring since object must be deleted.")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Issuer")
		return ctrl.Result{}, err
	}

	// Add finalizer if not present
	if !controllerutil.ContainsFinalizer(issuer, issuerFinalizer) {
		controllerutil.AddFinalizer(issuer, issuerFinalizer)
		if err := r.Update(ctx, issuer); err != nil {
			log.Error(err, "Failed to add finalizer")
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}

	// Load configuration and initialize Azure client
	// This is done once here and passed to both creation and deletion handlers
	log.Info("Loading configuration from labeled secrets")
	config, err := utils.GetIssuerConfig(ctx, r.Client, issuer)
	if err != nil {
		log.Error(err, "Failed to load configuration - waiting for secret changes")
		r.updateIssuerCondition(issuer, wi.IssuerConditionReady, metav1.ConditionFalse, "ConfigLoadFailed", err.Error())
		// Update status to reflect the error
		if statusErr := r.Status().Update(ctx, issuer); statusErr != nil {
			log.Error(statusErr, "Failed to update status after config load failure")
		}
		// Return error WITHOUT requeue - we'll reconcile when secrets change
		return ctrl.Result{}, err
	}
	log.Info("Successfully loaded configuration", "tenantID", config.TenantID, "clientID", config.ClientID, "resourceGroup", config.ResourceGroup, "location", config.Location)

	// Initialize Azure client
	log.Info("Creating Azure client")
	azureClient, err := utils.NewAzureClient(
		config.TenantID,
		config.ClientID,
		config.ClientSecret,
		config.SubscriptionID,
	)
	if err != nil {
		log.Error(err, "Failed to create Azure client - waiting for secret changes")
		r.updateIssuerCondition(issuer, wi.IssuerConditionReady, metav1.ConditionFalse, "AzureClientCreationFailed", err.Error())
		// Update status to reflect the error
		if statusErr := r.Status().Update(ctx, issuer); statusErr != nil {
			log.Error(statusErr, "Failed to update status after Azure client creation failure")
		}
		// Return error WITHOUT requeue - likely a credentials issue, wait for secret update
		return ctrl.Result{}, err
	}
	log.Info("Successfully created Azure client")

	// Create reconciliation context
	rc := &issuerReconcileContext{
		reconciler:  r,
		ctx:         ctx,
		issuer:      issuer,
		config:      config,
		azureClient: azureClient,
		log:         log,
	}

	// Handle deletion or normal reconciliation
	if issuer.DeletionTimestamp != nil {
		return rc.handleDeletion()
	}

	return rc.handleReconciliation()
}

// handleReconciliation handles the normal reconciliation of an Issuer resource
func (rc *issuerReconcileContext) handleReconciliation() (ctrl.Result, error) {
	rc.log.Info("Handling Issuer reconciliation", "name", rc.issuer.Name)

	// Step 1: Generate storage account name and use fixed blob container name
	// Storage account name: wi<issuer-name> (truncated to 24 chars, lowercase alphanumeric only)
	storageAccountName := utils.DefaultStorageAccountName
	blobContainerName := "$web" // Use static website container
	rc.log.Info("Generated storage account name", "storageAccountName", storageAccountName, "blobContainerName", blobContainerName)

	// Step 2: Create Azure resources (storage account, blob container)
	rc.log.Info("Creating Azure resources", "resourceGroup", rc.config.ResourceGroup, "storageAccount", storageAccountName)

	// Determine creation policy
	creationPolicy := utils.CreationPolicyOverride
	if rc.issuer.Spec.CreationPolicy == "replace" {
		creationPolicy = utils.CreationPolicyReplace
	}

	storageConfig := utils.StorageConfig{
		StorageAccountName: storageAccountName,
		ResourceGroup:      rc.config.ResourceGroup,
		Location:           rc.config.Location,
		BlobContainerName:  blobContainerName,
		CreationPolicy:     creationPolicy,
	}

	issuerURL, err := rc.azureClient.CreateIssuerResources(rc.ctx, storageConfig, rc.issuer.Name, rc.issuer.Namespace)
	if err != nil {
		rc.log.Error(err, "Failed to create Azure resources")
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionAzureResourcesCreated, metav1.ConditionFalse, "ResourceCreationFailed", err.Error())
		return ctrl.Result{}, err
	}
	rc.log.Info("Successfully created Azure resources", "issuerURL", issuerURL)

	// Update condition for Azure resources created
	rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionAzureResourcesCreated, metav1.ConditionTrue, "ResourcesCreated", "Azure resources created successfully")

	// Step 3: Generate and upload OIDC documents
	rc.log.Info("Generating and uploading OIDC documents")
	if err := rc.generateAndUploadOIDCDocuments(issuerURL, storageAccountName, blobContainerName); err != nil {
		rc.log.Error(err, "Failed to generate and upload OIDC documents")
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionReady, metav1.ConditionFalse, "OIDCDocumentUploadFailed", err.Error())
		return ctrl.Result{}, err
	}
	rc.log.Info("Successfully generated and uploaded OIDC documents")

	// Step 4: Query and update issuer status with all resources created by the operator
	rc.log.Info("Querying all resources created by the operator for this issuer")
	allResources, err := rc.azureClient.QueryResourcesByIssuer(rc.ctx, rc.issuer.Name, rc.issuer.Namespace)
	if err != nil {
		rc.log.Error(err, "Failed to query resources created by the operator")
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionReady, metav1.ConditionFalse, "ResourceQueryFailed", err.Error())
		return ctrl.Result{}, err
	}

	rc.issuer.Status.IssuerURL = issuerURL
	rc.issuer.Status.ObservedGeneration = rc.issuer.Generation
	rc.issuer.Status.AzureResourcesCreated = allResources

	// Step 5: Update OpenShift Authentication resource if running on OpenShift
	rc.log.Info("Updating OpenShift Authentication resource")
	if err := utils.UpdateOpenShiftAuthenticationIssuer(rc.ctx, rc.reconciler.Client, issuerURL); err != nil {
		rc.log.Error(err, "Failed to update OpenShift Authentication resource")
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionAuthenticationUpdated, metav1.ConditionFalse, "AuthenticationUpdateFailed", err.Error())
		// Don't return error - continue with issuer creation even if Authentication update fails
	} else {
		rc.log.Info("Successfully updated OpenShift Authentication resource")
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionAuthenticationUpdated, metav1.ConditionTrue, "AuthenticationUpdated", "OpenShift Authentication resource updated successfully")
	}

	// Update Ready condition
	rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionReady, metav1.ConditionTrue, "IssuerReady", "Issuer is ready")

	// Update status
	if err := rc.reconciler.Status().Update(rc.ctx, rc.issuer); err != nil {
		rc.log.Error(err, "Failed to update Issuer status")
		return ctrl.Result{}, err
	}

	rc.log.Info("Successfully reconciled Issuer", "issuerURL", issuerURL)
	return ctrl.Result{}, nil
}

// handleDeletion handles the deletion of an Issuer resource
func (rc *issuerReconcileContext) handleDeletion() (ctrl.Result, error) {
	rc.log.Info("Handling Issuer deletion", "name", rc.issuer.Name)

	// Check if finalizer is present
	if !controllerutil.ContainsFinalizer(rc.issuer, issuerFinalizer) {
		// Finalizer already removed, nothing to do
		return ctrl.Result{}, nil
	}

	// Check deletion policy
	if rc.issuer.Spec.DeletionPolicy == "keep" {
		rc.log.Info("Deletion policy is 'keep', skipping Azure resource cleanup")
		// Remove finalizer without cleaning up Azure resources
		controllerutil.RemoveFinalizer(rc.issuer, issuerFinalizer)
		if err := rc.reconciler.Update(rc.ctx, rc.issuer); err != nil {
			rc.log.Error(err, "Failed to remove finalizer")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Clean up all Azure resources created by the operator for this issuer
	rc.log.Info("Cleaning up all Azure resources created by the operator for this issuer")

	if err := rc.azureClient.DeleteResourcesByIssuer(rc.ctx, rc.issuer.Name, rc.issuer.Namespace); err != nil {
		rc.log.Error(err, "Failed to delete Azure resources")
		// Update condition to reflect the error but still proceed with finalizer removal
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionReady, metav1.ConditionFalse, "CleanupFailed", "Failed to delete Azure resources")
		rc.reconciler.Status().Update(rc.ctx, rc.issuer)
	} else {
		rc.log.Info("Successfully deleted Azure resources")
		// Update condition to reflect successful cleanup
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionReady, metav1.ConditionFalse, "CleanupCompleted", "Azure resources cleaned up successfully")
		rc.reconciler.Status().Update(rc.ctx, rc.issuer)
	}

	// Restore OpenShift Authentication resource if running on OpenShift
	rc.log.Info("Restoring OpenShift Authentication resource to default")
	if err := utils.RestoreOpenShiftAuthenticationIssuer(rc.ctx, rc.reconciler.Client); err != nil {
		rc.log.Error(err, "Failed to restore OpenShift Authentication resource")
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionAuthenticationUpdated, metav1.ConditionFalse, "AuthenticationRestoreFailed", err.Error())
		// Don't return error - continue with deletion even if Authentication restore fails
	} else {
		rc.log.Info("Successfully restored OpenShift Authentication resource")
		rc.reconciler.updateIssuerCondition(rc.issuer, wi.IssuerConditionAuthenticationUpdated, metav1.ConditionTrue, "AuthenticationRestored", "OpenShift Authentication resource restored to default")
	}

	// Remove finalizer to allow deletion to proceed
	rc.log.Info("Removing finalizer")
	controllerutil.RemoveFinalizer(rc.issuer, issuerFinalizer)
	if err := rc.reconciler.Update(rc.ctx, rc.issuer); err != nil {
		rc.log.Error(err, "Failed to remove finalizer")
		return ctrl.Result{}, err
	}

	rc.log.Info("Successfully completed Issuer deletion")
	return ctrl.Result{}, nil
}

// generateAndUploadOIDCDocuments generates and uploads the OIDC discovery document and JWKS
func (rc *issuerReconcileContext) generateAndUploadOIDCDocuments(issuerURL, storageAccountName, blobContainerName string) error {
	// Generate discovery document
	rc.log.Info("Generating OIDC discovery document")
	discoveryJSON, err := utils.GenerateDiscoveryJSON(issuerURL)
	if err != nil {
		return fmt.Errorf("failed to generate discovery document: %w", err)
	}

	// Generate public key from private key
	rc.log.Info("Generating public key from private key")
	publicKeyPEM, err := utils.GenerateIssuerPublicKey(rc.ctx, rc.config)
	if err != nil {
		return fmt.Errorf("failed to generate public key: %w", err)
	}

	// Generate JWKS document
	rc.log.Info("Generating JWKS document")
	jwksJSON, err := utils.GenerateJWKSJSONFromPEM(rc.ctx, publicKeyPEM)
	if err != nil {
		return fmt.Errorf("failed to generate JWKS document: %w", err)
	}

	// Upload discovery document
	rc.log.Info("Uploading OIDC discovery document")
	discoveryPath := ".well-known/openid-configuration"
	if err := rc.azureClient.UploadContentToBlob(rc.ctx, rc.config.ResourceGroup, storageAccountName, blobContainerName, discoveryPath, []byte(discoveryJSON)); err != nil {
		return fmt.Errorf("failed to upload discovery document: %w", err)
	}

	// Upload JWKS document
	rc.log.Info("Uploading JWKS document")
	jwksPath := "openid/v1/jwks"
	if err := rc.azureClient.UploadContentToBlob(rc.ctx, rc.config.ResourceGroup, storageAccountName, blobContainerName, jwksPath, []byte(jwksJSON)); err != nil {
		return fmt.Errorf("failed to upload JWKS document: %w", err)
	}

	rc.log.Info("Successfully uploaded OIDC documents",
		"discoveryURL", fmt.Sprintf("https://%s.blob.core.windows.net/%s/%s", storageAccountName, blobContainerName, discoveryPath),
		"jwksURL", fmt.Sprintf("https://%s.blob.core.windows.net/%s/%s", storageAccountName, blobContainerName, jwksPath))

	return nil
}

// updateIssuerCondition updates a condition in the issuer status
func (r *IssuerReconciler) updateIssuerCondition(issuer *wi.Issuer, conditionType wi.IssuerConditionType, status metav1.ConditionStatus, reason, message string) {
	now := metav1.Now()

	// Find existing condition
	conditionIndex := -1
	for i, condition := range issuer.Status.Conditions {
		if condition.Type == conditionType {
			conditionIndex = i
			break
		}
	}

	newCondition := wi.IssuerCondition{
		Type:               conditionType,
		Status:             status,
		LastTransitionTime: now,
		Reason:             reason,
		Message:            message,
	}

	if conditionIndex >= 0 {
		// Update existing condition if status changed
		if issuer.Status.Conditions[conditionIndex].Status != status {
			issuer.Status.Conditions[conditionIndex] = newCondition
		} else {
			// Keep the old LastTransitionTime if status hasn't changed
			issuer.Status.Conditions[conditionIndex].Reason = reason
			issuer.Status.Conditions[conditionIndex].Message = message
		}
	} else {
		// Add new condition
		issuer.Status.Conditions = append(issuer.Status.Conditions, newCondition)
	}
}

// findIssuersForSecret finds all Issuers that reference a Secret based on label selector
func (r *IssuerReconciler) findIssuersForSecret(ctx context.Context, secret client.Object) []reconcile.Request {
	log := logf.FromContext(ctx)

	// List all Issuers
	issuerList := &wi.IssuerList{}
	if err := r.List(ctx, issuerList); err != nil {
		log.Error(err, "Failed to list Issuers for secret mapping")
		return []reconcile.Request{}
	}

	var requests []reconcile.Request
	for _, issuer := range issuerList.Items {
		// Check if the secret's labels match the issuer's selector
		if issuer.Spec.SecretSelector == nil {
			continue
		}

		// Check if all matchLabels from the selector are present in the secret
		matches := true
		for key, value := range issuer.Spec.SecretSelector.MatchLabels {
			if secretValue, exists := secret.GetLabels()[key]; !exists || secretValue != value {
				matches = false
				break
			}
		}

		if matches {
			log.Info("Secret matches Issuer selector, triggering reconciliation",
				"secret", secret.GetName(),
				"secretNamespace", secret.GetNamespace(),
				"issuer", issuer.Name,
				"issuerNamespace", issuer.Namespace)
			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKey{
					Name:      issuer.Name,
					Namespace: issuer.Namespace,
				},
			})
		}
	}

	return requests
}

// SetupWithManager sets up the controller with the Manager.
func (r *IssuerReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&wi.Issuer{}, builder.WithPredicates(predicate.Funcs{
			CreateFunc: func(e event.CreateEvent) bool {
				return true // Always reconcile on creation
			},
			UpdateFunc: func(e event.UpdateEvent) bool {
				oldIssuer, ok := e.ObjectOld.(*wi.Issuer)
				if !ok {
					return false
				}
				newIssuer, ok := e.ObjectNew.(*wi.Issuer)
				if !ok {
					return false
				}
				// Only reconcile if spec changed
				return oldIssuer.Spec != newIssuer.Spec
			},
			DeleteFunc: func(e event.DeleteEvent) bool {
				return true // Always reconcile on deletion
			},
		})).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.findIssuersForSecret),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc: func(e event.CreateEvent) bool {
					// Only watch secrets that have labels (potential config secrets)
					return len(e.Object.GetLabels()) > 0
				},
				UpdateFunc: func(e event.UpdateEvent) bool {
					// Reconcile if secret data or labels changed
					oldSecret, ok := e.ObjectOld.(*corev1.Secret)
					if !ok {
						return false
					}
					newSecret, ok := e.ObjectNew.(*corev1.Secret)
					if !ok {
						return false
					}

					// Check if labels changed
					oldLabels := oldSecret.GetLabels()
					newLabels := newSecret.GetLabels()
					if len(oldLabels) != len(newLabels) {
						return true
					}
					for k, v := range oldLabels {
						if newLabels[k] != v {
							return true
						}
					}

					// Check if data changed
					if len(oldSecret.Data) != len(newSecret.Data) {
						return true
					}
					for k, v := range oldSecret.Data {
						if string(newSecret.Data[k]) != string(v) {
							return true
						}
					}

					return false
				},
				DeleteFunc: func(e event.DeleteEvent) bool {
					// Reconcile when a labeled secret is deleted
					return len(e.Object.GetLabels()) > 0
				},
			}),
		).
		Named("issuer").
		Complete(r)
}
