/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

// Package endpointsliceexport features the EndpointSliceExport controller running on the hub cluster, which
// is responsible for distributing EndpointSlices exported from member clusters.
package endpointsliceexport

import (
	"context"
	"encoding/json"
	goerrors "errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	fleetnetv1beta1 "go.goms.io/fleet-networking/api/v1beta1"
	"go.goms.io/fleet-networking/pkg/common/apiretry"
	"go.goms.io/fleet-networking/pkg/common/hubconfig"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
)

const (
	endpointSliceExportCleanupFinalizer = "networking.fleet.azure.com/endpointsliceexport-cleanup"

	endpointSliceImportNameFieldKey                   = ".metadata.name"
	endpointSliceExportOwnerSvcNamespacedNameFieldKey = ".spec.ownerServiceReference.namespacedName"
	// internalServiceExportServiceFieldKey is the InternalServiceExport index registered by the hub ServiceImport controller.
	internalServiceExportServiceFieldKey = ".spec.serviceReference.namespacedName"

	endpointSliceExportRetryInterval = time.Second * 5
	// endpointSliceImportConflictRetryInterval is the interval at which an EndpointSliceExport is requeued when
	// an EndpointSliceImport with the same name is owned by another source (or has no recorded source).
	endpointSliceImportConflictRetryInterval = time.Minute

	// The annotations below are set by the hub controller on each EndpointSliceImport it creates to record the
	// EndpointSliceExport the import is distributed from. They are taken from the EndpointSliceExport object
	// metadata (never from its spec, which is member-controlled) and are used to verify ownership before an
	// EndpointSliceImport is updated or withdrawn.
	endpointSliceImportSourceNamespaceAnnotation = "networking.fleet.azure.com/source-endpointsliceexport-namespace"
	endpointSliceImportSourceNameAnnotation      = "networking.fleet.azure.com/source-endpointsliceexport-name"
	endpointSliceImportSourceUIDAnnotation       = "networking.fleet.azure.com/source-endpointsliceexport-uid"
)

// endpointSliceImportSourceMatch describes how an EndpointSliceImport relates to an EndpointSliceExport.
type endpointSliceImportSourceMatch int

const (
	// sourceMismatch means that the EndpointSliceImport was created from a different EndpointSliceExport, or
	// that it has no complete source record.
	sourceMismatch endpointSliceImportSourceMatch = iota
	// sourceStale means that the EndpointSliceImport was created from an earlier incarnation of the
	// EndpointSliceExport, i.e., one with the same hub namespace and name (and thus the same member cluster)
	// but a different UID. The current incarnation takes it over.
	sourceStale
	// sourceExact means that the EndpointSliceImport was created from the EndpointSliceExport.
	sourceExact
)

// matchEndpointSliceImportSource checks whether an EndpointSliceImport was distributed from an EndpointSliceExport.
func matchEndpointSliceImportSource(
	endpointSliceImport *fleetnetv1alpha1.EndpointSliceImport,
	endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport,
) endpointSliceImportSourceMatch {
	annotations := endpointSliceImport.GetAnnotations()
	srcNS, hasNS := annotations[endpointSliceImportSourceNamespaceAnnotation]
	srcName, hasName := annotations[endpointSliceImportSourceNameAnnotation]
	srcUID, hasUID := annotations[endpointSliceImportSourceUIDAnnotation]
	switch {
	case !hasNS || !hasName || !hasUID || srcUID == "":
		return sourceMismatch
	case srcNS != endpointSliceExport.Namespace || srcName != endpointSliceExport.Name:
		return sourceMismatch
	case endpointSliceExport.UID == "" || srcUID != string(endpointSliceExport.UID):
		return sourceStale
	default:
		return sourceExact
	}
}

// setEndpointSliceImportSource records an EndpointSliceExport as the source of an EndpointSliceImport.
func setEndpointSliceImportSource(
	endpointSliceImport *fleetnetv1alpha1.EndpointSliceImport,
	endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport,
) {
	if endpointSliceImport.Annotations == nil {
		endpointSliceImport.Annotations = map[string]string{}
	}
	endpointSliceImport.Annotations[endpointSliceImportSourceNamespaceAnnotation] = endpointSliceExport.Namespace
	endpointSliceImport.Annotations[endpointSliceImportSourceNameAnnotation] = endpointSliceExport.Name
	endpointSliceImport.Annotations[endpointSliceImportSourceUIDAnnotation] = string(endpointSliceExport.UID)
}

func isLegacyEndpointSliceImport(endpointSliceImport *fleetnetv1alpha1.EndpointSliceImport) bool {
	_, hasNamespace := endpointSliceImport.Annotations[endpointSliceImportSourceNamespaceAnnotation]
	_, hasName := endpointSliceImport.Annotations[endpointSliceImportSourceNameAnnotation]
	_, hasUID := endpointSliceImport.Annotations[endpointSliceImportSourceUIDAnnotation]
	return !hasNamespace && !hasName && !hasUID
}

