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
	"strings"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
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
	workloadidentityFinalizer              = "workloadidentity.stakater.com/workloadidentity-finalizer"
	workloadIdentityOwnerNameLabelKey      = "workloadidentity.stakater.com/owner-name"
	workloadIdentityOwnerNamespaceLabelKey = "workloadidentity.stakater.com/owner-namespace"
	workloadIdentityDiscoveryLabelKey      = "workloadidentity.stakater.com/discovery/enabled"
)

// WorkloadidentityReconciler reconciles a Workloadidentity object
type WorkloadidentityReconciler struct {
	client.Client
	Scheme           *runtime.Scheme
	log              logr.Logger
	ctx              context.Context
	workloadidentity *wi.Workloadidentity
	original         *wi.Workloadidentity
	azureWiClient    *utils.AzureWorkloadIdentityClient
}

// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=workloadidentities,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=workloadidentities/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=workloadidentities/finalizers,verbs=update
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=issuers,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=serviceaccounts,verbs=get;list;watch;create;update;patch

func (r *WorkloadidentityReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	r.ctx = ctx
	r.log = logf.FromContext(ctx)
	r.log.Info("Reconciling Workloadidentity", "namespace", req.Namespace, "name", req.Name)

	r.workloadidentity = &wi.Workloadidentity{}
	if err := r.Get(ctx, req.NamespacedName, r.workloadidentity); err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	r.original = r.workloadidentity.DeepCopy()

	// Create Azure client credential
	r.log.Info("Creating Azure client credential")
	azureCredential, err := utils.NewAzureClientCredential(r.ctx, r.Client, r.workloadidentity.Namespace, r.workloadidentity.Spec.Credential)
	if err != nil {
		return r.handleError(err, "AzureCredentialCreationFailed", "Failed to create Azure client credential")
	}

	// Create Azure workload identity client
	r.log.Info("Creating Azure workload identity client")
	r.azureWiClient, err = utils.NewAzureWorkloadIdentityClient(azureCredential, r.workloadidentity)
	if err != nil {
		return r.handleError(err, "AzureClientInitializationFailed", "Failed to initialize Azure workload identity client")
	}

	// Handle deletion
	r.log.Info("Handling Workloadidentity deletion")
	if r.workloadidentity.DeletionTimestamp != nil {
		r.log.Info("Handling Workloadidentity deletion")
		return r.handleDeletion()
	}

	// Add finalizer
	r.log.Info("Adding finalizer")
	if !controllerutil.ContainsFinalizer(r.workloadidentity, workloadidentityFinalizer) {
		controllerutil.AddFinalizer(r.workloadidentity, workloadidentityFinalizer)
		if err := r.Update(r.ctx, r.workloadidentity); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Get Issuer to retrieve issuer URL for federated credential
	r.log.Info("Getting Issuer for issuer URL")
	issuer := &wi.Issuer{}
	issuerKey := types.NamespacedName{
		Name:      r.workloadidentity.Spec.IssuerRef.Name,
		Namespace: r.workloadidentity.Spec.IssuerRef.Namespace,
	}
	if issuerKey.Namespace == "" {
		issuerKey.Namespace = r.workloadidentity.Namespace
	}
	if err := r.Get(r.ctx, issuerKey, issuer); err != nil {
		if errors.IsNotFound(err) {
			return r.handleError(err, "IssuerNotFound", "Failed to get Issuer resource")
		}

		return r.handleError(err, "IssuerNotFound", "Failed to get Issuer resource")
	}

	if issuer.Status.IssuerURL == "" {
		return r.handleError(fmt.Errorf("issuer URL not available"), "IssuerNotReady", "Issuer does not have issuer URL set")
	}

	// Ensure workload identity
	r.log.Info("Ensuring workload identity")
	response, err := r.azureWiClient.EnsureWorkloadIdentity(r.ctx)
	if err != nil {
		return r.handleError(err, "WorkloadIdentityReconcileFailed", "Failed to ensure workload identity")
	}
	r.workloadidentity.Status.WorkloadIdentityId = *response.ID
	err = r.updateResourceStatus(&wi.AzureWorkloadIdentityResource{
		ID:   *response.ID,
		Name: *response.Name,
		Type: "WorkloadIdentity",
	})
	if err != nil {
		return r.handleError(err, "ResourceStatusUpdateFailed", "Failed to update resource status")
	}

	// Ensure federated identity credential
	r.log.Info("Ensuring federated identity credential")
	if err := r.azureWiClient.EnsureFederatedIdentityCredential(r.ctx, issuer.Status.IssuerURL); err != nil {
		return r.handleError(err, "FederatedCredentialFailed", "Failed to ensure federated identity credential")
	}

	// Ensure permissions
	r.log.Info("Ensuring permissions")
	roleAssignments, err := r.azureWiClient.EnsurePermissions(r.ctx, r.Client)
	if err != nil {
		return r.handleError(err, "RoleAssignmentReconcileFailed", "Failed to ensure role assignments")
	}

	for _, roleAssignment := range roleAssignments {
		err = r.updateResourceStatus(&wi.AzureWorkloadIdentityResource{
			ID:   *roleAssignment.ID,
			Name: *roleAssignment.Name,
			Type: "RoleAssignment",
		})
		if err != nil {
			return r.handleError(err, "ResourceStatusUpdateFailed", "Failed to update resource status")
		}
	}

	// Create service account
	r.log.Info("Ensuring service account")
	clientID := *response.Properties.ClientID
	tenantID := azureCredential.Credential.TenantID
	err = r.ensureWIServiceAccount(r.ctx, clientID, tenantID)
	if err != nil {
		return r.handleError(err, "ServiceAccountReconcileFailed", "Failed to create service account")
	}

	return r.handleSuccess()
}

func (r *WorkloadidentityReconciler) handleSuccess() (ctrl.Result, error) {
	r.log.Info("Handling success")
	r.updateWorkloadidentityCondition(wi.WorkloadIdentityConditionReady, metav1.ConditionTrue, "Ready", "Workloadidentity is ready")
	return ctrl.Result{}, r.Status().Patch(r.ctx, r.workloadidentity, client.MergeFrom(r.original))
}

func (r *WorkloadidentityReconciler) handleError(err error, reason string, message string) (ctrl.Result, error) {
	detailedMessage := fmt.Sprintf("%s: %v", message, err)
	r.log.Info("Handling error", "reason", reason, "message", detailedMessage)
	r.updateWorkloadidentityCondition(wi.WorkloadIdentityConditionReady, metav1.ConditionFalse, reason, detailedMessage)
	return ctrl.Result{}, r.Status().Patch(r.ctx, r.workloadidentity, client.MergeFrom(r.original))
}

func (r *WorkloadidentityReconciler) updateResourceStatus(resource *wi.AzureWorkloadIdentityResource) error {
	if resource == nil {
		return nil
	}

	for i, existing := range r.workloadidentity.Status.AzureResourcesCreated {
		if existing.ID != "" && existing.ID == resource.ID {
			r.workloadidentity.Status.AzureResourcesCreated[i] = *resource
			r.workloadidentity.Status.ObservedGeneration = r.workloadidentity.Generation
			return nil
		}
	}

	r.workloadidentity.Status.AzureResourcesCreated = append(r.workloadidentity.Status.AzureResourcesCreated, *resource)
	r.workloadidentity.Status.ObservedGeneration = r.workloadidentity.Generation

	return r.Status().Patch(r.ctx, r.workloadidentity, client.MergeFrom(r.original))
}

func (r *WorkloadidentityReconciler) updateWorkloadidentityCondition(conditionType wi.WorkloadIdentityConditionType, status metav1.ConditionStatus, reason string, message string) {
	apimeta.SetStatusCondition(&r.workloadidentity.Status.Conditions, metav1.Condition{
		Type:    string(conditionType),
		Status:  status,
		Reason:  reason,
		Message: message,
	})
}

func (r *WorkloadidentityReconciler) handleDeletion() (ctrl.Result, error) {
	r.log.Info("Handling Workloadidentity deletion", "name", r.workloadidentity.Name)

	// Check if finalizer is present
	if !controllerutil.ContainsFinalizer(r.workloadidentity, workloadidentityFinalizer) {
		// Finalizer already removed, nothing to do
		return ctrl.Result{}, nil
	}

	// Check deletion policy
	if r.workloadidentity.Spec.DeletionPolicy == "remove" {
		// Delete service account if it's in a different namespace (cross-namespace scenario)
		// For same-namespace, Kubernetes will handle deletion via owner reference
		if r.workloadidentity.Namespace != r.workloadidentity.Spec.TargetNamespace {
			err := r.deleteWIServiceAccount(r.ctx)
			if err != nil {
				r.log.Error(err, "Failed to delete service account, will continue with cleanup")
				// Continue with cleanup even if service account deletion fails
			}
		}

		// Delete Azure resources using the existing client
		if r.azureWiClient != nil {
			r.log.Info("Deleting Azure workload identity resources")
			err := r.azureWiClient.DeleteWorkloadIdentity(r.ctx, r.Client)
			if err != nil {
				r.log.Error(err, "Failed to delete Azure workload identity, will continue with finalizer removal")
				// Continue with finalizer removal even if deletion fails
			} else {
				r.log.Info("Successfully deleted Azure workload identity resources")
			}
		}
	}

	// Remove finalizer
	controllerutil.RemoveFinalizer(r.workloadidentity, workloadidentityFinalizer)
	if err := r.Update(r.ctx, r.workloadidentity); err != nil {
		return ctrl.Result{}, err
	}

	r.log.Info("Successfully completed Workloadidentity deletion")
	return ctrl.Result{}, nil
}

func (r *WorkloadidentityReconciler) ensureWIServiceAccount(ctx context.Context, clientID string, tenantID string) error {
	serviceAccount := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      r.workloadidentity.Spec.ServiceAccountName,
			Namespace: r.workloadidentity.Spec.TargetNamespace,
		},
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, serviceAccount, func() error {
		// Set owner reference only if service account is in the same namespace as WorkloadIdentity
		// Kubernetes doesn't allow cross-namespace owner references
		if r.workloadidentity.Namespace == r.workloadidentity.Spec.TargetNamespace {
			if err := controllerutil.SetControllerReference(r.workloadidentity, serviceAccount, r.Scheme); err != nil {
				return err
			}
		} else {
			// For cross-namespace, add labels to identify the owner instead
			if serviceAccount.Labels == nil {
				serviceAccount.Labels = make(map[string]string)
			}
			serviceAccount.Labels[workloadIdentityOwnerNameLabelKey] = r.workloadidentity.Name
			serviceAccount.Labels[workloadIdentityOwnerNamespaceLabelKey] = r.workloadidentity.Namespace
		}

		// Ensure annotations are set/updated
		if serviceAccount.Annotations == nil {
			serviceAccount.Annotations = make(map[string]string)
		}
		serviceAccount.Annotations["azure.workload.identity/client-id"] = clientID
		serviceAccount.Annotations["azure.workload.identity/tenant-id"] = tenantID

		return nil
	})

	return err
}

