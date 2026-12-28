/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

// Package objectmeta defines shared meta const used by the networking objects.
package objectmeta

import (
	"fmt"
	"strconv"
	"strings"

	"k8s.io/klog/v2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	fleetnetv1beta1 "go.goms.io/fleet-networking/api/v1beta1"
	"go.goms.io/fleet-networking/pkg/common/hubconfig"
)

const (
	fleetNetworkingPrefix = "networking.fleet.azure.com/"

	// GatewayAPIControllerName identifies Fleet's Azure Front Door Gateway controller.
	GatewayAPIControllerName = fleetNetworkingPrefix + "afd"
)

// Finalizers
const (
	// GatewayAFDCleanupFinalizer retains a Gateway until its owned AFD profile is observed absent.
	GatewayAFDCleanupFinalizer = fleetNetworkingPrefix + "afd-cleanup"

	// InternalServiceExportFinalizer is the finalizer InternalServiceExport controllers adds to mark that a
	// InternalServiceExport can only be deleted after both ServiceImport label and ServiceExport conflict resolution
	// result have been updated.
	InternalServiceExportFinalizer = fleetNetworkingPrefix + "internal-svc-export-cleanup"

	// TrafficManagerProfileFinalizer a finalizer added by the TrafficManagerProfile controller to all trafficManagerProfiles,
	// to make sure that the controller can react to profile deletions if necessary.
	TrafficManagerProfileFinalizer = fleetNetworkingPrefix + "traffic-manager-profile-cleanup"

	// TrafficManagerBackendFinalizer a finalizer added by the TrafficManagerBackend controller to all trafficManagerBackends,
	// to make sure that the controller can react to backend deletions if necessary.
	TrafficManagerBackendFinalizer = fleetNetworkingPrefix + "traffic-manager-backend-cleanup"

	// MetricsFinalizer is the finalizer added by the controller to clean up all metrics.
	MetricsFinalizer = fleetNetworkingPrefix + "metrics-cleanup"
)

// Labels
const (
	// MultiClusterServiceLabelDerivedService is the label added by the MCS controller, which marks the
	// derived Service behind a MCS.
	MultiClusterServiceLabelDerivedService = fleetNetworkingPrefix + "derived-service"

	// ServiceLabelMCSName and ServiceLabelMCSNamespace identify the MCS that owns a derived Service.
	ServiceLabelMCSName      = fleetNetworkingPrefix + "multi-cluster-service-name"
	ServiceLabelMCSNamespace = fleetNetworkingPrefix + "multi-cluster-service-namespace"
)

// IsDerivedServiceOwnedBy reports whether both owner labels match the MCS.
func IsDerivedServiceOwnedBy(labels map[string]string, namespace, name string) bool {
	ownerNamespace, hasNamespace := labels[ServiceLabelMCSNamespace]
	ownerName, hasName := labels[ServiceLabelMCSName]
	return hasNamespace && hasName && ownerNamespace == namespace && ownerName == name
}

// Annotations
const (
	// ServiceImportAnnotationServiceInUseBy is the key of the ServiceInUseBy annotation, which marks the list
	// of member clusters importing an exported Service.
	ServiceImportAnnotationServiceInUseBy = fleetNetworkingPrefix + "service-in-use-by"

	// ExportedObjectAnnotationUniqueName is an annotation that marks the fleet-scoped unique name assigned to
	// an exported object.
	ExportedObjectAnnotationUniqueName = fleetNetworkingPrefix + "fleet-unique-name"

	// ServiceExportAnnotationWeight is an annotation that marks the weight of the ServiceExport.
	ServiceExportAnnotationWeight = fleetNetworkingPrefix + "weight"

	// ServiceAnnotationAzureLoadBalancerInternal is an annotation that marks the Service as an internal load balancer by cloud-provider-azure.
	ServiceAnnotationAzureLoadBalancerInternal = "service.beta.kubernetes.io/azure-load-balancer-internal"

	// ServiceAnnotationLoadBalancerResourceGroup is the annotation used on the service to specify the resource group of
	// load balancer objects that are not in the same resource group as the cluster.
	ServiceAnnotationLoadBalancerResourceGroup = "service.beta.kubernetes.io/azure-load-balancer-resource-group"

	// ServiceAnnotationPLSResourceGroup overrides the resource group for the Service's PLS.
	ServiceAnnotationPLSResourceGroup = "service.beta.kubernetes.io/azure-pls-resource-group"
	// ServiceAnnotationPLSName is the requested name of the Service's PLS.
	ServiceAnnotationPLSName = "service.beta.kubernetes.io/azure-pls-name"

	// ServiceAnnotationAzureDNSLabelName is the annotation used on the service to Specify the DNS label name for the
	// service’s public IP address (PIP). If it is set to empty string, DNS in PIP would be deleted. Because of a bug,
	// before v1.15.10/v1.16.7/v1.17.3, the DNS label on PIP would also be deleted if the annotation is not specified.
	// https://cloud-provider-azure.sigs.k8s.io/topics/loadbalancer/
	ServiceAnnotationAzureDNSLabelName = "service.beta.kubernetes.io/azure-dns-label-name"
)

// Azure Resource Tags
var (
	// AzureTrafficManagerProfileTagKey is the key of the Azure Traffic Manager profile tag when the controller creates it.
	// Note: The tag name cannot have reserved characters '<,>,%,&,\\,?,/' or control characters.
	AzureTrafficManagerProfileTagKey = strings.ReplaceAll(fleetNetworkingPrefix, "/", ".") + "trafficManagerProfile"
)

// IsMemberReservedNamespace returns whether a namespace is reserved by Fleet for a member cluster in the hub cluster.
func IsMemberReservedNamespace(namespace string) bool {
	return strings.HasPrefix(namespace, hubconfig.HubNamespacePrefix)
}

// MemberReservedNamespacePredicate returns a predicate that only admits objects in namespaces reserved by Fleet
// for member clusters in the hub cluster.
func MemberReservedNamespacePredicate() predicate.Predicate {
	return predicate.NewPredicateFuncs(func(o client.Object) bool {
		return IsMemberReservedNamespace(o.GetNamespace())
	})
}

// ExtractWeightFromServiceExport gets the weight from the serviceExport annotation and validates it.
func ExtractWeightFromServiceExport(svcExport *fleetnetv1beta1.ServiceExport) (int64, error) {
	serviceKObj := klog.KObj(svcExport)
	// Setup the weightAnno for the exported service on the hub cluster.
	weightAnno, found := svcExport.Annotations[ServiceExportAnnotationWeight]
	if !found {
		return int64(1), nil
	}
	// check if the weightAnno on the serviceExport in the member cluster is valid
	// The value should be in the range [0, 1000].
	weight, err := strconv.Atoi(weightAnno)
	if err != nil {
		err = fmt.Errorf("the weight annotation is not a valid integer: %s", weightAnno)
		klog.ErrorS(err, "Failed to parse the weight annotation", "serviceExport", serviceKObj)
		return -1, err
	}
	if weight < 0 || weight > 1000 {
		err = fmt.Errorf("the weight annotation is not in the range [0, 1000]: %s", weightAnno)
		klog.ErrorS(err, "The weight annotation is out of range", "serviceExport", serviceKObj)
		return -1, err
	}
	return int64(weight), nil
}