var (
	errEndpointSliceImportConflict = goerrors.New("endpointSliceImport is not distributed from this endpointSliceExport")

	endpointSliceImportIndexerFunc = func(o client.Object) []string {
		endpointSliceImport, ok := o.(*fleetnetv1alpha1.EndpointSliceImport)
		if !ok {
			return []string{}
		}
		return []string{endpointSliceImport.ObjectMeta.Name}
	}

	endpointSliceExportIndexerFunc = func(o client.Object) []string {
		endpointSliceExport, ok := o.(*fleetnetv1alpha1.EndpointSliceExport)
		if !ok {
			return []string{}
		}
		return []string{endpointSliceExport.Spec.OwnerServiceReference.NamespacedName}
	}
)

// Reconciler reconciles the distribution of EndpointSlices across the fleet.
type Reconciler struct {
	HubClient    client.Client
	hubAPIReader client.Reader
}

//+kubebuilder:rbac:groups=networking.fleet.azure.com,resources=endpointsliceexports,verbs=get;list;watch;create;update;patch
//+kubebuilder:rbac:groups=networking.fleet.azure.com,resources=endpointsliceimports,verbs=get;list;watch;create;update;patch;delete
//+kubebuilder:rbac:groups=networking.fleet.azure.com,resources=serviceimports,verbs=get;list;watch
//+kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;create;update;patch;delete;list;watch