func (r *WorkloadidentityReconciler) deleteWIServiceAccount(ctx context.Context) error {
	serviceAccount := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      r.workloadidentity.Spec.ServiceAccountName,
			Namespace: r.workloadidentity.Spec.TargetNamespace,
		},
	}

	// Check if service account exists
	err := r.Get(ctx, types.NamespacedName{
		Name:      serviceAccount.Name,
		Namespace: serviceAccount.Namespace,
	}, serviceAccount)
	if err != nil {
		if errors.IsNotFound(err) {
			// Service account doesn't exist, nothing to delete
			r.log.Info("Service account does not exist, skipping deletion", "namespace", serviceAccount.Namespace, "name", serviceAccount.Name)
			return nil
		}
		return fmt.Errorf("failed to get service account: %w", err)
	}

	// Verify it's owned by this WorkloadIdentity (check labels for cross-namespace)
	if serviceAccount.Labels != nil {
		ownerName := serviceAccount.Labels[workloadIdentityOwnerNameLabelKey]
		ownerNamespace := serviceAccount.Labels[workloadIdentityOwnerNamespaceLabelKey]
		if ownerName != r.workloadidentity.Name || ownerNamespace != r.workloadidentity.Namespace {
			r.log.Info("Service account is not owned by this WorkloadIdentity, skipping deletion",
				"namespace", serviceAccount.Namespace,
				"name", serviceAccount.Name,
				"expectedOwner", fmt.Sprintf("%s/%s", r.workloadidentity.Namespace, r.workloadidentity.Name),
				"actualOwner", fmt.Sprintf("%s/%s", ownerNamespace, ownerName))
			return nil
		}
	} else if r.workloadidentity.Namespace != r.workloadidentity.Spec.TargetNamespace {
		// Cross-namespace scenario but no labels - might be managed by owner reference from another resource
		r.log.Info("Service account has no ownership labels, skipping deletion", "namespace", serviceAccount.Namespace, "name", serviceAccount.Name)
		return nil
	}

	// Delete the service account
	r.log.Info("Deleting service account", "namespace", serviceAccount.Namespace, "name", serviceAccount.Name)
	if err := r.Delete(ctx, serviceAccount); err != nil {
		if errors.IsNotFound(err) {
			// Already deleted, nothing to do
			return nil
		}
		return fmt.Errorf("failed to delete service account: %w", err)
	}

	return nil
}

