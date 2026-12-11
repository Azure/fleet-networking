/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"errors"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"go.goms.io/fleet-networking/pkg/common/origintls"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewayresolver"
)

// These predicates classify the single-listener shape, not capability or validity.
func isHTTPSGateway(gateway *gatewayv1.Gateway) bool {
	return len(gateway.Spec.Listeners) == 1 && gateway.Spec.Listeners[0].Protocol == gatewayv1.HTTPSProtocolType
}

func isHTTPSModel(model gatewaymodel.GlobalGateway) bool {
	return len(model.Listeners) == 1 && model.Listeners[0].Protocol == gatewaymodel.ProtocolHTTPS
}

// resolveListeners validates listener configuration and conflicts, populates
// model.Listeners, and initializes gateway.Status.Listeners with pending readiness.
// Invalid, conflicting or missing listeners also mark the Gateway unaccepted.
func resolveListeners(gateway *gatewayv1.Gateway, model *gatewaymodel.GlobalGateway, accepted *metav1.Condition, originTLS ...bool) {
	previous := gateway.Status.Listeners
	gateway.Status.Listeners = nil
	for _, listener := range gateway.Spec.Listeners {
		status := gatewayv1.ListenerStatus{Name: listener.Name}
		for _, old := range previous {
			if old.Name == listener.Name {
				status.Conditions = append([]metav1.Condition(nil), old.Conditions...)
				break
			}
		}
		listenerErr := gatewayresolver.ValidateListener(listener, gateway.Spec, originTLS...)
		conflicted := false
		for _, other := range gateway.Spec.Listeners {
			if other.Name != listener.Name && other.Protocol == listener.Protocol && other.Port == listener.Port &&
				ptr.Deref(other.Hostname, "") == ptr.Deref(listener.Hostname, "") {
				conflicted = true
			}
		}
		listenerAccepted := metav1.Condition{Type: string(gatewayv1.ListenerConditionAccepted), Status: metav1.ConditionTrue,
			Reason: string(gatewayv1.ListenerReasonAccepted), Message: "HTTP listener configuration accepted", ObservedGeneration: gateway.Generation}
		conflict := metav1.Condition{Type: string(gatewayv1.ListenerConditionConflicted), Status: metav1.ConditionFalse,
			Reason: string(gatewayv1.ListenerReasonNoConflicts), Message: "No listener conflicts", ObservedGeneration: gateway.Generation}
		references := metav1.Condition{Type: string(gatewayv1.ListenerConditionResolvedRefs), Status: metav1.ConditionTrue,
			Reason: string(gatewayv1.ListenerReasonResolvedRefs), Message: "Listener has no external references", ObservedGeneration: gateway.Generation}
		if listenerErr != nil {
			reason := gatewayv1.ListenerReasonInvalid
			var validationErr *gatewayresolver.ListenerError
			if errors.As(listenerErr, &validationErr) {
				reason = validationErr.Reason
			}
			listenerAccepted.Status, listenerAccepted.Reason, listenerAccepted.Message = metav1.ConditionFalse, string(reason), listenerErr.Error()
			switch reason {
			case gatewayv1.ListenerReasonInvalidRouteKinds, gatewayv1.ListenerReasonInvalidCertificateRef:
				references.Status, references.Reason, references.Message = metav1.ConditionFalse, string(reason), listenerErr.Error()
			default:
				// Unrelated errors leave only actual, unevaluated certificate references pending.
				if listener.TLS != nil && len(listener.TLS.CertificateRefs) != 0 {
					references.Status, references.Reason, references.Message = metav1.ConditionUnknown, string(gatewayv1.ListenerReasonPending), "TLS certificate references have not been evaluated"
				}
			}
		}
		if conflicted {
			conflict.Status, conflict.Reason, conflict.Message = metav1.ConditionTrue, string(gatewayv1.ListenerReasonHostnameConflict), "Listeners have the same protocol, port and hostname"
			listenerAccepted.Status, listenerAccepted.Reason, listenerAccepted.Message = metav1.ConditionFalse, string(gatewayv1.ListenerReasonPortUnavailable), conflict.Message
		}
		if listenerAccepted.Status == metav1.ConditionFalse {
			accepted.Status, accepted.Reason, accepted.Message = metav1.ConditionFalse, string(gatewayv1.GatewayReasonListenersNotValid), "All listeners must be valid and nonconflicting in the HTTP preview"
		} else {
			status.SupportedKinds = []gatewayv1.RouteGroupKind{{Group: ptr.To(gatewayv1.Group(gatewayv1.GroupName)), Kind: "HTTPRoute"}}
		}
		meta.SetStatusCondition(&status.Conditions, listenerAccepted)
		meta.SetStatusCondition(&status.Conditions, conflict)
		meta.SetStatusCondition(&status.Conditions, references)
		meta.SetStatusCondition(&status.Conditions, metav1.Condition{Type: string(gatewayv1.ListenerConditionProgrammed),
			Status: metav1.ConditionFalse, Reason: string(gatewayv1.ListenerReasonPending), Message: "Awaiting observed AFD private HTTP graph convergence", ObservedGeneration: gateway.Generation})
		gateway.Status.Listeners = append(gateway.Status.Listeners, status)
		// Validation gates provisioning, not the listener's explicit certificate intent.
		defaultCertificate := listener.Protocol == gatewayv1.HTTPSProtocolType && listener.TLS != nil &&
			listener.TLS.Options[gatewayv1.AnnotationKey(origintls.DefaultCertificateOption)] == "true"
		model.Listeners = append(model.Listeners, gatewaymodel.Listener{Name: string(listener.Name), Protocol: string(listener.Protocol),
			Port: listener.Port, Hostname: string(ptr.Deref(listener.Hostname, "")), DefaultCertificate: defaultCertificate})
	}
	if len(gateway.Spec.Listeners) == 0 {
		accepted.Status, accepted.Reason, accepted.Message = metav1.ConditionFalse, string(gatewayv1.GatewayReasonListenersNotValid), "At least one HTTP listener is required"
	}
}