// Reconcile distributes an exported EndpointSlice (in the form of EndpointSliceExports) to whichever member
// cluster that has imported the EndpointSlice's owner Service.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	endpointSliceExportRef := klog.KRef(req.Namespace, req.Name)
	startTime := time.Now()
	klog.V(2).InfoS("Reconciliation starts", "endpointSliceExport", endpointSliceExportRef)
	defer func() {
		latency := time.Since(startTime).Milliseconds()
		klog.V(2).InfoS("Reconciliation ends", "endpointSliceExport", endpointSliceExportRef, "latency", latency)
	}()

	// Retrieve the EndpointSliceExport object.
	endpointSliceExport := &fleetnetv1alpha1.EndpointSliceExport{}
	if err := r.HubClient.Get(ctx, req.NamespacedName, endpointSliceExport); err != nil {
		// Skip the reconciliation if the EndpointSliceExport does not exist; this should only happen when the
		// EndpointSliceExport does not have a finalizer set and is deleted right before the controller gets a
		// chance to reconcile it. The absence of the finalizer guarantees that the EndpointSlice has never been
		// distributed across the fleet, thus no action is needed on this controller's side.
		if errors.IsNotFound(err) {
			klog.V(4).InfoS("Ignoring NotFound endpointSliceExport", "endpointSliceExport", endpointSliceExportRef)
			return ctrl.Result{}, nil
		}
		klog.ErrorS(err, "Failed to get endpointSliceExport", "endpointSliceExport", endpointSliceExportRef)
		return ctrl.Result{}, err
	}

	// Check if the EndpointSliceExport has been marked for deletion; withdraw EndpointSliceImports across
	// the fleet if the EndpointSlice has been distributed.
	if endpointSliceExport.DeletionTimestamp != nil {
		if controllerutil.ContainsFinalizer(endpointSliceExport, endpointSliceExportCleanupFinalizer) {
			// The presence of the EndpointSliceExport cleanup finalizer guarantees that an attempt has been made
			// to distribute the EndpointSlice.
			klog.V(2).InfoS("EndpointSliceExport deleted; withdraw distributed EndpointSlices", "endpointSliceExport", endpointSliceExportRef)
			if err := r.withdrawAllEndpointSliceImports(ctx, endpointSliceExport); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, nil
	}

	// Inquire the corresponding ServiceImport to find out which member clusters the EndpointSlice should be
	// distributed to.
	ownerSvcNS := endpointSliceExport.Spec.OwnerServiceReference.Namespace
	ownerSvc := endpointSliceExport.Spec.OwnerServiceReference.Name
	svcImportKey := types.NamespacedName{Namespace: ownerSvcNS, Name: ownerSvc}
	svcImport := &fleetnetv1alpha1.ServiceImport{}
	svcImportRef := klog.KRef(ownerSvcNS, ownerSvc)
	klog.V(2).InfoS("Inquire ServceImport to find out which member clusters have requested the EndpointSlice",
		"serviceImport", svcImportRef,
		"endpointSliceExport", endpointSliceExportRef)
	err := r.HubClient.Get(ctx, svcImportKey, svcImport)
	switch {
	case err != nil && errors.IsNotFound(err):
		// The corresponding ServiceImport does not exist; normally this will never happen as an EndpointSlice can
		// only be exported after its owner Service has been successfully exported. It could be that the controller
		// observes some in-between state, such as a Service is deleted right after being exported successfully,
		// and the system does not get to withdraw exported EndpointSlices from the Service yet. The controller
		// will requeue the EndpointSliceExport and wait until the state stablizes.
		klog.V(2).InfoS("ServiceImport does not exist", "serviceImport", svcImportRef, "endpointSliceExport", endpointSliceExportRef)
		if err := r.withdrawImportsIfServiceUnexported(ctx, endpointSliceExport); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: endpointSliceExportRetryInterval}, nil
	case err != nil:
		// An unexpected error occurs.
		klog.ErrorS(err, "Failed to get ServiceImport", "serviceImport", svcImportRef, "endpointSliceExport", endpointSliceExportRef)
		return ctrl.Result{}, err
	case len(svcImport.Status.Clusters) == 0:
		// The corresponding ServiceImport exists but it is still being processed. This is also a case that
		// should not happen in normal situations. The controller could be, once again, observing some in-between
		// state. The EndpointSliceExport will be requeued and re-processed when the state stablizes.
		klog.V(2).InfoS("ServiceImport is being processed (no accepted exports yet)",
			"serviceImport", svcImportRef,
			"endpointSliceExport", endpointSliceExportRef)
		if err := r.withdrawImportsIfServiceUnexported(ctx, endpointSliceExport); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: endpointSliceExportRetryInterval}, nil
	}

	data, ok := svcImport.ObjectMeta.Annotations[objectmeta.ServiceImportAnnotationServiceInUseBy]
	if !ok {
		// No cluster has requested to import the EndpointSlice's owner service.
		// If the exported EndpointSlice has been distributed across the fleet before; withdraw the
		// EndpointSliceImports.
		klog.V(2).InfoS("No cluster has requested to import the Service; withdraw distributed EndpointSlices",
			"serviceImport", svcImportRef,
			"endpointSliceExport", endpointSliceExportRef)
		if err := r.withdrawAllEndpointSliceImports(ctx, endpointSliceExport); err != nil {
			return ctrl.Result{}, err
		}
		// There is no need to remove the local EndpointSlice copy in this situation (the copy might be in
		// use by load balancing solutions on the hub cluster).
		return ctrl.Result{}, nil
	}

	svcInUseBy := &fleetnetv1alpha1.ServiceInUseBy{}
	if err := json.Unmarshal([]byte(data), svcInUseBy); err != nil {
		klog.ErrorS(err, "Failed to unmarshal data for in-use Services from ServiceImport annotations",
			"serviceImport", svcImportRef,
			"endpointSliceExport", endpointSliceExportRef,
			"data", data)
		// This error cannot be recovered by retrying; a reconciliation will be triggered when the ServiceInUseBy
		// data is overwritten.
		return ctrl.Result{}, nil
	}

	// Distribute the EndpointSlices.

	// Add cleanup finalizer to the EndpointSliceExport; this must happen before EndpointSlice is distributed.
	if !controllerutil.ContainsFinalizer(endpointSliceExport, endpointSliceExportCleanupFinalizer) {
		if err := r.addEndpointSliceExportCleanupFinalizer(ctx, endpointSliceExport); err != nil {
			klog.ErrorS(err, "Failed to add cleanup finalizer to EndpointSliceExport", "endpointSliceExport", endpointSliceExportRef)
			return ctrl.Result{}, err
		}
	}

	// Scan for EndpointSlices to withdraw and EndpointSlices to create or update.
	klog.V(2).InfoS("Scan for EndpointSliceImports to withdraw and to create/update",
		"serviceInUseBy", svcInUseBy,
		"endpointSliceExport", endpointSliceExport)
	endpointSliceImportsToWithdraw, endpointSlicesImportsToCreateOrUpdate, conflictedEndpointSliceImports, err := r.scanForEndpointSliceImports(ctx, endpointSliceExport, svcInUseBy)
	if err != nil {
		return ctrl.Result{}, err
	}
	klog.V(4).InfoS("EndpointSliceImports to withdraw", "count", len(endpointSliceImportsToWithdraw))
	klog.V(4).InfoS("EndpointSliceImports to create or update", "count", len(endpointSlicesImportsToCreateOrUpdate))
	hasConflict := logConflictedEndpointSliceImports(conflictedEndpointSliceImports, svcInUseBy, endpointSliceExport)

	// Delete distributed EndpointSlices that are no longer needed.
	//
	// Note: At this moment, it is guaranteed that any Service can only be imported once across the fleet, consequently
	// len(endpointSliceImportsToDelete) is at most 1. However, this behavior is subject to change as fleet
	// networking evolves, and for future compatibility reasons, the function assumes that a Service might have been
	// imported to multiple clusters.
	for idx := range endpointSliceImportsToWithdraw {
		endpointSliceImport := endpointSliceImportsToWithdraw[idx]
		// Skip if the EndpointSliceImport has been marked for deletion.
		if endpointSliceImport.DeletionTimestamp != nil {
			continue
		}
		klog.V(4).InfoS("Withdraw endpointSlice",
			"endpointSliceImport", klog.KObj(endpointSliceImport),
			"endpointSliceExport", endpointSliceExportRef)
		if err := r.deleteEndpointSliceImport(ctx, endpointSliceImport); err != nil {
			klog.ErrorS(err, "Failed to withdraw EndpointSlice",
				"endpointSliceImport", klog.KObj(endpointSliceImport),
				"endpointSliceExport", endpointSliceExportRef)
			return ctrl.Result{}, err
		}
	}

	// Create or update distributed EndpointSlices.
	//
	// Note: At this moment, it is guaranteed that any Service can only be imported once across the fleet, consequently
	// len(endpointSliceImportsToCreateOrUpdate) is at most 1. However, this behavior is subject to change as fleet
	// networking evolves, and for future compatibility reasons, the function assumes that a Service might have been
	// imported to multiple clusters.
	if len(endpointSlicesImportsToCreateOrUpdate) > 0 {
		if result, err := r.waitForEligibleSource(ctx, svcImport, endpointSliceExport, endpointSlicesImportsToCreateOrUpdate, hasConflict); result != nil || err != nil {
			return *result, err
		}
	}
	for idx := range endpointSlicesImportsToCreateOrUpdate {
		key := client.ObjectKeyFromObject(endpointSlicesImportsToCreateOrUpdate[idx])
		klog.V(4).InfoS("Create/update endpointSliceImport",
			"endpointSliceImport", key,
			"endpointSliceExport", endpointSliceExportRef)

		var op controllerutil.OperationResult
		if err := apiretry.Do(func() error {
			endpointSliceImport := &fleetnetv1alpha1.EndpointSliceImport{
				ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name},
			}
			var createOrUpdateErr error
			op, createOrUpdateErr = controllerutil.CreateOrUpdate(ctx, r.HubClient, endpointSliceImport, func() error {
				if endpointSliceImport.DeletionTimestamp != nil {
					// Leave the import unchanged and retry once deletion has had time to finish.
					hasConflict = true
					return nil
				}
				return r.syncEndpointSliceImport(ctx, endpointSliceImport, endpointSliceExport)
			})
			return createOrUpdateErr
		}); err != nil {
			klog.ErrorS(err, "Failed to create or update EndpointSliceImport",
				"endpointSliceImport", key,
				"endpointSliceExport", endpointSliceExportRef,
				"op", op)
			if goerrors.Is(err, errEndpointSliceImportConflict) {
				hasConflict = true
				continue
			}
			return ctrl.Result{}, err
		}
	}

	if hasConflict {
		// Retry periodically, so that the EndpointSlice is distributed once the conflicting
		// EndpointSliceImports are removed.
		return ctrl.Result{RequeueAfter: endpointSliceImportConflictRetryInterval}, nil
	}
	return ctrl.Result{}, nil
}