// findWorkloadidentitiesForSecret finds all Workloadidentities that reference a specific secret
func (r *WorkloadidentityReconciler) findWorkloadidentitiesForSecret(ctx context.Context, secret client.Object) []reconcile.Request {
	log := logf.FromContext(ctx)

	typedSecret, ok := secret.(*corev1.Secret)
	if !ok {
		log.Info("Received non-secret object for secret watch, skipping")
		return []reconcile.Request{}
	}

	// List all Workloadidentities
	wiList := &wi.WorkloadidentityList{}
	if err := r.List(ctx, wiList); err != nil {
		log.Error(err, "Failed to list Workloadidentities for secret mapping")
		return []reconcile.Request{}
	}

	secretName := typedSecret.GetName()
	secretNamespace := typedSecret.GetNamespace()
	discoveryEnabled := isDiscoveryEnabled(typedSecret.GetLabels())

	var requests []reconcile.Request
	for _, workloadIdentity := range wiList.Items {
		if !discoveryEnabled && workloadIdentity.Namespace != secretNamespace {
			continue
		}

		// Check if the workloadidentity references this secret
		if workloadIdentity.Spec.Credential.SecretCredential != nil &&
			workloadIdentity.Spec.Credential.SecretCredential.SecretName == secretName {
			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKey{
					Name:      workloadIdentity.Name,
					Namespace: workloadIdentity.Namespace,
				},
			})
			continue
		}

		if secretReferencedInPermissions(secretName, workloadIdentity.Spec.Permissions) {
			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKey{
					Name:      workloadIdentity.Name,
					Namespace: workloadIdentity.Namespace,
				},
			})
			continue
		}
	}

	return requests
}

