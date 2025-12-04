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

	workloadidentityv1alpha1 "github.com/stakater/workload-identity-operator/api/v1alpha1"
)

// WorkloadIdentityOutputReconciler reconciles a WorkloadIdentityOutput object
type WorkloadIdentityOutputReconciler struct {
	client.Client
	Scheme *runtime.Scheme

	ctx    context.Context
	log    logr.Logger
	output *workloadidentityv1alpha1.WorkloadIdentityOutput
	// original holds a deep copy used for status patching
	original *workloadidentityv1alpha1.WorkloadIdentityOutput
}

const (
	workloadIdentityOutputFinalizer              = "workloadidentity.stakater.com/workloadidentityoutput-finalizer"
	workloadIdentityOutputOwnerNameLabelKey      = "workloadidentityoutput.stakater.com/owner-name"
	workloadIdentityOutputOwnerNamespaceLabelKey = "workloadidentityoutput.stakater.com/owner-namespace"

	// ASO standard format keys
	asoClientIDKey = "AZURE_CLIENT_ID"
	asoTenantIDKey = "AZURE_TENANT_ID"
	// camelCase format keys
	camelCaseClientIDKey = "clientId"
	camelCaseTenantIDKey = "tenantId"
)

// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=workloadidentityoutputs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=workloadidentityoutputs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workloadidentity.stakater.com,resources=workloadidentityoutputs/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets;configmaps,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=serviceaccounts,verbs=get;list;watch;create;update;patch;delete

func (r *WorkloadIdentityOutputReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	r.ctx = ctx
	r.log = logf.FromContext(ctx)
	r.log.Info("Reconciling WorkloadIdentityOutput", "namespace", req.Namespace, "name", req.Name)

	r.output = &workloadidentityv1alpha1.WorkloadIdentityOutput{}
	if err := r.Get(ctx, req.NamespacedName, r.output); err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	r.original = r.output.DeepCopy()

	// Handle deletion
	if r.output.DeletionTimestamp != nil {
		return r.handleDeletion()
	}

	// Ensure finalizer
	if !controllerutil.ContainsFinalizer(r.output, workloadIdentityOutputFinalizer) {
		controllerutil.AddFinalizer(r.output, workloadIdentityOutputFinalizer)
		if err := r.Update(r.ctx, r.output); err != nil {
			return r.handleError(err, "FinalizerAddFailed", "Failed to add finalizer")
		}
	}

	// Resolve and load source object
	sourceObj, err := r.getSourceObject()
	if err != nil {
		return r.handleError(err, "SourceNotAvailable", "Failed to get source Secret/ConfigMap")
	}

	clientID, tenantID, err := r.extractIdentityData(sourceObj)
	if err != nil {
		return r.handleError(err, "SourceDataInvalid", "Failed to extract identity data from source")
	}

	// Clean up old ServiceAccounts if the name changed
	if err := r.cleanupOldServiceAccounts(); err != nil {
		r.log.Error(err, "Failed to cleanup old ServiceAccounts, continuing with reconciliation")
	}

	// Ensure ServiceAccount in target namespace
	if err := r.ensureServiceAccount(clientID, tenantID); err != nil {
		return r.handleError(err, "ServiceAccountReconcileFailed", "Failed to ensure ServiceAccount")
	}

	r.output.Status.ServiceAccountCreated = true
	r.output.Status.ObservedGeneration = r.output.Generation
	r.output.Status.LastSourceResourceVersion = sourceObj.GetResourceVersion()

	return r.handleSuccess()
}

func (r *WorkloadIdentityOutputReconciler) handleSuccess() (ctrl.Result, error) {
	r.updateCondition(workloadidentityv1alpha1.WorkloadIdentityOutputConditionSourceAvailable, "True", "SourceAvailable", "Source Secret/ConfigMap is available")
	r.updateCondition(workloadidentityv1alpha1.WorkloadIdentityOutputConditionServiceAccountSynced, "True", "ServiceAccountSynced", "ServiceAccount is in sync with source")
	r.updateCondition(workloadidentityv1alpha1.WorkloadIdentityOutputConditionReady, "True", "Ready", "WorkloadIdentityOutput is ready")

	return ctrl.Result{}, r.Status().Patch(r.ctx, r.output, client.MergeFrom(r.original))
}