func logConflictedEndpointSliceImports(conflicts []*fleetnetv1alpha1.EndpointSliceImport, serviceInUseBy *fleetnetv1alpha1.ServiceInUseBy, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) bool {
	hasConflict := false
	for _, endpointSliceImport := range conflicts {
		if _, requested := serviceInUseBy.MemberClusters[fleetnetv1alpha1.ClusterNamespace(endpointSliceImport.Namespace)]; requested {
			hasConflict = true
		}
		klog.ErrorS(errEndpointSliceImportConflict,
			"EndpointSliceImport with the same name is not distributed from this EndpointSliceExport; leaving it untouched",
			"endpointSliceImport", klog.KObj(endpointSliceImport),
			"endpointSliceExport", klog.KObj(endpointSliceExport),
			"recordedSourceNamespace", endpointSliceImport.Annotations[endpointSliceImportSourceNamespaceAnnotation],
			"recordedSourceName", endpointSliceImport.Annotations[endpointSliceImportSourceNameAnnotation],
			"recordedSourceUID", endpointSliceImport.Annotations[endpointSliceImportSourceUIDAnnotation])
	}
	return hasConflict
}

// waitForEligibleSource returns a non-nil result when the export is not eligible to write EndpointSliceImports.
// Once the export is confirmed ineligible (its cluster is no longer a ServiceImport member and it has no active
// InternalServiceExport), the EndpointSliceImports previously distributed from it are withdrawn.
func (r *Reconciler) waitForEligibleSource(
	ctx context.Context,
	serviceImport *fleetnetv1alpha1.ServiceImport,
	endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport,
	endpointSliceImports []*fleetnetv1alpha1.EndpointSliceImport,
	hasConflict bool,
) (*ctrl.Result, error) {
	sourceAccepted, hasMatchingServiceExport, err := r.endpointSliceExportSourceStatus(ctx, serviceImport, endpointSliceExport)
	if err != nil {
		return &ctrl.Result{}, err
	}
	if sourceAccepted && hasMatchingServiceExport {
		return nil, nil
	}
	klog.V(2).InfoS("EndpointSliceExport is waiting for matching ServiceImport membership and an active InternalServiceExport",
		"serviceImport", klog.KObj(serviceImport),
		"endpointSliceExport", klog.KObj(endpointSliceExport),
		"sourceAccepted", sourceAccepted,
		"hasMatchingServiceExport", hasMatchingServiceExport)
	if sourceAccepted || hasMatchingServiceExport {
		return &ctrl.Result{RequeueAfter: endpointSliceImportConflictRetryInterval}, nil
	}
	for _, endpointSliceImport := range endpointSliceImports {
		// Only withdraw existing imports recorded as distributed from this export; legacy imports are left untouched.
		if endpointSliceImport.ResourceVersion == "" || endpointSliceImport.DeletionTimestamp != nil ||
			matchEndpointSliceImportSource(endpointSliceImport, endpointSliceExport) == sourceMismatch {
			continue
		}
		klog.V(2).InfoS("Withdrawing EndpointSliceImport distributed from an ineligible EndpointSliceExport",
			"endpointSliceImport", klog.KObj(endpointSliceImport),
			"endpointSliceExport", klog.KObj(endpointSliceExport))
		if err := r.deleteEndpointSliceImport(ctx, endpointSliceImport); err != nil {
			return &ctrl.Result{}, err
		}
	}
	if hasConflict {
		return &ctrl.Result{RequeueAfter: endpointSliceImportConflictRetryInterval}, nil
	}
	return &ctrl.Result{}, nil
}