func (r *WorkloadidentityReconciler) findWorkloadidentitiesForConfigMap(ctx context.Context, configMap client.Object) []reconcile.Request {
	log := logf.FromContext(ctx)

	typedConfigMap, ok := configMap.(*corev1.ConfigMap)
	if !ok {
		log.Info("Received non-configmap object for configmap watch, skipping")
		return []reconcile.Request{}
	}

	wiList := &wi.WorkloadidentityList{}
	if err := r.List(ctx, wiList); err != nil {
		log.Error(err, "Failed to list Workloadidentities for configmap mapping")
		return []reconcile.Request{}
	}

	configMapName := typedConfigMap.GetName()
	configMapNamespace := typedConfigMap.GetNamespace()
	discoveryEnabled := isDiscoveryEnabled(typedConfigMap.GetLabels())

	var requests []reconcile.Request
	for _, workloadIdentity := range wiList.Items {
		if !discoveryEnabled && workloadIdentity.Namespace != configMapNamespace {
			continue
		}

		if configMapReferencedInPermissions(configMapName, workloadIdentity.Spec.Permissions) {
			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKey{
					Name:      workloadIdentity.Name,
					Namespace: workloadIdentity.Namespace,
				},
			})
		}
	}

	return requests
}

func secretReferencedInPermissions(secretName string, permissions []wi.WorkloadIdentityPermission) bool {
	if secretName == "" {
		return false
	}

	for _, permission := range permissions {
		if permission.TemplateDataSources == nil {
			continue
		}
		for _, secretRef := range permission.TemplateDataSources.Secrets {
			if secretRef.Name == secretName {
				return true
			}
		}
	}

	return false
}

func configMapReferencedInPermissions(configMapName string, permissions []wi.WorkloadIdentityPermission) bool {
	if configMapName == "" {
		return false
	}

	for _, permission := range permissions {
		if permission.TemplateDataSources == nil {
			continue
		}
		for _, configMapRef := range permission.TemplateDataSources.ConfigMaps {
			if configMapRef.Name == configMapName {
				return true
			}
		}
	}

	return false
}

