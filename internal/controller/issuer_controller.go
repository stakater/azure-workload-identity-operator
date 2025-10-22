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

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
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

// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers/finalizers,verbs=update

// RBAC for secrets (Azure credentials and SA signing keys)
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch

// RBAC for OpenShift cluster authentication resource
// +kubebuilder:rbac:groups=config.openshift.io,resources=authentications,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=config.openshift.io,resources=authentications/status,verbs=get;update;patch

func (r *IssuerReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)
	log.Info("Reconciling Issuer", "namespace", req.Namespace, "name", req.Name)

	// Fetch the Issuer instance
	issuer := &workloadidentityv1alpha1.Issuer{}
	if err := r.Get(ctx, req.NamespacedName, issuer); err != nil {
		if errors.IsNotFound(err) {
			log.Info("Issuer resource not found. Ignoring since object must be deleted.")
			return ctrl.Result{}, nil
		}
		log.Error(err, "Failed to get Issuer")
		return ctrl.Result{}, err
	}

	// Handle deletion
	if issuer.DeletionTimestamp != nil {
		return r.handleDeletion(ctx, issuer, log)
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

	// Handle normal reconciliation
	return r.handleReconciliation(ctx, issuer, log)
}

// handleReconciliation handles the normal reconciliation of an Issuer resource
func (r *IssuerReconciler) handleReconciliation(ctx context.Context, issuer *workloadidentityv1alpha1.Issuer, log logr.Logger) (ctrl.Result, error) {
	log.Info("Handling Issuer reconciliation", "name", issuer.Name)

	// Step 1: Load Azure credentials from the secret
	log.Info("Loading Azure credentials from secret")
	azureCreds, err := utils.GetAzureCredentials(ctx, r.Client, issuer)
	if err != nil {
		log.Error(err, "Failed to load Azure credentials")
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "CredentialsLoadFailed", err.Error())
		return ctrl.Result{}, err
	}
	log.Info("Successfully loaded Azure credentials", "tenantID", azureCreds.TenantID, "clientID", azureCreds.ClientID)

	// Step 2: Resolve Azure metadata (resource group, subscription ID) from ValueOrSecretRef
	log.Info("Resolving Azure resource group")
	resourceGroup, err := utils.ResolveValueOrSecretRef(ctx, r.Client, issuer, issuer.Spec.AzureResourceGroup)
	if err != nil {
		log.Error(err, "Failed to resolve Azure resource group")
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "ResourceGroupResolveFailed", err.Error())
		return ctrl.Result{}, err
	}
	log.Info("Successfully resolved Azure resource group", "resourceGroup", resourceGroup)

	log.Info("Resolving Azure subscription ID")
	subscriptionID, err := utils.ResolveValueOrSecretRef(ctx, r.Client, issuer, issuer.Spec.AzureSubscriptionID)
	if err != nil {
		log.Error(err, "Failed to resolve Azure subscription ID")
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "SubscriptionIDResolveFailed", err.Error())
		return ctrl.Result{}, err
	}
	log.Info("Successfully resolved Azure subscription ID", "subscriptionID", subscriptionID)

	// Step 3: Create Azure client
	log.Info("Creating Azure client")
	azureClient, err := utils.NewAzureClient(
		azureCreds.TenantID,
		azureCreds.ClientID,
		azureCreds.ClientSecret,
		subscriptionID,
	)
	if err != nil {
		log.Error(err, "Failed to create Azure client")
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "AzureClientCreationFailed", err.Error())
		return ctrl.Result{}, err
	}
	log.Info("Successfully created Azure client")

	// Step 3: Create Azure resources (storage account, blob container)
	log.Info("Creating Azure resources", "resourceGroup", resourceGroup, "storageAccount", issuer.Spec.StorageAccountName)

	// Determine creation policy
	creationPolicy := utils.CreationPolicyOverride
	if issuer.Spec.CreationPolicy == "replace" {
		creationPolicy = utils.CreationPolicyReplace
	}

	storageConfig := utils.StorageConfig{
		StorageAccountName: issuer.Spec.StorageAccountName,
		ResourceGroup:      resourceGroup,
		Location:           issuer.Spec.AzureLocation,
		BlobContainerName:  issuer.Spec.BlobContainerName,
		CreationPolicy:     creationPolicy,
	}

	issuerURL, err := azureClient.CreateIssuerResources(ctx, storageConfig)
	if err != nil {
		log.Error(err, "Failed to create Azure resources")
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionAzureResourcesCreated, metav1.ConditionFalse, "ResourceCreationFailed", err.Error())
		return ctrl.Result{}, err
	}
	log.Info("Successfully created Azure resources", "issuerURL", issuerURL)

	// Update condition for Azure resources created
	r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionAzureResourcesCreated, metav1.ConditionTrue, "ResourcesCreated", "Azure resources created successfully")

	// Step 4: Update issuer status with the issuer URL
	issuer.Status.IssuerURL = issuerURL
	issuer.Status.ObservedGeneration = issuer.Generation
	issuer.Status.AzureResourcesCreated = []string{
		resourceGroup,
		issuer.Spec.StorageAccountName,
		issuer.Spec.BlobContainerName,
	}

	// Update Ready condition
	r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionTrue, "IssuerReady", "Issuer is ready")

	// Update status
	if err := r.Status().Update(ctx, issuer); err != nil {
		log.Error(err, "Failed to update Issuer status")
		return ctrl.Result{}, err
	}

	log.Info("Successfully reconciled Issuer", "issuerURL", issuerURL)
	return ctrl.Result{}, nil
}