func (r *Reconciler) endpointSliceExportSourceStatus(ctx context.Context, serviceImport *fleetnetv1alpha1.ServiceImport, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) (bool, bool, error) {
	sourceClusterID, err := hubconfig.MemberClusterIDFromNamespace(endpointSliceExport.Namespace)
	if err != nil {
		return false, false, err
	}
	sourceAccepted := false
	for _, cluster := range serviceImport.Status.Clusters {
		if sourceClusterID == cluster.Cluster {
			sourceAccepted = true
			break
		}
	}
	hasMatchingServiceExport, err := r.hasMatchingInternalServiceExport(ctx, serviceImport, endpointSliceExport)
	return sourceAccepted, hasMatchingServiceExport, err
}

// hasMatchingInternalServiceExport finds candidates through the cached service-reference index and verifies
// them with live reads, so that a stale cache cannot authorize distribution.
func (r *Reconciler) hasMatchingInternalServiceExport(ctx context.Context, serviceImport *fleetnetv1alpha1.ServiceImport, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) (bool, error) {
	exports := &fleetnetv1alpha1.InternalServiceExportList{}
	serviceKey := types.NamespacedName{Namespace: serviceImport.Namespace, Name: serviceImport.Name}.String()
	if err := r.HubClient.List(ctx, exports,
		client.InNamespace(endpointSliceExport.Namespace),
		client.MatchingFields{internalServiceExportServiceFieldKey: serviceKey}); err != nil {
		return false, err
	}
	for i := range exports.Items {
		if !isMatchingInternalServiceExport(&exports.Items[i], serviceImport) {
			continue
		}
		export := &fleetnetv1alpha1.InternalServiceExport{}
		if err := r.hubAPIReader.Get(ctx, client.ObjectKeyFromObject(&exports.Items[i]), export); err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return false, err
		}
		if isMatchingInternalServiceExport(export, serviceImport) {
			return true, nil
		}
	}
	return false, nil
}

func isMatchingInternalServiceExport(export *fleetnetv1alpha1.InternalServiceExport, serviceImport *fleetnetv1alpha1.ServiceImport) bool {
	if export.DeletionTimestamp != nil ||
		!controllerutil.ContainsFinalizer(export, objectmeta.InternalServiceExportFinalizer) ||
		export.Spec.ServiceReference.Namespace != serviceImport.Namespace ||
		export.Spec.ServiceReference.Name != serviceImport.Name ||
		!equality.Semantic.DeepEqual(export.Spec.Ports, serviceImport.Status.Ports) {
		return false
	}
	conflictCondition := meta.FindStatusCondition(export.Status.Conditions, string(fleetnetv1beta1.ServiceExportConflict))
	return conflictCondition != nil && conflictCondition.Status == metav1.ConditionFalse &&
		conflictCondition.ObservedGeneration >= export.Generation
}