func isDiscoveryEnabled(labels map[string]string) bool {
	if len(labels) == 0 {
		return false
	}

	value, ok := labels[workloadIdentityDiscoveryLabelKey]
	if !ok {
		return false
	}

	switch strings.ToLower(value) {
	case "true", "1", "yes", "enabled":
		return true
	default:
		return false
	}
}

// hasWorkloadIdentityLabels checks if a service account has the workload identity owner labels
func hasWorkloadIdentityLabels(sa *corev1.ServiceAccount) bool {
	if sa.Labels == nil {
		return false
	}
	ownerName, hasOwnerName := sa.Labels[workloadIdentityOwnerNameLabelKey]
	ownerNamespace, hasOwnerNamespace := sa.Labels[workloadIdentityOwnerNamespaceLabelKey]
	return hasOwnerName && hasOwnerNamespace && ownerName != "" && ownerNamespace != ""
}

// findWorkloadidentitiesForServiceAccount finds all Workloadidentities that reference a specific service account
// It checks for:
// 1. ServiceAccount used for credential (in same namespace as Workloadidentity)
// 2. ServiceAccount created by the controller (in target namespace with owner labels)
func (r *WorkloadidentityReconciler) findWorkloadidentitiesForServiceAccount(ctx context.Context, serviceAccount client.Object) []reconcile.Request {
	log := logf.FromContext(ctx)

	// List all Workloadidentities
	wiList := &wi.WorkloadidentityList{}
	if err := r.List(ctx, wiList); err != nil {
		log.Error(err, "Failed to list Workloadidentities for service account mapping")
		return []reconcile.Request{}
	}

	var requests []reconcile.Request
	for _, workloadIdentity := range wiList.Items {
		// Check if the workloadidentity references this service account for credential
		// (ServiceAccount in same namespace as Workloadidentity)
		if workloadIdentity.Spec.Credential.ServiceAccountCredential != nil &&
			workloadIdentity.Spec.Credential.ServiceAccountCredential.ServiceAccountName == serviceAccount.GetName() &&
			workloadIdentity.Namespace == serviceAccount.GetNamespace() {
			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKey{
					Name:      workloadIdentity.Name,
					Namespace: workloadIdentity.Namespace,
				},
			})
			continue
		}

		// Check if this is the ServiceAccount created by the controller
		// (ServiceAccount in target namespace with owner labels matching this WorkloadIdentity)
		sa, ok := serviceAccount.(*corev1.ServiceAccount)
		if ok && hasWorkloadIdentityLabels(sa) {
			ownerName := sa.Labels[workloadIdentityOwnerNameLabelKey]
			ownerNamespace := sa.Labels[workloadIdentityOwnerNamespaceLabelKey]
			if ownerName == workloadIdentity.Name && ownerNamespace == workloadIdentity.Namespace {
				requests = append(requests, reconcile.Request{
					NamespacedName: client.ObjectKey{
						Name:      workloadIdentity.Name,
						Namespace: workloadIdentity.Namespace,
					},
				})
			}
		}
	}

	return requests
}

