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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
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
	Scheme            *runtime.Scheme
	log               logr.Logger
	ctx               context.Context
	issuer            *wi.Issuer
	azureIssuerClient *utils.AzureIssuerClient
}

// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers/finalizers,verbs=update

// RBAC for secrets (can be in any namespace - controlled by label selector)
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch

// RBAC for service accounts (can be in any namespace - controlled by reference)
// +kubebuilder:rbac:groups="",resources=serviceaccounts,verbs=get;list;watch

// RBAC for OpenShift cluster authentication resource
// +kubebuilder:rbac:groups=config.openshift.io,resources=authentications,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=config.openshift.io,resources=authentications/status,verbs=get;update;patch

func (r *IssuerReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	r.ctx = ctx
	r.log = logf.FromContext(ctx)
	r.log.Info("Reconciling Issuer", "namespace", req.Namespace, "name", req.Name)

	r.issuer = &wi.Issuer{}
	if err := r.Get(ctx, req.NamespacedName, r.issuer); err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Handle deletion first, before creating Azure clients
	if r.issuer.DeletionTimestamp != nil {
		r.log.Info("Handling Issuer deletion")
		return r.handleDeletion()
	}

	r.log.Info("Creating Azure client credential")
	azureCredential, err := utils.NewAzureClientCredential(ctx, r.Client, r.issuer.Namespace, r.issuer.Spec.Credential)
	if err != nil {
		return r.HandleError(err, "ResourceCreationFailed", "Failed to create Azure client credential", true)
	}

	r.log.Info("Creating Azure issuer client")
	r.azureIssuerClient, err = utils.NewAzureIssuerClient(azureCredential, r.issuer)
	if err != nil {
		return r.HandleError(err, "ResourceCreationFailed", "Failed to create Azure issuer client", true)
	}

	r.log.Info("Adding finalizer")
	if !controllerutil.ContainsFinalizer(r.issuer, issuerFinalizer) {
		controllerutil.AddFinalizer(r.issuer, issuerFinalizer)
		if err := r.Update(ctx, r.issuer); err != nil {
			return r.HandleError(err, "FinalizerAddFailed", "Failed to add finalizer", true)
		}
	}

	r.log.Info("Creating or updating resource group")
	resourceGroup, err := r.azureIssuerClient.CreateOrUpdateResourceGroup(ctx)
	if err != nil {
		return r.HandleError(err, "ResourceGroupFailed", "Failed to create or update resource group", true)
	}
	r.updateResourceStatus(&wi.AzureIssuerResource{
		ID:            *resourceGroup.ID,
		Type:          "ResourceGroup",
		Name:          *resourceGroup.Name,
		ResourceGroup: *resourceGroup.Name,
		Location:      *resourceGroup.Location,
	})

	r.log.Info("Creating or updating storage account")
	storageAccount, err := r.azureIssuerClient.CreateStorageAccount(ctx)
	if err != nil {
		return r.HandleError(err, "StorageAccountFailed", "Failed to create storage account", true)
	}
	r.updateResourceStatus(&wi.AzureIssuerResource{
		ID:            *storageAccount.ID,
		Type:          "StorageAccount",
		Name:          *storageAccount.Name,
		ResourceGroup: *resourceGroup.Name,
		Location:      *storageAccount.Location,
	})

	r.log.Info("Creating or updating blob container")
	blobContainer, err := r.azureIssuerClient.CreateBlobContainer(ctx)
	if err != nil {
		return r.HandleError(err, "BlobContainerFailed", "Failed to create blob container", true)
	}
	r.updateResourceStatus(&wi.AzureIssuerResource{
		ID:            *blobContainer.ID,
		Type:          "BlobContainer",
		Name:          *blobContainer.Name,
		ResourceGroup: *resourceGroup.Name,
		Location:      *storageAccount.Location,
	})

	r.log.Info("Uploading OIDC documents")
	if err := r.azureIssuerClient.UploadOIDCDocuments(ctx, r.Client); err != nil {
		return r.HandleError(err, "OIDCUploadFailed", "Failed to upload OIDC documents", true)
	}
	r.issuer.Status.IssuerURL = r.azureIssuerClient.GetIssuerURL()

	r.log.Info("Updating OpenShift authentication issuer")
	err = utils.UpdateOpenShiftAuthenticationIssuer(ctx, r.Client, r.issuer.Status.IssuerURL)
	if err != nil {
		return r.HandleError(err, "SAIssuerUpdateFailed", "Failed to update OpenShift authentication issuer", false)
	}

	r.log.Info("Reconcile success")
	return r.HandleSuccess()
}