// handleDeletion handles the deletion of an Issuer resource
func (r *IssuerReconciler) handleDeletion(ctx context.Context, issuer *workloadidentityv1alpha1.Issuer, log logr.Logger) (ctrl.Result, error) {
	log.Info("Handling Issuer deletion", "name", issuer.Name)

	// Check if finalizer is present
	if !controllerutil.ContainsFinalizer(issuer, issuerFinalizer) {
		// Finalizer already removed, nothing to do
		return ctrl.Result{}, nil
	}

	// Check deletion policy
	if issuer.Spec.DeletionPolicy == "keep" {
		log.Info("Deletion policy is 'keep', skipping Azure resource cleanup")
		// Remove finalizer without cleaning up Azure resources
		controllerutil.RemoveFinalizer(issuer, issuerFinalizer)
		if err := r.Update(ctx, issuer); err != nil {
			log.Error(err, "Failed to remove finalizer")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Load Azure credentials for cleanup
	log.Info("Loading Azure credentials for cleanup")
	azureCreds, err := utils.GetAzureCredentials(ctx, r.Client, issuer)
	if err != nil {
		log.Error(err, "Failed to load Azure credentials for cleanup")
		// Update condition to reflect the error
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "CleanupFailed", "Failed to load Azure credentials for cleanup")
		r.Status().Update(ctx, issuer)
		// Still remove finalizer to allow deletion to proceed
		controllerutil.RemoveFinalizer(issuer, issuerFinalizer)
		if err := r.Update(ctx, issuer); err != nil {
			log.Error(err, "Failed to remove finalizer")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Resolve subscription ID for cleanup
	log.Info("Resolving Azure subscription ID for cleanup")
	subscriptionID, err := utils.ResolveValueOrSecretRef(ctx, r.Client, issuer, issuer.Spec.AzureSubscriptionID)
	if err != nil {
		log.Error(err, "Failed to resolve Azure subscription ID for cleanup")
		// Update condition to reflect the error but still proceed with finalizer removal
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "CleanupFailed", "Failed to resolve subscription ID for cleanup")
		r.Status().Update(ctx, issuer)
		// Still remove finalizer to allow deletion to proceed
		controllerutil.RemoveFinalizer(issuer, issuerFinalizer)
		if err := r.Update(ctx, issuer); err != nil {
			log.Error(err, "Failed to remove finalizer")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Create Azure client for cleanup
	log.Info("Creating Azure client for cleanup")
	azureClient, err := utils.NewAzureClient(
		azureCreds.TenantID,
		azureCreds.ClientID,
		azureCreds.ClientSecret,
		subscriptionID,
	)
	if err != nil {
		log.Error(err, "Failed to create Azure client for cleanup")
		// Update condition to reflect the error
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "CleanupFailed", "Failed to create Azure client for cleanup")
		r.Status().Update(ctx, issuer)
		// Still remove finalizer to allow deletion to proceed
		controllerutil.RemoveFinalizer(issuer, issuerFinalizer)
		if err := r.Update(ctx, issuer); err != nil {
			log.Error(err, "Failed to remove finalizer")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Resolve resource group for cleanup
	log.Info("Resolving Azure resource group for cleanup")
	resourceGroup, err := utils.ResolveValueOrSecretRef(ctx, r.Client, issuer, issuer.Spec.AzureResourceGroup)
	if err != nil {
		log.Error(err, "Failed to resolve Azure resource group for cleanup")
		// Update condition to reflect the error but still proceed with finalizer removal
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "CleanupFailed", "Failed to resolve resource group for cleanup")
		r.Status().Update(ctx, issuer)
		// Still remove finalizer to allow deletion to proceed
		controllerutil.RemoveFinalizer(issuer, issuerFinalizer)
		if err := r.Update(ctx, issuer); err != nil {
			log.Error(err, "Failed to remove finalizer")
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Clean up Azure resources
	log.Info("Cleaning up Azure resources", "resourceGroup", resourceGroup, "storageAccount", issuer.Spec.StorageAccountName)

	err = azureClient.DeleteIssuerResources(ctx, resourceGroup, issuer.Spec.StorageAccountName)
	if err != nil {
		log.Error(err, "Failed to delete Azure resources")
		// Update condition to reflect the error but still proceed with finalizer removal
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "CleanupFailed", "Failed to delete Azure resources")
		r.Status().Update(ctx, issuer)
	} else {
		log.Info("Successfully deleted Azure resources")
		// Update condition to reflect successful cleanup
		r.updateIssuerCondition(issuer, workloadidentityv1alpha1.IssuerConditionReady, metav1.ConditionFalse, "CleanupCompleted", "Azure resources cleaned up successfully")
		r.Status().Update(ctx, issuer)
	}

	// Remove finalizer to allow deletion to proceed
	log.Info("Removing finalizer")
	controllerutil.RemoveFinalizer(issuer, issuerFinalizer)
	if err := r.Update(ctx, issuer); err != nil {
		log.Error(err, "Failed to remove finalizer")
		return ctrl.Result{}, err
	}

	log.Info("Successfully completed Issuer deletion")
	return ctrl.Result{}, nil
}

// updateIssuerCondition updates a condition in the issuer status
func (r *IssuerReconciler) updateIssuerCondition(issuer *workloadidentityv1alpha1.Issuer, conditionType workloadidentityv1alpha1.IssuerConditionType, status metav1.ConditionStatus, reason, message string) {
	now := metav1.Now()

	// Find existing condition
	conditionIndex := -1
	for i, condition := range issuer.Status.Conditions {
		if condition.Type == conditionType {
			conditionIndex = i
			break
		}
	}

	newCondition := workloadidentityv1alpha1.IssuerCondition{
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

// SetupWithManager sets up the controller with the Manager.
func (r *IssuerReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workloadidentityv1alpha1.Issuer{}, builder.WithPredicates(predicate.Funcs{
			CreateFunc: func(e event.CreateEvent) bool {
				return true // Always reconcile on creation
			},
			UpdateFunc: func(e event.UpdateEvent) bool {
				oldIssuer, ok := e.ObjectOld.(*workloadidentityv1alpha1.Issuer)
				if !ok {
					return false
				}
				newIssuer, ok := e.ObjectNew.(*workloadidentityv1alpha1.Issuer)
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
		Named("issuer").
		Complete(r)
}