// findWorkloadidentitiesForIssuer finds all Workloadidentities that reference a specific Issuer
func (r *WorkloadidentityReconciler) findWorkloadidentitiesForIssuer(ctx context.Context, issuer client.Object) []reconcile.Request {
	log := logf.FromContext(ctx)

	// List all Workloadidentities
	wiList := &wi.WorkloadidentityList{}
	if err := r.List(ctx, wiList); err != nil {
		log.Error(err, "Failed to list Workloadidentities for issuer mapping")
		return []reconcile.Request{}
	}

	var requests []reconcile.Request
	issuerNamespace := issuer.GetNamespace()

	for _, workloadIdentity := range wiList.Items {
		// Check if the workloadidentity references this issuer
		// If issuerRef.namespace is empty, it means same namespace as Workloadidentity
		refNamespace := workloadIdentity.Spec.IssuerRef.Namespace
		if refNamespace == "" {
			refNamespace = workloadIdentity.Namespace
		}

		if workloadIdentity.Spec.IssuerRef.Name == issuer.GetName() &&
			refNamespace == issuerNamespace {
			requests = append(requests, reconcile.Request{
				NamespacedName: client.ObjectKey{
					Name:      workloadIdentity.Name,
					Namespace: workloadIdentity.Namespace,
				},
			})
		}
	}

	return requests
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkloadidentityReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&wi.Workloadidentity{}, builder.WithPredicates(predicate.Funcs{
			CreateFunc: func(e event.CreateEvent) bool {
				return true
			},
			UpdateFunc: func(e event.UpdateEvent) bool {
				oldWI, ok := e.ObjectOld.(*wi.Workloadidentity)
				if !ok {
					return false
				}
				newWI, ok := e.ObjectNew.(*wi.Workloadidentity)
				if !ok {
					return false
				}
				// Reconcile if spec changed
				if !equality.Semantic.DeepEqual(oldWI.Spec, newWI.Spec) {
					return true
				}
				// Reconcile if deletion timestamp was added (deletion triggered)
				if oldWI.DeletionTimestamp == nil && newWI.DeletionTimestamp != nil {
					return true
				}
				return false
			},
			DeleteFunc: func(e event.DeleteEvent) bool {
				return true
			},
		})).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.findWorkloadidentitiesForSecret),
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
			&corev1.ConfigMap{},
			handler.EnqueueRequestsFromMapFunc(r.findWorkloadidentitiesForConfigMap),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc: func(e event.CreateEvent) bool {
					return true
				},
				UpdateFunc: func(e event.UpdateEvent) bool {
					oldConfigMap, ok := e.ObjectOld.(*corev1.ConfigMap)
					if !ok {
						return false
					}
					newConfigMap, ok := e.ObjectNew.(*corev1.ConfigMap)
					if !ok {
						return false
					}

					if len(oldConfigMap.Data) != len(newConfigMap.Data) {
						return true
					}
					for k, v := range oldConfigMap.Data {
						if newConfigMap.Data[k] != v {
							return true
						}
					}
					return false
				},
				DeleteFunc: func(e event.DeleteEvent) bool {
					return true
				},
			}),
		).
		Watches(
			&corev1.ServiceAccount{},
			handler.EnqueueRequestsFromMapFunc(r.findWorkloadidentitiesForServiceAccount),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc: func(e event.CreateEvent) bool {
					sa, ok := e.Object.(*corev1.ServiceAccount)
					if !ok {
						return false
					}
					// Only watch service accounts with our labels
					return hasWorkloadIdentityLabels(sa)
				},
				UpdateFunc: func(e event.UpdateEvent) bool {
					oldSA, ok := e.ObjectOld.(*corev1.ServiceAccount)
					if !ok {
						return false
					}
					newSA, ok := e.ObjectNew.(*corev1.ServiceAccount)
					if !ok {
						return false
					}

					// Only watch service accounts with our labels
					if !hasWorkloadIdentityLabels(newSA) {
						return false
					}

					// Reconcile if annotations changed (for workload identity)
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
					sa, ok := e.Object.(*corev1.ServiceAccount)
					if !ok {
						return false
					}
					// Only watch service accounts with our labels
					return hasWorkloadIdentityLabels(sa)
				},
			}),
		).
		Watches(
			&wi.Issuer{},
			handler.EnqueueRequestsFromMapFunc(r.findWorkloadidentitiesForIssuer),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc: func(e event.CreateEvent) bool {
					return true // Watch all issuer creations
				},
				UpdateFunc: func(e event.UpdateEvent) bool {
					// Reconcile if issuer status.issuerURL changed
					oldIssuer, ok := e.ObjectOld.(*wi.Issuer)
					if !ok {
						return false
					}
					newIssuer, ok := e.ObjectNew.(*wi.Issuer)
					if !ok {
						return false
					}

					// Check if issuerURL changed
					if oldIssuer.Status.IssuerURL != newIssuer.Status.IssuerURL {
						return true
					}
					// Also reconcile if spec changed (might affect issuerURL generation)
					if !equality.Semantic.DeepEqual(oldIssuer.Spec, newIssuer.Spec) {
						return true
					}
					return false
				},
				DeleteFunc: func(e event.DeleteEvent) bool {
					return true // Watch all issuer deletions
				},
			}),
		).
		Named("workloadidentity").
		Complete(r)
}