func (r *IssuerReconciler) HandleSuccess() (ctrl.Result, error) {
	r.log.Info("Handling success")
	r.updateIssuerCondition(wi.IssuerConditionReady, metav1.ConditionTrue, "", "Issuer is ready")

	err := r.Status().Update(r.ctx, r.issuer)
	return ctrl.Result{Requeue: errors.IsConflict(err)}, nil
}

func (r *IssuerReconciler) HandleError(err error, reason string, message string, requeue bool) (ctrl.Result, error) {
	r.log.Info("Handling error")

	r.updateIssuerCondition(wi.IssuerConditionReady, metav1.ConditionFalse, reason, err.Error())

	return ctrl.Result{Requeue: requeue}, r.Status().Update(r.ctx, r.issuer)
}

func (r *IssuerReconciler) updateResourceStatus(resource *wi.AzureIssuerResource) {
	if resource == nil {
		return
	}

	for i, existing := range r.issuer.Status.AzureResourcesCreated {
		if existing.ID != "" && existing.ID == resource.ID {
			r.issuer.Status.AzureResourcesCreated[i] = *resource
			return
		}
	}

	r.issuer.Status.AzureResourcesCreated = append(r.issuer.Status.AzureResourcesCreated, *resource)
}

// handleDeletion handles the deletion of an Issuer resource
func (r *IssuerReconciler) handleDeletion() (ctrl.Result, error) {
	r.log.Info("Handling Issuer deletion", "name", r.issuer.Name)

	// Check if finalizer is present
	if !controllerutil.ContainsFinalizer(r.issuer, issuerFinalizer) {
		// Finalizer already removed, nothing to do
		return ctrl.Result{}, nil
	}

	// Check deletion policy
	if r.issuer.Spec.DeletionPolicy == "remove" {
		// Create Azure clients only if we need to delete resources
		azureCredential, err := utils.NewAzureClientCredential(r.ctx, r.Client, r.issuer.Namespace, r.issuer.Spec.Credential)
		if err != nil {
			r.log.Error(err, "Failed to create Azure client credential during deletion, will skip resource cleanup")
			// Continue with finalizer removal even if credentials fail
		} else {
			r.azureIssuerClient, err = utils.NewAzureIssuerClient(azureCredential, r.issuer)
			if err != nil {
				r.log.Error(err, "Failed to create Azure issuer client during deletion, will skip resource cleanup")
				// Continue with finalizer removal even if client creation fails
			} else {
				// Clean up all Azure resources created by the operator for this issuer
				r.log.Info("Cleaning up all Azure resources created by the operator for this issuer")
				if err := r.azureIssuerClient.Delete(r.ctx); err != nil {
					r.log.Error(err, "Failed to delete Azure issuer resources")
					// Continue with finalizer removal even if deletion fails
				}
			}
		}
	}

	// Remove finalizer to allow deletion to proceed
	r.log.Info("Removing finalizer")
	controllerutil.RemoveFinalizer(r.issuer, issuerFinalizer)
	if err := r.Update(r.ctx, r.issuer); err != nil {
		if errors.IsConflict(err) {
			r.log.Info("Conflict removing finalizer, will requeue")
			return ctrl.Result{Requeue: true}, nil
		}
		r.log.Error(err, "Failed to remove finalizer")
		return ctrl.Result{}, err
	}

	r.log.Info("Successfully completed Issuer deletion")
	return ctrl.Result{}, nil
}