func (r *WorkloadIdentityOutputReconciler) handleError(err error, reason string, message string) (ctrl.Result, error) {
	detailedMessage := message
	if err != nil {
		detailedMessage = detailedMessage + ": " + err.Error()
	}

	r.log.Info("Handling WorkloadIdentityOutput error", "reason", reason, "message", detailedMessage)

	// Always set Ready condition to False on error
	r.updateCondition(workloadidentityv1alpha1.WorkloadIdentityOutputConditionReady, "False", reason, detailedMessage)

	// Make sure SourceAvailable and ServiceAccountSynced are marked False when we fail
	if reason == "SourceNotAvailable" || reason == "SourceDataInvalid" {
		r.updateCondition(workloadidentityv1alpha1.WorkloadIdentityOutputConditionSourceAvailable, "False", reason, detailedMessage)
	}

	if reason == "ServiceAccountReconcileFailed" {
		r.updateCondition(workloadidentityv1alpha1.WorkloadIdentityOutputConditionServiceAccountSynced, "False", reason, detailedMessage)
	}

	return ctrl.Result{}, r.Status().Patch(r.ctx, r.output, client.MergeFrom(r.original))
}

func (r *WorkloadIdentityOutputReconciler) updateCondition(conditionType workloadidentityv1alpha1.WorkloadIdentityOutputConditionType, status, reason, message string) {
	apimeta.SetStatusCondition(&r.output.Status.Conditions, metav1.Condition{
		Type:    string(conditionType),
		Status:  metav1.ConditionStatus(status),
		Reason:  reason,
		Message: message,
	})
}

func (r *WorkloadIdentityOutputReconciler) handleDeletion() (ctrl.Result, error) {
	r.log.Info("Handling WorkloadIdentityOutput deletion", "name", r.output.Name)

	if !controllerutil.ContainsFinalizer(r.output, workloadIdentityOutputFinalizer) {
		return ctrl.Result{}, nil
	}

	if err := r.deleteServiceAccount(); err != nil {
		r.log.Error(err, "Failed to delete ServiceAccount during deletion, continuing with finalizer removal")
	}

	controllerutil.RemoveFinalizer(r.output, workloadIdentityOutputFinalizer)
	if err := r.Update(r.ctx, r.output); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

func (r *WorkloadIdentityOutputReconciler) getSourceObject() (client.Object, error) {
	ns := r.output.Namespace
	name := r.output.Spec.Source.Name

	switch r.output.Spec.Source.Kind {
	case workloadidentityv1alpha1.WorkloadIdentityOutputSourceKindSecret:
		secret := &corev1.Secret{}
		if err := r.Get(r.ctx, types.NamespacedName{Namespace: ns, Name: name}, secret); err != nil {
			return nil, err
		}
		return secret, nil
	case workloadidentityv1alpha1.WorkloadIdentityOutputSourceKindConfigMap:
		cm := &corev1.ConfigMap{}
		if err := r.Get(r.ctx, types.NamespacedName{Namespace: ns, Name: name}, cm); err != nil {
			return nil, err
		}
		return cm, nil
	default:
		return nil, fmt.Errorf("unsupported source kind %q", r.output.Spec.Source.Kind)
	}
}

// getIdentityData extracts clientId and tenantId from Secret or ConfigMap.
// Supports both ASO standard format (AZURE_CLIENT_ID, AZURE_TENANT_ID) and camelCase format (clientId, tenantId).
// Tries ASO format first, then falls back to camelCase.
func getIdentityData(obj client.Object) (clientID, tenantID string, err error) {
	var data map[string]string
	var objName, objType string

	switch typed := obj.(type) {
	case *corev1.Secret:
		objType = "Secret"
		objName = fmt.Sprintf("%s/%s", typed.Namespace, typed.Name)
		data = convertSecretData(typed.Data)
	case *corev1.ConfigMap:
		objType = "ConfigMap"
		objName = fmt.Sprintf("%s/%s", typed.Namespace, typed.Name)
		data = typed.Data
	default:
		return "", "", fmt.Errorf("unsupported source object type %T", obj)
	}

	getValue := func(keys []string) (string, bool) {
		for _, key := range keys {
			if val, ok := data[key]; ok && val != "" {
				return val, true
			}
		}
		return "", false
	}

	clientIDKeys := []string{asoClientIDKey, camelCaseClientIDKey}
	tenantIDKeys := []string{asoTenantIDKey, camelCaseTenantIDKey}

	clientID, ok := getValue(clientIDKeys)
	if !ok {
		return "", "", fmt.Errorf("neither %s nor %s key found or empty in %s %s", asoClientIDKey, camelCaseClientIDKey, objType, objName)
	}

	tenantID, ok = getValue(tenantIDKeys)
	if !ok {
		return "", "", fmt.Errorf("neither %s nor %s key found or empty in %s %s", asoTenantIDKey, camelCaseTenantIDKey, objType, objName)
	}

	return clientID, tenantID, nil
}

// convertSecretData converts Secret data from map[string][]byte to map[string]string.
func convertSecretData(secretData map[string][]byte) map[string]string {
	data := make(map[string]string, len(secretData))
	for k, v := range secretData {
		data[k] = string(v)
	}
	return data
}

// extractIdentityData extracts clientId and tenantId from Secret or ConfigMap using the getter method.
func (r *WorkloadIdentityOutputReconciler) extractIdentityData(obj client.Object) (string, string, error) {
	return getIdentityData(obj)
}

// findWorkloadIdentityOutputsForServiceAccount enqueues WorkloadIdentityOutput resources
// whose target ServiceAccount matches the given ServiceAccount.
func (r *WorkloadIdentityOutputReconciler) findWorkloadIdentityOutputsForServiceAccount(ctx context.Context, obj client.Object) []reconcile.Request {
	sa, ok := obj.(*corev1.ServiceAccount)
	if !ok {
		return nil
	}

	list := &workloadidentityv1alpha1.WorkloadIdentityOutputList{}
	// We need to consider WorkloadIdentityOutputs in all namespaces,
	// since target namespace can differ from the CR namespace.
	if err := r.List(ctx, list); err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list WorkloadIdentityOutputs for ServiceAccount", "namespace", sa.Namespace, "name", sa.Name)
		return nil
	}

	var requests []reconcile.Request
	for _, wiout := range list.Items {
		if wiout.Spec.Target.Namespace == sa.Namespace &&
			wiout.Spec.Target.ServiceAccountName == sa.Name {
			requests = append(requests, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: wiout.Namespace,
					Name:      wiout.Name,
				},
			})
		}
	}

	return requests
}