func (r *Reconciler) syncEndpointSliceImport(ctx context.Context, endpointSliceImport *fleetnetv1alpha1.EndpointSliceImport, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) error {
	// Re-verify ownership against the latest copy of an existing import. The update's resource version
	// guards against concurrent changes to the import's ownership.
	if endpointSliceImport.ResourceVersion != "" && matchEndpointSliceImportSource(endpointSliceImport, endpointSliceExport) == sourceMismatch {
		if !isLegacyEndpointSliceImport(endpointSliceImport) {
			return errEndpointSliceImportConflict
		}
		if err := r.checkLegacyEndpointSliceImportSource(ctx, endpointSliceExport); err != nil {
			return err
		}
	}
	setEndpointSliceImportSource(endpointSliceImport, endpointSliceExport)
	endpointSliceImport.Spec = *endpointSliceExport.Spec.DeepCopy()
	return nil
}

// Remove this name-only ownership check after the legacy import migration window.
func (r *Reconciler) checkLegacyEndpointSliceImportSource(ctx context.Context, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) error {
	exports := &fleetnetv1alpha1.EndpointSliceExportList{}
	if err := r.hubAPIReader.List(ctx, exports, client.MatchingFields{"metadata.name": endpointSliceExport.Name}); err != nil {
		return fmt.Errorf("list exports for legacy EndpointSliceImport adoption: %w", err)
	}
	if len(exports.Items) != 1 {
		return fmt.Errorf("%w: legacy adoption requires exactly one same-name export on the hub, found %d", errEndpointSliceImportConflict, len(exports.Items))
	}
	source := &exports.Items[0]
	if source.Namespace != endpointSliceExport.Namespace || source.UID != endpointSliceExport.UID ||
		source.ResourceVersion != endpointSliceExport.ResourceVersion || source.DeletionTimestamp != nil {
		return fmt.Errorf("%w: export changed before legacy adoption", errEndpointSliceImportConflict)
	}
	return nil
}

// SetupWithManager sets up the EndpointSliceExport controller with a controller manager.
func (r *Reconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	r.hubAPIReader = mgr.GetAPIReader()

	// Set up an index for efficient EndpointSliceImport lookup.
	if err := mgr.GetFieldIndexer().IndexField(ctx,
		&fleetnetv1alpha1.EndpointSliceImport{},
		endpointSliceImportNameFieldKey,
		endpointSliceImportIndexerFunc,
	); err != nil {
		klog.ErrorS(err, "Failed to set up index for EndpointSliceImport")
		return err
	}

	// Set up an index for efficient EndpointSliceExport lookup.
	if err := mgr.GetFieldIndexer().IndexField(ctx,
		&fleetnetv1alpha1.EndpointSliceExport{},
		endpointSliceExportOwnerSvcNamespacedNameFieldKey,
		endpointSliceExportIndexerFunc,
	); err != nil {
		klog.ErrorS(err, "Failed to set up index for EndpointSliceExport")
		return err
	}

	// Enqueue EndpointSliceExports for processing when a ServiceImport changes.
	eventHandlers := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		svcImport, ok := o.(*fleetnetv1alpha1.ServiceImport)
		if !ok {
			return []reconcile.Request{}
		}

		endpointSliceExportList := &fleetnetv1alpha1.EndpointSliceExportList{}
		fieldMatcher := client.MatchingFields{
			endpointSliceExportOwnerSvcNamespacedNameFieldKey: fmt.Sprintf("%s/%s", svcImport.Namespace, svcImport.Name),
		}
		if err := r.HubClient.List(ctx, endpointSliceExportList, fieldMatcher); err != nil {
			klog.ErrorS(err,
				"Failed to list EndpointSliceExports for an imported Service",
				"serviceImport", klog.KObj(svcImport))
			return []reconcile.Request{}
		}

		reqs := make([]reconcile.Request, 0, len(endpointSliceExportList.Items))
		for _, endpointSliceExport := range endpointSliceExportList.Items {
			if !objectmeta.IsMemberReservedNamespace(endpointSliceExport.Namespace) {
				continue
			}
			reqs = append(reqs, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: endpointSliceExport.Namespace,
					Name:      endpointSliceExport.Name,
				},
			})
		}
		return reqs
	})

	// Member clusters only export EndpointSlices to their reserved namespaces in the hub cluster; skip
	// EndpointSliceExports created elsewhere.
	return ctrl.NewControllerManagedBy(mgr).
		For(&fleetnetv1alpha1.EndpointSliceExport{}, builder.WithPredicates(objectmeta.MemberReservedNamespacePredicate())).
		Watches(&fleetnetv1alpha1.ServiceImport{}, eventHandlers).
		Complete(r)
}