// updateIssuerCondition updates a condition in the issuer status
func (r *IssuerReconciler) updateIssuerCondition(conditionType wi.IssuerConditionType, status metav1.ConditionStatus, reason, message string) {
	now := metav1.Now()

	// Find existing condition
	conditionIndex := -1
	for i, condition := range r.issuer.Status.Conditions {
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
		if r.issuer.Status.Conditions[conditionIndex].Status != status {
			r.issuer.Status.Conditions[conditionIndex] = newCondition
		} else {
			// Keep the old LastTransitionTime if status hasn't changed
			r.issuer.Status.Conditions[conditionIndex].Reason = reason
			r.issuer.Status.Conditions[conditionIndex].Message = message
		}
	} else {
		// Add new condition
		r.issuer.Status.Conditions = append(r.issuer.Status.Conditions, newCondition)
	}
}

// findIssuersForSecret finds all Issuers that reference a specific secret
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
		// Check if the issuer references this secret
		if issuer.Spec.Credential.SecretCredential != nil &&
			issuer.Spec.Credential.SecretCredential.SecretName == secret.GetName() &&
			issuer.Namespace == secret.GetNamespace() {
			log.Info("Secret matches Issuer reference, triggering reconciliation",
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

// findIssuersForServiceAccount finds all Issuers that reference a specific service account
func (r *IssuerReconciler) findIssuersForServiceAccount(ctx context.Context, serviceAccount client.Object) []reconcile.Request {
	log := logf.FromContext(ctx)

	// List all Issuers
	issuerList := &wi.IssuerList{}
	if err := r.List(ctx, issuerList); err != nil {
		log.Error(err, "Failed to list Issuers for service account mapping")
		return []reconcile.Request{}
	}

	var requests []reconcile.Request
	for _, issuer := range issuerList.Items {
		// Check if the issuer references this service account
		if issuer.Spec.Credential.ServiceAccountCredential != nil &&
			issuer.Spec.Credential.ServiceAccountCredential.ServiceAccountName == serviceAccount.GetName() &&
			issuer.Namespace == serviceAccount.GetNamespace() {
			log.Info("ServiceAccount matches Issuer reference, triggering reconciliation",
				"serviceAccount", serviceAccount.GetName(),
				"serviceAccountNamespace", serviceAccount.GetNamespace(),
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
				// Reconcile if spec changed
				if !equality.Semantic.DeepEqual(oldIssuer.Spec, newIssuer.Spec) {
					return true
				}
				// Reconcile if deletion timestamp was added (deletion triggered)
				if oldIssuer.DeletionTimestamp == nil && newIssuer.DeletionTimestamp != nil {
					return true
				}
				return false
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
					return true // Watch all secret creations
				},
				UpdateFunc: func(e event.UpdateEvent) bool {
					// Reconcile if secret data changed
					oldSecret, ok := e.ObjectOld.(*corev1.Secret)
					if !ok {
						return false
					}
					newSecret, ok := e.ObjectNew.(*corev1.Secret)
					if !ok {
						return false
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
					return true // Watch all secret deletions
				},
			}),
		).
		Watches(
			&corev1.ServiceAccount{},
			handler.EnqueueRequestsFromMapFunc(r.findIssuersForServiceAccount),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc: func(e event.CreateEvent) bool {
					return true // Watch all service account creations
				},
				UpdateFunc: func(e event.UpdateEvent) bool {
					// Reconcile if service account annotations changed (for workload identity)
					oldSA, ok := e.ObjectOld.(*corev1.ServiceAccount)
					if !ok {
						return false
					}
					newSA, ok := e.ObjectNew.(*corev1.ServiceAccount)
					if !ok {
						return false
					}

					// Check if annotations changed
					if len(oldSA.Annotations) != len(newSA.Annotations) {
						return true
					}
					for k, v := range oldSA.Annotations {
						if newSA.Annotations[k] != v {
							return true
						}
					}
					return false
				},
				DeleteFunc: func(e event.DeleteEvent) bool {
					return true // Watch all service account deletions
				},
			}),
		).
		Named("issuer").
		Complete(r)
}