// cleanupOldServiceAccounts deletes ServiceAccounts in the target namespace that are owned by this
// WorkloadIdentityOutput but have a different name than the current spec.
func (r *WorkloadIdentityOutputReconciler) cleanupOldServiceAccounts() error {
	saList := &corev1.ServiceAccountList{}
	if err := r.List(r.ctx, saList, &client.ListOptions{Namespace: r.output.Spec.Target.Namespace}); err != nil {
		return fmt.Errorf("failed to list ServiceAccounts in namespace %s: %w", r.output.Spec.Target.Namespace, err)
	}

	currentSAName := r.output.Spec.Target.ServiceAccountName
	for i := range saList.Items {
		sa := &saList.Items[i]
		// Skip the current ServiceAccount
		if sa.Name == currentSAName {
			continue
		}

		// Check if this SA is owned by this WorkloadIdentityOutput
		if sa.Labels == nil {
			continue
		}

		ownerName := sa.Labels[workloadIdentityOutputOwnerNameLabelKey]
		ownerNamespace := sa.Labels[workloadIdentityOutputOwnerNamespaceLabelKey]
		if ownerName == r.output.Name && ownerNamespace == r.output.Namespace {
			// This is an old SA owned by us, delete it
			r.log.Info("Deleting old ServiceAccount due to name change", "namespace", sa.Namespace, "name", sa.Name, "newName", currentSAName)
			if err := r.Delete(r.ctx, sa); err != nil {
				if !errors.IsNotFound(err) {
					return fmt.Errorf("failed to delete old ServiceAccount %s/%s: %w", sa.Namespace, sa.Name, err)
				}
			}
		}
	}

	return nil
}

func (r *WorkloadIdentityOutputReconciler) ensureServiceAccount(clientID, tenantID string) error {
	key := types.NamespacedName{
		Name:      r.output.Spec.Target.ServiceAccountName,
		Namespace: r.output.Spec.Target.Namespace,
	}

	// Check for existing ServiceAccount and ownership conflicts
	sa := &corev1.ServiceAccount{}
	err := r.Get(r.ctx, key, sa)
	if err != nil && !errors.IsNotFound(err) {
		return err
	}

	if err == nil {
		// ServiceAccount already exists. If it has ownership labels pointing to another
		// WorkloadIdentityOutput, we should not take it over.
		if sa.Labels != nil {
			ownerName := sa.Labels[workloadIdentityOutputOwnerNameLabelKey]
			ownerNamespace := sa.Labels[workloadIdentityOutputOwnerNamespaceLabelKey]
			if ownerName != "" && ownerNamespace != "" {
				if ownerName != r.output.Name || ownerNamespace != r.output.Namespace {
					return fmt.Errorf("serviceaccount %s/%s is already owned by %s/%s",
						sa.Namespace, sa.Name, ownerNamespace, ownerName)
				}
			}
		}
	} else {
		// Not found, create a new ServiceAccount object
		sa = &corev1.ServiceAccount{
			ObjectMeta: metav1.ObjectMeta{
				Name:      key.Name,
				Namespace: key.Namespace,
			},
		}
	}

	_, err = controllerutil.CreateOrUpdate(r.ctx, r.Client, sa, func() error {
		// Set owner labels for tracking (works for both same and cross-namespace)
		if sa.Labels == nil {
			sa.Labels = make(map[string]string)
		}
		sa.Labels[workloadIdentityOutputOwnerNameLabelKey] = r.output.Name
		sa.Labels[workloadIdentityOutputOwnerNamespaceLabelKey] = r.output.Namespace

		if sa.Annotations == nil {
			sa.Annotations = make(map[string]string)
		}
		sa.Annotations["azure.workload.identity/client-id"] = clientID
		sa.Annotations["azure.workload.identity/tenant-id"] = tenantID

		return nil
	})

	return err
}