// withdrawEndpointSliceImports withdraws EndpointSliceImports distributed across the fleet.
func (r *Reconciler) withdrawAllEndpointSliceImports(ctx context.Context, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) error {
	if err := r.withdrawOwnedEndpointSliceImports(ctx, endpointSliceExport); err != nil {
		return err
	}

	// Remove the EndpointSliceExport cleanup finalizer.
	if err := r.removeEndpointSliceExportCleanupFinalizer(ctx, endpointSliceExport); err != nil {
		klog.ErrorS(err, "Failed to remove EndpointSliceImport cleanup finalizer", "endpointSliceExport", klog.KObj(endpointSliceExport))
		return err
	}
	return nil
}

// withdrawOwnedEndpointSliceImports withdraws the EndpointSliceImports distributed from an EndpointSliceExport.
func (r *Reconciler) withdrawOwnedEndpointSliceImports(ctx context.Context, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) error {
	// List all EndpointSlices distributed as EndpointSliceImports.
	endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
	listOpts := client.MatchingFields{
		endpointSliceImportNameFieldKey: endpointSliceExport.Name,
	}
	if err := r.HubClient.List(ctx, endpointSliceImportList, listOpts); err != nil {
		klog.ErrorS(err, "Failed to list EndpointSliceImports by a specific name",
			"endpointSliceImportName", endpointSliceExport.Name,
			"endpointSliceExport", klog.KObj(endpointSliceExport))
		return err
	}

	// Withdraw EndpointSliceImports distributed from this EndpointSliceExport (or an earlier incarnation of it)
	// from member clusters; EndpointSliceImports from other sources, or without a source record, are left untouched.
	for idx := range endpointSliceImportList.Items {
		endpointSliceImport := endpointSliceImportList.Items[idx]
		if matchEndpointSliceImportSource(&endpointSliceImport, endpointSliceExport) == sourceMismatch {
			klog.ErrorS(errEndpointSliceImportConflict,
				"Skipping withdrawal of EndpointSliceImport with the same name that is not distributed from this EndpointSliceExport",
				"endpointSliceImport", klog.KObj(&endpointSliceImport),
				"endpointSliceExport", klog.KObj(endpointSliceExport))
			continue
		}
		if err := r.deleteEndpointSliceImport(ctx, &endpointSliceImport); err != nil {
			klog.ErrorS(err, "Failed to withdraw EndpointSliceImport",
				"endpointSliceImport", klog.KObj(&endpointSliceImport),
				"endpointSliceExport", klog.KObj(endpointSliceExport))
			return err
		}
	}
	return nil
}

// withdrawImportsIfServiceUnexported withdraws the EndpointSliceImports distributed from an EndpointSliceExport
// when its member cluster no longer has a live, non-deleting InternalServiceExport for the owner Service.
func (r *Reconciler) withdrawImportsIfServiceUnexported(ctx context.Context, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) error {
	ownerSvc := endpointSliceExport.Spec.OwnerServiceReference
	exports := &fleetnetv1alpha1.InternalServiceExportList{}
	if err := r.HubClient.List(ctx, exports,
		client.InNamespace(endpointSliceExport.Namespace),
		client.MatchingFields{internalServiceExportServiceFieldKey: types.NamespacedName{Namespace: ownerSvc.Namespace, Name: ownerSvc.Name}.String()}); err != nil {
		return err
	}
	for i := range exports.Items {
		export := &fleetnetv1alpha1.InternalServiceExport{}
		if err := r.hubAPIReader.Get(ctx, client.ObjectKeyFromObject(&exports.Items[i]), export); err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return err
		}
		if export.DeletionTimestamp == nil &&
			export.Spec.ServiceReference.Namespace == ownerSvc.Namespace && export.Spec.ServiceReference.Name == ownerSvc.Name {
			return nil
		}
	}
	klog.V(2).InfoS("Owner Service is no longer exported; withdraw EndpointSliceImports distributed from the EndpointSliceExport",
		"endpointSliceExport", klog.KObj(endpointSliceExport))
	return r.withdrawOwnedEndpointSliceImports(ctx, endpointSliceExport)
}

// deleteEndpointSliceImport deletes an EndpointSliceImport, on the condition that it has not been replaced or
// changed since it was last read (and its ownership verified).
func (r *Reconciler) deleteEndpointSliceImport(ctx context.Context, endpointSliceImport *fleetnetv1alpha1.EndpointSliceImport) error {
	preconditions := client.Preconditions{
		UID:             &endpointSliceImport.UID,
		ResourceVersion: &endpointSliceImport.ResourceVersion,
	}
	if err := apiretry.Do(func() error {
		return r.HubClient.Delete(ctx, endpointSliceImport, preconditions)
	}); err != nil && !errors.IsNotFound(err) {
		return err
	}
	return nil
}

// removeEndpointSliceExportCleanupFinalizer removes the cleanup finalizer from an EndpointSliceExport.
func (r *Reconciler) removeEndpointSliceExportCleanupFinalizer(ctx context.Context, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) error {
	controllerutil.RemoveFinalizer(endpointSliceExport, endpointSliceExportCleanupFinalizer)
	return r.HubClient.Update(ctx, endpointSliceExport)
}

// addEndpointSliceExportCleanupFinalizer adds the cleanup finalizer to an EndpointSliceExport.
func (r *Reconciler) addEndpointSliceExportCleanupFinalizer(ctx context.Context, endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport) error {
	controllerutil.AddFinalizer(endpointSliceExport, endpointSliceExportCleanupFinalizer)
	return r.HubClient.Update(ctx, endpointSliceExport)
}

// scanForEndpointSliceImports lists all EndpointSliceImports across the fleet created from a specific
// EndpointSliceExport, and matches them with the set of member clusters that have requested the EndpointSlice;
// it returns
//   - a list of EndpointSliceImports to withdraw (as their member clusters no longer need them); and
//   - a list of EndpointSliceImports to create or update, including candidates for legacy adoption; and
//   - a list of EndpointSliceImports with the same name that are neither owned nor eligible for adoption.
//
// Note: At this moment, it is guaranteed that any Service can only be imported once across the fleet, consequently
// len(svcInUseBy.MemberClusters) should always be 1. However, this behavior is subject to change as fleet
// networking evolves, and for future compatibility reasons, the function assumes that a Service might have been
// imported to multiple clusters.
func (r *Reconciler) scanForEndpointSliceImports(
	ctx context.Context,
	endpointSliceExport *fleetnetv1alpha1.EndpointSliceExport,
	svcInUseBy *fleetnetv1alpha1.ServiceInUseBy,
) (endpointSliceImportsToWithdraw, endpointSliceImportsToCreateOrUpdate, conflictedEndpointSliceImports []*fleetnetv1alpha1.EndpointSliceImport, err error) {
	// List all EndpointSlices distributed as EndpointSliceImports.
	endpointSliceImportList := &fleetnetv1alpha1.EndpointSliceImportList{}
	listOpts := client.MatchingFields{
		endpointSliceImportNameFieldKey: endpointSliceExport.Name,
	}
	if err := r.HubClient.List(ctx, endpointSliceImportList, listOpts); err != nil {
		klog.ErrorS(err, "Failed to list EndpointSliceImports by a specific name",
			"endpointSliceImportName", endpointSliceExport.Name,
			"endpointSliceExport", klog.KObj(endpointSliceExport))
		return nil, nil, nil, err
	}

	// Match the EndpointSliceImports with the member clusters that have requested the EndpointSlice.
	memberClusters := make(map[fleetnetv1alpha1.ClusterNamespace]fleetnetv1alpha1.ClusterID, len(svcInUseBy.MemberClusters))
	for ns, id := range svcInUseBy.MemberClusters {
		memberClusters[ns] = id
	}
	for idx := range endpointSliceImportList.Items {
		endpointSliceImport := endpointSliceImportList.Items[idx]
		nsKey := fleetnetv1alpha1.ClusterNamespace(endpointSliceImport.Namespace)
		_, requested := memberClusters[nsKey]
		if matchEndpointSliceImportSource(&endpointSliceImport, endpointSliceExport) == sourceMismatch &&
			!(requested && isLegacyEndpointSliceImport(&endpointSliceImport)) {
			conflictedEndpointSliceImports = append(conflictedEndpointSliceImports, &endpointSliceImport)
			delete(memberClusters, nsKey)
			continue
		}
		if requested {
			// A member cluster has requested the EndpointSlice and an EndpointSlice has been distributed to the
			// cluster; the EndpointSliceImport should be updated.
			endpointSliceImportsToCreateOrUpdate = append(endpointSliceImportsToCreateOrUpdate, &endpointSliceImport)
			delete(memberClusters, nsKey)
		} else {
			// No member cluster has imported the EndpointSlice yet an EndpointSlice has been distributed to the cluster;
			// the EndpointSliceImport should be withdrawn.
			endpointSliceImportsToWithdraw = append(endpointSliceImportsToWithdraw, &endpointSliceImport)
		}
	}
	// A member cluster has requested the EndpointSlice but no EndpointSlice has been distributed to the cluster;
	// an EndpointSliceImport should be created.
	for ns := range memberClusters {
		endpointSliceImport := &fleetnetv1alpha1.EndpointSliceImport{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: string(ns),
				Name:      endpointSliceExport.Name,
			},
		}
		endpointSliceImportsToCreateOrUpdate = append(endpointSliceImportsToCreateOrUpdate, endpointSliceImport)
	}
	return endpointSliceImportsToWithdraw, endpointSliceImportsToCreateOrUpdate, conflictedEndpointSliceImports, nil
}