func (r *WorkloadIdentityOutputReconciler) deleteServiceAccount() error {
	sa := &corev1.ServiceAccount{}
	key := types.NamespacedName{
		Name:      r.output.Spec.Target.ServiceAccountName,
		Namespace: r.output.Spec.Target.Namespace,
	}

	if err := r.Get(r.ctx, key, sa); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}
		return err
	}

	// Verify ownership via labels (works for both same and cross-namespace)
	if sa.Labels == nil {
		r.log.Info("ServiceAccount has no ownership labels, skipping deletion", "namespace", sa.Namespace, "name", sa.Name)
		return nil
	}

	ownerName := sa.Labels[workloadIdentityOutputOwnerNameLabelKey]
	ownerNamespace := sa.Labels[workloadIdentityOutputOwnerNamespaceLabelKey]
	if ownerName != r.output.Name || ownerNamespace != r.output.Namespace {
		r.log.Info("ServiceAccount is not owned by this WorkloadIdentityOutput, skipping deletion",
			"namespace", sa.Namespace,
			"name", sa.Name,
			"expectedOwner", r.output.Namespace+"/"+r.output.Name,
			"actualOwner", ownerNamespace+"/"+ownerName)
		return nil
	}

	if err := r.Delete(r.ctx, sa); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}
		return err
	}

	return nil
}

// findWorkloadIdentityOutputsForSource enqueues WorkloadIdentityOutput resources
// that reference the given Secret or ConfigMap as their source.
func (r *WorkloadIdentityOutputReconciler) findWorkloadIdentityOutputsForSource(ctx context.Context, obj client.Object) []reconcile.Request {
	var name, namespace string
	var expectedKind workloadidentityv1alpha1.WorkloadIdentityOutputSourceKind

	switch typed := obj.(type) {
	case *corev1.Secret:
		name = typed.Name
		namespace = typed.Namespace
		expectedKind = workloadidentityv1alpha1.WorkloadIdentityOutputSourceKindSecret
	case *corev1.ConfigMap:
		name = typed.Name
		namespace = typed.Namespace
		expectedKind = workloadidentityv1alpha1.WorkloadIdentityOutputSourceKindConfigMap
	default:
		return nil
	}

	list := &workloadidentityv1alpha1.WorkloadIdentityOutputList{}
	if err := r.List(ctx, list, &client.ListOptions{Namespace: namespace}); err != nil {
		logf.FromContext(ctx).Error(err, "Failed to list WorkloadIdentityOutputs", "namespace", namespace, "name", name)
		return nil
	}

	var requests []reconcile.Request
	for _, wiout := range list.Items {
		if wiout.Spec.Source.Kind == expectedKind && wiout.Spec.Source.Name == name {
			requests = append(requests, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: wiout.Namespace,
					Name:      wiout.Name,
				},
			})
		}
	}

	return requests
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkloadIdentityOutputReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workloadidentityv1alpha1.WorkloadIdentityOutput{}, builder.WithPredicates(predicate.Funcs{
			CreateFunc: func(e event.CreateEvent) bool {
				return true
			},
			UpdateFunc: func(e event.UpdateEvent) bool {
				oldWI, ok := e.ObjectOld.(*workloadidentityv1alpha1.WorkloadIdentityOutput)
				if !ok {
					return false
				}
				newWI, ok := e.ObjectNew.(*workloadidentityv1alpha1.WorkloadIdentityOutput)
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
			&corev1.ServiceAccount{},
			handler.EnqueueRequestsFromMapFunc(r.findWorkloadIdentityOutputsForServiceAccount),
			builder.WithPredicates(
				predicate.AnnotationChangedPredicate{},
			),
		).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.findWorkloadIdentityOutputsForSource),
			builder.WithPredicates(predicate.Funcs{
				CreateFunc: func(e event.CreateEvent) bool {
					return true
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
					return true
				},
			}),
		).
		Watches(
			&corev1.ConfigMap{},
			handler.EnqueueRequestsFromMapFunc(r.findWorkloadIdentityOutputsForSource),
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

					// Check if data changed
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
		Named("workloadidentityoutput").
		Complete(r)
}
