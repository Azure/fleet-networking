/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
	"go.goms.io/fleet-networking/pkg/common/origintls"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewayresolver"
)

const renewedTLSHostname = "renewed.example.com"

func tlsControllerFixture(t *testing.T, members int) (client.Client, *gatewayv1.Gateway, *gatewayv1.HTTPRoute, *Reconciler, *fakeHTTPProvisioner) {
	t.Helper()
	ctx := context.Background()
	c, gateway, route, service := gatewayFixture(t, members)
	addObservationHub(t, c)
	gateway.Spec.Listeners = []gatewayv1.Listener{{Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443,
		TLS: &gatewayv1.ListenerTLSConfig{Mode: ptr.To(gatewayv1.TLSModeTerminate), Options: map[gatewayv1.AnnotationKey]gatewayv1.AnnotationValue{
			gatewayv1.AnnotationKey(origintls.DefaultCertificateOption): "true",
		}}}}
	if err := c.Update(ctx, gateway); err != nil {
		t.Fatal(err)
	}
	route.Spec.ParentRefs = []gatewayv1.ParentReference{{Name: gatewayv1.ObjectName(gateway.Name)}}
	if err := c.Update(ctx, route); err != nil {
		t.Fatal(err)
	}
	service.UID = "service-import-uid"
	if err := c.Update(ctx, service); err != nil {
		t.Fatal(err)
	}
	service.Status.Ports[0].AppProtocol = ptr.To("https")
	if err := c.Status().Update(ctx, service); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < members; i++ {
		var export fleetnetv1alpha1.InternalServiceExport
		if err := c.Get(ctx, client.ObjectKey{Namespace: fmt.Sprintf("fleet-member-member-%d", i), Name: "store-api"}, &export); err != nil {
			t.Fatal(err)
		}
		export.Spec.Ports = service.Status.Ports
		if err := c.Update(ctx, &export); err != nil {
			t.Fatal(err)
		}
	}
	policy := hubTLSBackendPolicy("store", "api")
	policy.UID, policy.Generation = "operator-policy", 1
	if err := c.Create(ctx, policy); err != nil {
		t.Fatal(err)
	}
	provider := &fakeHTTPProvisioner{}
	provider.progress.State, provider.progress.EndpointHostName = "Programmed", httpPreviewHostname
	provider.suspension.State = "Suspended"
	return c, gateway, route, &Reconciler{SubscriptionID: testSubscriptionID, Client: c, APIReader: c,
		ProfileCleanup: &fakeProfileCleaner{}, HTTPProvisioner: provider}, provider
}

func hubTLSBackendPolicy(namespace, name string) *gatewayv1.BackendTLSPolicy {
	return &gatewayv1.BackendTLSPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name + "-tls"},
		Spec: gatewayv1.BackendTLSPolicySpec{
			TargetRefs: []gatewayv1.LocalPolicyTargetReferenceWithSectionName{{LocalPolicyTargetReference: gatewayv1.LocalPolicyTargetReference{
				Group: gatewayv1.Group(fleetnetv1alpha1.GroupVersion.Group), Kind: "ServiceImport", Name: gatewayv1.ObjectName(name)}}},
			Validation: gatewayv1.BackendTLSPolicyValidation{Hostname: "origin.example.com", WellKnownCACertificates: ptr.To(gatewayv1.WellKnownCACertificatesSystem)},
		}}
}

func TestListenerCountConsistentAcrossStatusAndAttachments(t *testing.T) {
	_, gateway, route, _, _ := tlsControllerFixture(t, 1)
	https := gateway.Spec.Listeners[0]
	secondHTTPS := https
	secondHTTPS.Name = otherName
	http := gatewayv1.Listener{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80}
	secondHTTP := http
	secondHTTP.Name, secondHTTP.Hostname = otherName, ptr.To(gatewayv1.Hostname("other.example.com"))
	for _, tt := range []struct {
		name      string
		listeners []gatewayv1.Listener
	}{
		{name: "no listeners"},
		{name: "single HTTP", listeners: []gatewayv1.Listener{http}},
		{name: "single HTTPS", listeners: []gatewayv1.Listener{https}},
		{name: "HTTP with distinct hostnames", listeners: []gatewayv1.Listener{http, secondHTTP}},
		{name: "multiple HTTPS", listeners: []gatewayv1.Listener{https, secondHTTPS}},
		{name: "mixed protocols", listeners: []gatewayv1.Listener{http, https}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := gateway.DeepCopy()
			current.Spec.Listeners = tt.listeners
			accepted := metav1.Condition{Status: metav1.ConditionTrue}
			model := gatewaymodel.GlobalGateway{}
			resolveListeners(current, &model, &accepted)
			want := metav1.ConditionFalse
			if len(tt.listeners) == 1 {
				want = metav1.ConditionTrue
			}
			if accepted.Status != want {
				t.Errorf("Gateway acceptance = %s, want %s", accepted.Status, want)
			}
			for _, listener := range current.Status.Listeners {
				condition := meta.FindStatusCondition(listener.Conditions, string(gatewayv1.ListenerConditionAccepted))
				if condition == nil || condition.Status != want {
					t.Errorf("listener %s acceptance = %+v, want %s", listener.Name, condition, want)
				}
			}
			attachments, err := gatewayresolver.ResolveAttachments(current, route, route.Spec.ParentRefs[0], nil)
			if want == metav1.ConditionTrue {
				if err != nil || len(attachments) != 1 {
					t.Fatalf("single listener attachments = %+v, error = %v", attachments, err)
				}
				return
			}
			var attachmentErr *gatewayresolver.AttachmentError
			reason := gatewayv1.RouteReasonNotAllowedByListeners
			if len(tt.listeners) == 0 {
				reason = gatewayv1.RouteReasonNoMatchingParent
			}
			if len(attachments) != 0 || !errors.As(err, &attachmentErr) || attachmentErr.Reason != reason {
				t.Fatalf("invalid listener count attachments = %+v, error = %v, want %s", attachments, err, reason)
			}
		})
	}
}

func TestListenerReferenceConditionsFollowValidationReason(t *testing.T) {
	_, gateway, _, _, _ := tlsControllerFixture(t, 1)
	for _, tt := range []struct {
		name             string
		change           func(*gatewayv1.Gateway)
		acceptedReason   gatewayv1.ListenerConditionReason
		referencesStatus metav1.ConditionStatus
		referencesReason gatewayv1.ListenerConditionReason
	}{
		{
			name: "valid HTTP", change: func(g *gatewayv1.Gateway) {
				g.Spec.Listeners = []gatewayv1.Listener{{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80}}
			},
			acceptedReason: gatewayv1.ListenerReasonAccepted, referencesStatus: metav1.ConditionTrue, referencesReason: gatewayv1.ListenerReasonResolvedRefs,
		},
		{
			name:           "valid default certificate HTTPS",
			acceptedReason: gatewayv1.ListenerReasonAccepted, referencesStatus: metav1.ConditionTrue, referencesReason: gatewayv1.ListenerReasonResolvedRefs,
		},
		{
			name: "invalid HTTP port without references", change: func(g *gatewayv1.Gateway) {
				g.Spec.Listeners = []gatewayv1.Listener{{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 81}}
			},
			acceptedReason: gatewayv1.ListenerReasonUnsupportedProtocol, referencesStatus: metav1.ConditionTrue, referencesReason: gatewayv1.ListenerReasonResolvedRefs,
		},
		{
			name: "invalid HTTPS namespace selector without references", change: func(g *gatewayv1.Gateway) {
				g.Spec.Listeners[0].AllowedRoutes = &gatewayv1.AllowedRoutes{Namespaces: &gatewayv1.RouteNamespaces{From: ptr.To(gatewayv1.NamespacesFromSelector)}}
			},
			acceptedReason: gatewayv1.ListenerReasonInvalid, referencesStatus: metav1.ConditionTrue, referencesReason: gatewayv1.ListenerReasonResolvedRefs,
		},
		{
			name: "multiple listeners without references", change: func(g *gatewayv1.Gateway) {
				g.Spec.Listeners = append(g.Spec.Listeners, gatewayv1.Listener{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80})
			},
			acceptedReason: gatewayv1.ListenerReasonInvalid, referencesStatus: metav1.ConditionTrue, referencesReason: gatewayv1.ListenerReasonResolvedRefs,
		},
		{
			name: "unsupported certificate reference", change: func(g *gatewayv1.Gateway) {
				g.Spec.Listeners[0].TLS.CertificateRefs = []gatewayv1.SecretObjectReference{{Name: "certificate"}}
			},
			acceptedReason: gatewayv1.ListenerReasonInvalidCertificateRef, referencesStatus: metav1.ConditionFalse, referencesReason: gatewayv1.ListenerReasonInvalidCertificateRef,
		},
		{
			name: "missing HTTPS certificate configuration", change: func(g *gatewayv1.Gateway) {
				g.Spec.Listeners[0].TLS = nil
			},
			acceptedReason: gatewayv1.ListenerReasonInvalidCertificateRef, referencesStatus: metav1.ConditionFalse, referencesReason: gatewayv1.ListenerReasonInvalidCertificateRef,
		},
		{
			name: "unsupported route kind", change: func(g *gatewayv1.Gateway) {
				g.Spec.Listeners[0].AllowedRoutes = &gatewayv1.AllowedRoutes{Kinds: []gatewayv1.RouteGroupKind{{Kind: "TCPRoute"}}}
			},
			acceptedReason: gatewayv1.ListenerReasonInvalidRouteKinds, referencesStatus: metav1.ConditionFalse, referencesReason: gatewayv1.ListenerReasonInvalidRouteKinds,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := gateway.DeepCopy()
			if tt.change != nil {
				tt.change(current)
			}
			accepted := metav1.Condition{Status: metav1.ConditionTrue}
			model := gatewaymodel.GlobalGateway{}
			resolveListeners(current, &model, &accepted)
			listenerAccepted := meta.FindStatusCondition(current.Status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionAccepted))
			wantAccepted := metav1.ConditionFalse
			if tt.acceptedReason == gatewayv1.ListenerReasonAccepted {
				wantAccepted = metav1.ConditionTrue
			}
			if listenerAccepted == nil || listenerAccepted.Status != wantAccepted || listenerAccepted.Reason != string(tt.acceptedReason) ||
				accepted.Status != wantAccepted {
				t.Fatalf("incorrect listener/Gateway acceptance: listener=%+v gateway=%+v", listenerAccepted, accepted)
			}
			references := meta.FindStatusCondition(current.Status.Listeners[0].Conditions, string(gatewayv1.ListenerConditionResolvedRefs))
			if references == nil || references.Status != tt.referencesStatus || references.Reason != string(tt.referencesReason) ||
				references.ObservedGeneration != current.Generation {
				t.Fatalf("reference condition=%+v, want %s/%s at generation %d",
					references, tt.referencesStatus, tt.referencesReason, current.Generation)
			}
			if references.Status == metav1.ConditionFalse && references.Message != listenerAccepted.Message {
				t.Fatalf("reference failure lost validation detail: references=%+v accepted=%+v", references, listenerAccepted)
			}
		})
	}
}

func TestListenerDefaultCertificateReflectsIntent(t *testing.T) {
	_, gateway, _, _, _ := tlsControllerFixture(t, 1)
	for _, tt := range []struct {
		name        string
		change      func(*gatewayv1.Listener)
		certificate bool
		accepted    bool
	}{
		{name: "valid HTTPS", certificate: true, accepted: true},
		{name: "unrelated validation failure", certificate: true, change: func(l *gatewayv1.Listener) {
			l.AllowedRoutes = &gatewayv1.AllowedRoutes{Kinds: []gatewayv1.RouteGroupKind{{Kind: "TCPRoute"}}}
		}},
		{name: "missing option", change: func(l *gatewayv1.Listener) { l.TLS.Options = nil }},
		{name: "false option", change: func(l *gatewayv1.Listener) {
			l.TLS.Options[gatewayv1.AnnotationKey(origintls.DefaultCertificateOption)] = "false"
		}},
		{name: "nil TLS", change: func(l *gatewayv1.Listener) { l.TLS = nil }},
		{name: "HTTP with default certificate option", change: func(l *gatewayv1.Listener) {
			l.Protocol, l.Port = gatewayv1.HTTPProtocolType, 80
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := gateway.DeepCopy()
			if tt.change != nil {
				tt.change(&current.Spec.Listeners[0])
			}
			accepted := metav1.Condition{Status: metav1.ConditionTrue}
			model := gatewaymodel.GlobalGateway{}
			resolveListeners(current, &model, &accepted)
			if len(model.Listeners) != 1 || model.Listeners[0].DefaultCertificate != tt.certificate {
				t.Errorf("certificate intent=%+v, want %t", model.Listeners, tt.certificate)
			}
			if (accepted.Status == metav1.ConditionTrue) != tt.accepted {
				t.Fatalf("certificate intent changed the validation gate: %+v", accepted)
			}
		})
	}
}

type tlsStatusCountingClient struct {
	client.Client
	targetReads, namespaceReads, routesListed, policiesListed, policyLists int
	unscopedList                                                           bool
}

func (c *tlsStatusCountingClient) Get(ctx context.Context, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
	switch object.(type) {
	case *fleetnetv1alpha1.ServiceImport:
		c.targetReads++
	case *corev1.Namespace:
		c.namespaceReads++
	}
	return c.Client.Get(ctx, key, object, options...)
}

func (c *tlsStatusCountingClient) List(ctx context.Context, list client.ObjectList, options ...client.ListOption) error {
	err := c.Client.List(ctx, list, options...)
	selector := (&client.ListOptions{}).ApplyOptions(options).FieldSelector
	switch objects := list.(type) {
	case *gatewayv1.HTTPRouteList:
		c.routesListed += len(objects.Items)
		c.unscopedList = c.unscopedList || selector == nil || selector.Empty()
	case *gatewayv1.BackendTLSPolicyList:
		c.policiesListed += len(objects.Items)
		c.policyLists++
		c.unscopedList = c.unscopedList || selector == nil || selector.Empty()
	}
	return err
}

func TestTLSControllerStatusWorkIsScopedToGateway(t *testing.T) {
	ctx := context.Background()
	c, gateway, route, r, _ := tlsControllerFixture(t, 1)
	route.Spec.Rules = append(route.Spec.Rules, route.Spec.Rules[0], route.Spec.Rules[0])
	if err := c.Update(ctx, route); err != nil {
		t.Fatal(err)
	}
	repeated := route.DeepCopy()
	repeated.Name, repeated.ResourceVersion, repeated.UID = "repeated", "", "repeated"
	if err := c.Create(ctx, repeated); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("unrelated-%d", i)
		other := gateway.DeepCopy()
		other.Name, other.ResourceVersion, other.UID = name, "", types.UID(name)
		if err := c.Create(ctx, other); err != nil {
			t.Fatal(err)
		}
		otherRoute := route.DeepCopy()
		otherRoute.Name, otherRoute.ResourceVersion, otherRoute.UID = name, "", types.UID(name)
		otherRoute.Spec.ParentRefs = []gatewayv1.ParentReference{{Name: gatewayv1.ObjectName(name)}}
		otherRoute.Spec.Rules = otherRoute.Spec.Rules[:1]
		otherRoute.Spec.Rules[0].BackendRefs[0].Name = gatewayv1.ObjectName(name)
		otherPolicy := hubTLSBackendPolicy(route.Namespace, name)
		otherPolicy.UID, otherPolicy.Generation = types.UID(name), 1
		for _, object := range []client.Object{otherRoute, otherPolicy,
			&fleetnetv1alpha1.ServiceImport{ObjectMeta: metav1.ObjectMeta{Namespace: route.Namespace, Name: name}}} {
			if err := c.Create(ctx, object); err != nil {
				t.Fatal(err)
			}
		}
	}
	counter := &tlsStatusCountingClient{Client: c}
	r.Client, r.APIReader = counter, counter
	if err := r.reconcileTLSPolicies(ctx, gateway); err != nil {
		t.Fatal(err)
	}
	if counter.unscopedList || counter.routesListed != 2 || counter.targetReads != 1 ||
		counter.namespaceReads != 1 || counter.policiesListed != 1 || counter.policyLists != 2 {
		t.Fatalf("status work includes unrelated objects or repeats backend reads: %+v", counter)
	}
	var policy gatewayv1.BackendTLSPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: route.Namespace, Name: "api-tls"}, &policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Status.Ancestors) != 1 || policy.Status.Ancestors[0].AncestorRef.Name != gatewayv1.ObjectName(gateway.Name) {
		t.Fatalf("scoped pass did not publish its Gateway ancestor: %+v", policy.Status)
	}
}

func TestTLSControllerScopedStatusPreservesOtherAncestorsAndRemovesStaleOwnEntry(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*gatewayv1.Gateway, *gatewayv1.HTTPRoute, *gatewayv1.BackendTLSPolicy)
	}{
		{name: "route removed", change: func(_ *gatewayv1.Gateway, route *gatewayv1.HTTPRoute, _ *gatewayv1.BackendTLSPolicy) {
			route.Spec.ParentRefs = nil
		}},
		{name: "backend changed", change: func(_ *gatewayv1.Gateway, route *gatewayv1.HTTPRoute, _ *gatewayv1.BackendTLSPolicy) {
			route.Spec.Rules[0].BackendRefs[0].Name = otherName
		}},
		{name: "policy retargeted", change: func(_ *gatewayv1.Gateway, _ *gatewayv1.HTTPRoute, policy *gatewayv1.BackendTLSPolicy) {
			policy.Spec.TargetRefs[0].Name = otherName
		}},
		{name: "route unsupported", change: func(_ *gatewayv1.Gateway, route *gatewayv1.HTTPRoute, _ *gatewayv1.BackendTLSPolicy) {
			route.Spec.Hostnames = []gatewayv1.Hostname{"unsupported.example.com"}
		}},
		{name: "listener changed", change: func(gateway *gatewayv1.Gateway, _ *gatewayv1.HTTPRoute, _ *gatewayv1.BackendTLSPolicy) {
			gateway.Spec.Listeners[0].Protocol = gatewayv1.HTTPProtocolType
		}},
		{name: "gateway deleting", change: func(gateway *gatewayv1.Gateway, _ *gatewayv1.HTTPRoute, _ *gatewayv1.BackendTLSPolicy) {
			now := metav1.Now()
			gateway.DeletionTimestamp = &now
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			c, gateway, route, r, _ := tlsControllerFixture(t, 1)
			var policy gatewayv1.BackendTLSPolicy
			key := client.ObjectKey{Namespace: route.Namespace, Name: "api-tls"}
			if err := c.Get(ctx, key, &policy); err != nil {
				t.Fatal(err)
			}
			others := []gatewayv1.PolicyAncestorStatus{
				{AncestorRef: gatewayv1.ParentReference{Name: "external"}, ControllerName: gatewayv1.GatewayController(objectmeta.GatewayAPIControllerName)},
				{AncestorRef: gatewayv1.ParentReference{Name: gatewayv1.ObjectName(gateway.Name)}, ControllerName: "other.example.com/controller"},
			}
			policy.Status.Ancestors = others
			if err := c.Status().Update(ctx, &policy); err != nil {
				t.Fatal(err)
			}
			if err := r.reconcileTLSPolicies(ctx, gateway); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, key, &policy); err != nil {
				t.Fatal(err)
			}
			if len(policy.Status.Ancestors) != 3 || !reflect.DeepEqual(policy.Status.Ancestors[:2], others) {
				t.Fatalf("shared/foreign ancestors lost on addition: %+v", policy.Status)
			}
			// Keep the current entry before other entries to detect reorder-only patches.
			policy.Status.Ancestors = append(policy.Status.Ancestors[2:], others...)
			if err := c.Status().Update(ctx, &policy); err != nil {
				t.Fatal(err)
			}
			before := policy.DeepCopy()
			if err := r.reconcileTLSPolicies(ctx, gateway); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, key, &policy); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(policy.Status, before.Status) || policy.ResourceVersion != before.ResourceVersion {
				t.Fatalf("unchanged status caused a patch: before=%+v after=%+v", before, policy)
			}
			tt.change(gateway, route, &policy)
			for _, object := range []client.Object{route, &policy} {
				if err := c.Update(ctx, object); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.reconcileTLSPolicies(ctx, gateway); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, key, &policy); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(policy.Status.Ancestors, others) {
				t.Fatalf("stale own ancestor retained or unrelated status changed: %+v", policy.Status)
			}
		})
	}
}

func TestTLSControllerPreservesOperatorPolicyAndTracksSharedReferences(t *testing.T) {
	ctx := context.Background()
	c, gateway, route, r, provider := tlsControllerFixture(t, 2)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	for i := 0; i < 2; i++ {
		if _, err := r.Reconcile(ctx, request); err != nil {
			t.Fatal(err)
		}
	}
	assertHTTPGatewayReadiness(t, c, gateway, true)
	var policy gatewayv1.BackendTLSPolicy
	policyKey := client.ObjectKey{Namespace: "store", Name: "api-tls"}
	if err := c.Get(ctx, policyKey, &policy); err != nil {
		t.Fatal(err)
	}
	originalSpec := policy.Spec.DeepCopy()
	if len(policy.OwnerReferences) != 0 || len(policy.Status.Ancestors) != 1 ||
		policy.Status.Ancestors[0].AncestorRef.Name != gatewayv1.ObjectName(gateway.Name) {
		t.Fatalf("hub policy ownership/status is not target/real Gateway based: %+v", policy)
	}
	shared := gateway.DeepCopy()
	shared.Name, shared.UID, shared.ResourceVersion, shared.Finalizers = "shared", "shared-uid", "", nil
	if err := c.Create(ctx, shared); err != nil {
		t.Fatal(err)
	}
	route.Spec.ParentRefs = append(route.Spec.ParentRefs, gatewayv1.ParentReference{Name: "shared"})
	if err := c.Update(ctx, route); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileTLSPolicies(ctx, shared); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, policyKey, &policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Status.Ancestors) != 2 {
		t.Fatalf("shared Gateway ancestry missing: %+v", policy.Status)
	}
	route.Spec.ParentRefs = route.Spec.ParentRefs[1:]
	if err := c.Update(ctx, route); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileTLSPolicies(ctx, gateway); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, policyKey, &policy); err != nil || len(policy.Status.Ancestors) != 1 || policy.Status.Ancestors[0].AncestorRef.Name != "shared" {
		t.Fatalf("withdrawing first ref broke shared policy: %+v %v", policy.Status, err)
	}
	if err := c.Delete(ctx, route); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileTLSPolicies(ctx, shared); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, policyKey, &policy); err != nil || len(policy.Status.Ancestors) != 0 ||
		!reflect.DeepEqual(originalSpec, &policy.Spec) || len(policy.OwnerReferences) != 0 {
		t.Fatalf("last reference must not delete or adopt operator policy: %+v %v", policy, err)
	}
	if provider.calls == 0 {
		t.Fatal("secure graph was never provisioned")
	}
}

func TestTLSControllerCleansAncestorAfterGatewayDisappears(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, provider := tlsControllerFixture(t, 1)
	if err := r.reconcileTLSPolicies(ctx, gateway); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, gateway); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
		t.Fatal(err)
	}
	var policy gatewayv1.BackendTLSPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: "store", Name: "api-tls"}, &policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Status.Ancestors) != 0 || provider.calls != 0 || provider.withdrawals != 0 {
		t.Fatalf("missing Gateway cleanup retained ancestry or invoked provisioning: %+v", policy.Status)
	}
}

func TestTLSControllerDiscoveryExclusionAndInvalidHubPolicy(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, provider := tlsControllerFixture(t, 2)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	var export fleetnetv1alpha1.InternalServiceExport
	key := client.ObjectKey{Namespace: "fleet-member-member-0", Name: "store-api"}
	if err := c.Get(ctx, key, &export); err != nil {
		t.Fatal(err)
	}
	export.Spec.PrivateLinkOrigin.Ready = false
	if err := c.Update(ctx, &export); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	assertHTTPGatewayReadiness(t, c, gateway, true)
	backend := provider.model.Routes[0].Rules[0].Backends[0]
	if len(backend.Origins) != 1 || len(backend.ExcludedOrigins) != 1 {
		t.Fatalf("local failure not isolated: %+v", backend)
	}
	if !strings.Contains(meta.FindStatusCondition(gateway.Status.Conditions, "Programmed").Message, "reduced capacity") {
		t.Fatal("degradation hidden")
	}
	var policy gatewayv1.BackendTLSPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: "store", Name: "api-tls"}, &policy); err != nil {
		t.Fatal(err)
	}
	policy.Spec.Validation.Hostname = "*.example.com"
	if err := c.Update(ctx, &policy); err != nil {
		t.Fatal(err)
	}
	calls := provider.calls
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	assertHTTPGatewayReadiness(t, c, gateway, false)
	if provider.calls != calls || provider.withdrawals == 0 {
		t.Fatal("conflicting valid identity was programmed instead of withdrawing")
	}
}

func TestControllerEarlyInventoryFailureRetriesWithoutSuspension(t *testing.T) {
	for _, mode := range []string{string(gatewayv1.HTTPProtocolType), string(gatewayv1.HTTPSProtocolType), "mixed"} {
		secure := mode != string(gatewayv1.HTTPProtocolType)
		for _, namespaceRead := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/namespace=%t", mode, namespaceRead), func(t *testing.T) {
				ctx := context.Background()
				var c client.Client
				var gateway *gatewayv1.Gateway
				var route *gatewayv1.HTTPRoute
				var r *Reconciler
				var provider *fakeHTTPProvisioner
				if secure {
					c, gateway, route, r, provider = tlsControllerFixture(t, 1)
				} else {
					c, gateway, route, r, provider = httpControllerFixture(t)
				}
				request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
				if _, err := r.Reconcile(ctx, request); err != nil {
					t.Fatal(err)
				}
				assertHTTPGatewayReadiness(t, c, gateway, true)
				if mode == "mixed" {
					if err := c.Get(ctx, request.NamespacedName, gateway); err != nil {
						t.Fatal(err)
					}
					gateway.Spec.Listeners = append(gateway.Spec.Listeners, gatewayv1.Listener{Name: "http", Protocol: gatewayv1.HTTPProtocolType, Port: 80})
					gateway.Generation++
					if err := c.Update(ctx, gateway); err != nil {
						t.Fatal(err)
					}
				}
				failure := apierrors.NewTimeoutError("injected early inventory read timeout", 1)
				r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
					List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
						if _, routes := list.(*gatewayv1.HTTPRouteList); routes && !namespaceRead {
							return failure
						}
						return cl.List(ctx, list, opts...)
					},
					Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
						if _, namespace := object.(*corev1.Namespace); namespace && namespaceRead && key.Name == route.Namespace {
							return failure
						}
						return cl.Get(ctx, key, object, opts...)
					},
				})
				calls, withdrawals := provider.calls, provider.withdrawals
				for attempt := 1; attempt <= 2; attempt++ {
					if _, err := r.Reconcile(ctx, request); !errors.Is(err, failure) {
						t.Fatalf("inventory error was lost: %v", err)
					}
					if provider.calls != calls || provider.withdrawals != withdrawals {
						t.Fatalf("inventory failure reached provisioning or suspension: calls=%d/%d withdrawals=%d/%d",
							provider.calls, calls, provider.withdrawals, withdrawals)
					}
					assertHTTPGatewayReadiness(t, c, gateway, false)
				}
			})
		}
	}
}

func TestHTTPSProgrammedEventFollowsPersistedStatus(t *testing.T) {
	for _, statusFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("statusFails=%t", statusFails), func(t *testing.T) {
			c, gateway, _, r, _ := tlsControllerFixture(t, 1)
			recorder := events.NewFakeRecorder(10)
			r.Recorder = recorder
			if statusFails {
				r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
					SubResourcePatch: func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
						return errors.New("status publication denied")
					},
				})
			}
			request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
			if _, err := r.Reconcile(context.Background(), request); (err != nil) != statusFails {
				t.Fatalf("status error lost: %v", err)
			}
			if statusFails {
				assertObservationEvent(t, recorder, "")
				return
			}
			assertHTTPGatewayReadiness(t, c, gateway, true)
			assertObservationEvent(t, recorder, "Normal AFDHTTPSProgrammed")
			if _, err := r.Reconcile(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			assertObservationEvent(t, recorder, "")
		})
	}
}

func TestTLSEarlyInventoryFailureDoesNotSuspendAfterOwnershipLoss(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, provider := tlsControllerFixture(t, 1)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
		t.Fatal(err)
	}
	assertHTTPGatewayReadiness(t, c, gateway, true)
	failure := errors.New("route inventory unavailable after finalizer removal")
	r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, routes := list.(*gatewayv1.HTTPRouteList); !routes {
				return cl.List(ctx, list, opts...)
			}
			current := gateway.DeepCopy()
			current.Finalizers = nil
			if err := c.Update(ctx, current); err != nil {
				t.Fatal(err)
			}
			return failure
		},
	})
	staging, err := r.stageGraph(ctx, gateway)
	if !errors.Is(err, failure) || staging != nil || provider.withdrawals != 0 {
		t.Fatalf("inventory failure bypassed current cleanup ownership: staging=%+v err=%v withdrawals=%d",
			staging, err, provider.withdrawals)
	}
}

func TestPreparationReadFailureRetriesWithoutSuspension(t *testing.T) {
	for _, tt := range []struct {
		name                            string
		policy, http, graphOnly, denied bool
		failAt                          int
		ownershipLoss                   string
	}{
		{name: "policy first revalidation", policy: true, failAt: 2},
		{name: "policy final revalidation", policy: true, failAt: 3},
		{name: "exports first revalidation", failAt: 2},
		{name: "exports final revalidation", failAt: 3},
		{name: "HTTP staging preserved", http: true, failAt: 2},
		{name: "disabled graph staging preserved", graphOnly: true, failAt: 2},
		{name: "finalizer lost", failAt: 2, ownershipLoss: "finalizer"},
		{name: "generation changed", failAt: 2, ownershipLoss: "generation"},
		{name: "suspension failure not consulted", policy: true, failAt: 2, denied: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			c, gateway, _, r, provider := tlsControllerFixture(t, 1)
			if tt.http {
				c, gateway, _, r, provider = httpControllerFixture(t)
			}
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
				t.Fatal(err)
			}
			assertHTTPGatewayReadiness(t, c, gateway, true)
			failure, denied := errors.New("preparation inventory unavailable"), errors.New("suspension denied")
			if tt.denied {
				provider.err = denied
			}
			stager := &fakeGraphStager{}
			if tt.graphOnly {
				r.HTTPProvisioner, r.GraphStager = nil, stager
			}
			reads := 0
			r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					var dependency bool
					if tt.policy {
						_, dependency = list.(*gatewayv1.BackendTLSPolicyList)
					} else {
						_, dependency = list.(*fleetnetv1alpha1.InternalServiceExportList)
					}
					if dependency {
						reads++
						if reads == tt.failAt {
							if tt.ownershipLoss != "" {
								current := gateway.DeepCopy()
								if tt.ownershipLoss == "finalizer" {
									current.Finalizers = nil
								} else {
									current.Generation++
								}
								if err := c.Update(ctx, current); err != nil {
									t.Fatal(err)
								}
							}
							return failure
						}
					}
					return cl.List(ctx, list, opts...)
				},
			})
			staging, err := r.stageGraph(ctx, gateway)
			if !errors.Is(err, failure) || reads != tt.failAt || provider.calls != 1 || stager.calls != 0 || staging == nil {
				t.Fatalf("preparation failure was lost or reached provisioning: staging=%+v err=%v reads=%d calls=%d/%d",
					staging, err, reads, provider.calls, stager.calls)
			}
			if provider.withdrawals != 0 || stager.suspensions != 0 {
				t.Fatalf("failed preparation read reached suspension: provider=%+v stager=%+v", provider, stager)
			}
			assertPreparationStagingPreserved(t, staging, gateway, failure, tt.graphOnly)
			if errors.Is(err, denied) {
				t.Fatalf("preparation read failure attempted enforcement: %v", err)
			}
		})
	}
}

func TestWithdrawalRevalidationFailureRetriesWithoutSuspension(t *testing.T) {
	for _, tt := range []struct {
		name                 string
		policy, http, denied bool
		ownershipLoss        string
	}{
		{name: "revoked policy then policy read failure", policy: true},
		{name: "revoked policy then export read failure"},
		{name: "HTTP read failure", http: true},
		{name: "finalizer lost", ownershipLoss: "finalizer"},
		{name: "generation changed", ownershipLoss: "generation"},
		{name: "suspension failure not consulted", policy: true, denied: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			c, gateway, _, r, provider := tlsControllerFixture(t, 1)
			if tt.http {
				c, gateway, _, r, provider = httpControllerFixture(t)
			}
			request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
			if _, err := r.Reconcile(ctx, request); err != nil {
				t.Fatal(err)
			}
			assertHTTPGatewayReadiness(t, c, gateway, true)
			if tt.http {
				var export fleetnetv1alpha1.InternalServiceExport
				if err := c.Get(ctx, client.ObjectKey{Namespace: ownershipExportNamespace, Name: "store-api"}, &export); err != nil {
					t.Fatal(err)
				}
				export.Spec.PrivateLinkOrigin.Ready = false
				if err := c.Update(ctx, &export); err != nil {
					t.Fatal(err)
				}
			} else if err := c.Delete(ctx, hubTLSBackendPolicy("store", "api")); err != nil {
				t.Fatal(err)
			}
			failure, denied := errors.New("withdrawal revalidation inventory unavailable"), errors.New("suspension denied")
			if tt.denied {
				provider.err = denied
			}
			reads := 0
			r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					var dependency bool
					if tt.policy {
						_, dependency = list.(*gatewayv1.BackendTLSPolicyList)
					} else {
						_, dependency = list.(*fleetnetv1alpha1.InternalServiceExportList)
					}
					if dependency {
						reads++
						if reads == 2 {
							if tt.ownershipLoss != "" {
								current := gateway.DeepCopy()
								if tt.ownershipLoss == "finalizer" {
									current.Finalizers = nil
								} else {
									current.Generation++
								}
								if err := c.Update(ctx, current); err != nil {
									t.Fatal(err)
								}
							}
							return failure
						}
					}
					return cl.List(ctx, list, opts...)
				},
			})
			_, err := r.Reconcile(ctx, request)
			if !errors.Is(err, failure) {
				t.Fatalf("withdrawal revalidation error was lost: %v", err)
			}
			if provider.calls != 1 || provider.withdrawals != 0 {
				t.Fatalf("failed withdrawal revalidation reached AFD: calls=%d withdrawals=%d",
					provider.calls, provider.withdrawals)
			}
			assertHTTPGatewayReadiness(t, c, gateway, false)
			if errors.Is(err, denied) {
				t.Fatalf("withdrawal read failure attempted enforcement: %v", err)
			}
		})
	}
}

func assertPreparationStagingPreserved(t *testing.T, staging *gatewayStaging, gateway *gatewayv1.Gateway, failure error, graphOnly bool) {
	t.Helper()
	if staging.invalid || staging.model.UID != string(gateway.UID) || !errors.Is(staging.err, failure) ||
		(staging.http == nil) != graphOnly {
		t.Fatalf("inapplicable suspension replaced preparation staging: %+v", staging)
	}
}

func TestPostProviderReadFailureRetriesWithoutSuspension(t *testing.T) {
	failure, denied, patchDenied := errors.New("post-provider inventory unavailable"),
		errors.New("suspension denied"), errors.New("status patch denied")
	for _, tt := range []struct {
		name                            string
		policy, http, waf, conflict     bool
		denied, recoverOnRetry          bool
		loseFinalizer, changeGeneration bool
		failAt                          int
		patchErr                        error
	}{
		{name: "policy ready revalidation", policy: true, failAt: 2},
		{name: "exports ready revalidation", failAt: 2},
		{name: "exports status resolution", failAt: 1},
		{name: "status conflict", policy: true, conflict: true, failAt: 2},
		{name: "status patch denied", patchErr: patchDenied, failAt: 2},
		{name: "HTTP unchanged", http: true, failAt: 2},
		{name: "WAF HTTP ready revalidation", http: true, waf: true, failAt: 2},
		{name: "finalizer lost", failAt: 2, loseFinalizer: true},
		{name: "generation changed", failAt: 2, changeGeneration: true},
		{name: "suspension failure not consulted", denied: true, failAt: 2},
		{name: "retry revalidates current intent", policy: true, conflict: true, recoverOnRetry: true, failAt: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			c, gateway, _, r, provider := tlsControllerFixture(t, 1)
			if tt.http {
				c, gateway, _, r, provider = httpControllerFixture(t)
			}
			if tt.waf {
				gateway.Annotations = map[string]string{
					"networking.fleet.azure.com/afd-waf-policy-id": "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/security/providers/Microsoft.Network/frontdoorWebApplicationFirewallPolicies/waf",
				}
				if err := c.Update(ctx, gateway); err != nil {
					t.Fatal(err)
				}
			}
			request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
			if _, err := r.Reconcile(ctx, request); err != nil {
				t.Fatal(err)
			}
			assertHTTPGatewayReadiness(t, c, gateway, true)
			reads, patches := 0, 0
			r.retryLimiter = newGatewayRetryLimiter()
			r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					var dependency bool
					if tt.policy {
						_, dependency = list.(*gatewayv1.BackendTLSPolicyList)
					} else {
						_, dependency = list.(*fleetnetv1alpha1.InternalServiceExportList)
					}
					// Only reads after the second provider call can fail.
					if !dependency || provider.calls != 2 {
						return cl.List(ctx, list, opts...)
					}
					reads++
					if reads == tt.failAt {
						loseTLSCleanupOwnership(t, c, gateway, tt.loseFinalizer, tt.changeGeneration)
						if tt.denied {
							provider.err = denied
						}
					}
					if reads >= tt.failAt && (!tt.recoverOnRetry || reads == tt.failAt) {
						return failure
					}
					return cl.List(ctx, list, opts...)
				},
			})
			r.Client = postProviderStatusClient(t, c, provider, tt.conflict, tt.patchErr, &patches)
			_, err := r.Reconcile(ctx, request)
			if tt.recoverOnRetry {
				if err != nil || provider.withdrawals != 0 || patches != 1 || reads != 4 {
					t.Fatalf("successful retry lost valid readiness: err=%v withdrawals=%d patches=%d reads=%d", err, provider.withdrawals, patches, reads)
				}
				assertHTTPGatewayReadiness(t, c, gateway, true)
				return
			}
			if !errors.Is(err, failure) || reads < tt.failAt || provider.calls != 2 {
				t.Fatalf("post-provider failure was lost or provisioning repeated: err=%v reads=%d calls=%d", err, reads, provider.calls)
			}
			if provider.withdrawals != 0 || (tt.conflict && patches != 2) {
				t.Fatalf("post-provider read failure attempted suspension or skipped status retry: withdrawals=%d patches=%d",
					provider.withdrawals, patches)
			}
			assertPostProviderRetryDelay(t, r, request)
			// A denied status patch can retain old readiness; the error remains visible.
			assertHTTPGatewayReadiness(t, c, gateway, tt.patchErr != nil)
			assertPostProviderErrors(t, err, nil, tt.patchErr, false)
			if errors.Is(err, denied) {
				t.Fatalf("post-provider read failure attempted enforcement: %v", err)
			}
		})
	}
}

func assertPostProviderRetryDelay(t *testing.T, r *Reconciler, request ctrl.Request) {
	t.Helper()
	want := 30 * time.Second
	for i := 0; i < 3; i++ {
		r.retryLimiter.When(request)
	}
	if got := r.retryLimiter.When(request); got != want {
		t.Fatalf("post-provider retry delay=%s, want %s", got, want)
	}
}

func assertPostProviderErrors(t *testing.T, err, suspensionErr, patchErr error, generationChanged bool) {
	t.Helper()
	if (suspensionErr != nil && !errors.Is(err, suspensionErr)) || (patchErr != nil && !errors.Is(err, patchErr)) ||
		(generationChanged && !errors.Is(err, errProvisioningIntentChanged)) {
		t.Fatalf("post-provider failure hid enforcement/ownership/status error: %v", err)
	}
}

func TestPostProviderPolicyChangeSuspendsOwnedHTTPS(t *testing.T) {
	denied, patchDenied := errors.New("suspension denied"), errors.New("status patch denied")
	for _, tt := range []struct {
		name                            string
		update, conflict, denied        bool
		loseFinalizer, changeGeneration bool
		patchErr                        error
	}{
		{name: "deleted policy"},
		{name: "updated policy", update: true},
		{name: "status conflict", conflict: true},
		{name: "status patch denied", patchErr: patchDenied},
		{name: "finalizer lost", loseFinalizer: true},
		{name: "different Gateway generation", changeGeneration: true},
		{name: "suspension denied", denied: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureGatewayProgress(t)
			ctx := context.Background()
			c, gateway, _, r, provider := tlsControllerFixture(t, 1)
			request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
			if _, err := r.Reconcile(ctx, request); err != nil {
				t.Fatal(err)
			}
			assertHTTPGatewayReadiness(t, c, gateway, true)
			logs.Reset()
			beforeSuspension := graphMetricSamples(t, testProtectionSuspensionOperation, "")
			changed, patches := false, 0
			r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					_, policies := list.(*gatewayv1.BackendTLSPolicyList)
					// Mutate only the first policy read after the provider has returned.
					if policies && provider.calls == 2 && !changed {
						changed = true
						policy := hubTLSBackendPolicy("store", "api")
						if err := cl.Get(ctx, client.ObjectKeyFromObject(policy), policy); err != nil {
							t.Fatal(err)
						}
						if tt.update {
							policy.Spec.Validation.Hostname, policy.Generation = renewedTLSHostname, policy.Generation+1
							if err := cl.Update(ctx, policy); err != nil {
								t.Fatal(err)
							}
						} else if err := cl.Delete(ctx, policy); err != nil {
							t.Fatal(err)
						}
						loseTLSCleanupOwnership(t, c, gateway, tt.loseFinalizer, tt.changeGeneration)
						if tt.denied {
							provider.err = denied
						}
					}
					return cl.List(ctx, list, opts...)
				},
			})
			r.Client = postProviderStatusClient(t, c, provider, tt.conflict, tt.patchErr, &patches)
			_, err := r.Reconcile(ctx, request)
			if !tt.changeGeneration && !errors.Is(err, errProvisioningIntentChanged) {
				t.Fatalf("observed HTTPS revocation was not surfaced: %v", err)
			}
			if tt.changeGeneration && err != nil {
				t.Fatalf("unrelated generation was treated as the staged intent: %v", err)
			}
			wantWithdrawals := 1
			if tt.loseFinalizer || tt.changeGeneration {
				wantWithdrawals = 0
			}
			if !changed || provider.calls != 2 || provider.withdrawals != wantWithdrawals {
				t.Fatalf("revocation skipped isolation or ownership checks: changed=%t calls=%d withdrawals=%d/%d",
					changed, provider.calls, provider.withdrawals, wantWithdrawals)
			}
			if wantWithdrawals != 0 && provider.owner.ResourceGroup != testGatewayGroup {
				t.Fatalf("withdrawal resource group = %q, want recorded group %q", provider.owner.ResourceGroup, testGatewayGroup)
			}
			if got := strings.Count(logs.String(), "AFD safety suspension progress"); got != wantWithdrawals {
				t.Fatalf("safety suspension logging missed or duplicated an authorized attempt: got=%d want=%d\n%s", got, wantWithdrawals, logs)
			}
			assertGraphMetricDelta(t, beforeSuspension, graphMetricSamples(t, testProtectionSuspensionOperation, ""), float64(wantWithdrawals))
			if tt.conflict && patches != 2 {
				t.Fatalf("status conflict did not exercise a retry: patches=%d", patches)
			}
			assertHTTPGatewayReadiness(t, c, gateway, tt.patchErr != nil)
			assertPostProviderErrors(t, err, provider.err, tt.patchErr, false)
		})
	}
}

func TestChangedTLSRequiresSuccessfulCurrentIntentReads(t *testing.T) {
	for _, dependency := range []string{"hub", "Gateway", "GatewayClass", "policies", "exports", "recovered intent"} {
		t.Run(dependency, func(t *testing.T) {
			ctx := context.Background()
			c, gateway, _, r, provider := tlsControllerFixture(t, 1)
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
				t.Fatal(err)
			}
			if dependency != "recovered intent" {
				if err := c.Delete(ctx, hubTLSBackendPolicy("store", "api")); err != nil {
					t.Fatal(err)
				}
			}
			failure := apierrors.NewTimeoutError("current withdrawal observation timed out", 1)
			r.APIReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
					_, hub := object.(*corev1.Namespace)
					_, gateway := object.(*gatewayv1.Gateway)
					_, class := object.(*gatewayv1.GatewayClass)
					if (dependency == "hub" && hub) || (dependency == "Gateway" && gateway) || (dependency == "GatewayClass" && class) {
						return failure
					}
					return cl.Get(ctx, key, object, opts...)
				},
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					_, policies := list.(*gatewayv1.BackendTLSPolicyList)
					_, exports := list.(*fleetnetv1alpha1.InternalServiceExportList)
					if (dependency == "policies" && policies) || (dependency == "exports" && exports) {
						return failure
					}
					return cl.List(ctx, list, opts...)
				},
			})
			staging, err := r.suspendChangedProtection(ctx, gateway, provider.model, errProvisioningIntentChanged)
			if staging != nil || provider.withdrawals != 0 || !errors.Is(err, errProvisioningIntentChanged) ||
				(dependency != "recovered intent" && !errors.Is(err, failure)) {
				t.Fatalf("changed intent bypassed current reads or recovery: staging=%+v err=%v withdrawals=%d", staging, err, provider.withdrawals)
			}
		})
	}
}

func TestMissingPostProviderModelPreservesUnrelatedResults(t *testing.T) {
	for _, scenario := range []string{"HTTP", "provider pending", "provider failed", "different UID", "different generation"} {
		t.Run(scenario, func(t *testing.T) {
			c, gateway, _, r, provider := tlsControllerFixture(t, 1)
			if scenario == "HTTP" {
				c, gateway, _, r, provider = httpControllerFixture(t)
			}
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
				t.Fatal(err)
			}
			assertHTTPGatewayReadiness(t, c, gateway, true)
			staging := &gatewayStaging{uid: gateway.UID, generation: gateway.Generation, model: provider.model,
				http: &provider.progress}
			switch scenario {
			case "provider pending":
				staging.http.State = "Pending"
			case "provider failed":
				staging.err = errors.New("provider failed")
			case "different UID":
				gateway.UID = replacementCase
			case "different generation":
				gateway.Generation++
			}
			before := gateway.DeepCopy()
			applied, err := r.applyHTTPPreviewStatus(context.Background(), gateway, nil, staging)
			if applied || err != nil || !reflect.DeepEqual(before.Status, gateway.Status) || provider.withdrawals != 0 {
				t.Fatalf("unrelated result changed behavior: applied=%t err=%v status=%+v withdrawals=%d",
					applied, err, gateway.Status, provider.withdrawals)
			}
		})
	}
}

func postProviderStatusClient(t *testing.T, c client.Client, provider *fakeHTTPProvisioner,
	conflict bool, patchErr error, patches *int) client.Client {
	t.Helper()
	return interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, cl client.Client, resource string, object client.Object,
			patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if resource != "status" {
				return cl.SubResource(resource).Patch(ctx, object, patch, opts...)
			}
			if _, target := object.(*gatewayv1.Gateway); !target {
				return cl.SubResource(resource).Patch(ctx, object, patch, opts...)
			}
			*patches++
			if provider.withdrawals != 0 {
				t.Fatal("external suspension ran inside the status retry")
			}
			if patchErr != nil {
				return patchErr
			}
			if conflict && *patches == 1 {
				return apierrors.NewConflict(schema.GroupResource{Resource: ownershipGatewayResource}, object.GetName(), errors.New("conflict"))
			}
			return cl.SubResource(resource).Patch(ctx, object, patch, opts...)
		},
	})
}

func loseTLSCleanupOwnership(t *testing.T, c client.Client, gateway *gatewayv1.Gateway, loseFinalizer, changeGeneration bool) {
	t.Helper()
	if !loseFinalizer && !changeGeneration {
		return
	}
	current := gateway.DeepCopy()
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(gateway), current); err != nil {
		t.Fatal(err)
	}
	if loseFinalizer {
		current.Finalizers = nil
	} else {
		current.Generation++
	}
	if err := c.Update(context.Background(), current); err != nil {
		t.Fatal(err)
	}
}

func TestTLSControllerRejectsFrontendClientValidation(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, provider := tlsControllerFixture(t, 2)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	assertHTTPGatewayReadiness(t, c, gateway, true)
	gateway.Spec.TLS = &gatewayv1.GatewayTLSConfig{Frontend: &gatewayv1.FrontendTLSConfig{
		Default: gatewayv1.TLSConfig{Validation: &gatewayv1.FrontendTLSValidation{
			CACertificateRefs: []gatewayv1.ObjectReference{{Group: "", Kind: "ConfigMap", Name: "client-ca"}},
		}},
	}}
	if err := c.Update(ctx, gateway); err != nil {
		t.Fatal(err)
	}
	calls := provider.calls
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	assertHTTPGatewayReadiness(t, c, gateway, false)
	accepted := meta.FindStatusCondition(gateway.Status.Listeners[0].Conditions, "Accepted")
	if accepted == nil || accepted.Status != metav1.ConditionFalse || !strings.Contains(accepted.Message, "spec.tls") {
		t.Fatalf("unsupported frontend client validation was not reported: %+v", accepted)
	}
	if provider.calls != calls || provider.withdrawals == 0 {
		t.Fatal("frontend client validation was silently discarded instead of withdrawing HTTPS")
	}
}

func TestTLSControllerAppliesHubPolicyUpdatesAndWithdrawsOnDeletion(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, provider := tlsControllerFixture(t, 2)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	var policy gatewayv1.BackendTLSPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: "store", Name: "api-tls"}, &policy); err != nil {
		t.Fatal(err)
	}
	policy.Spec.Validation.Hostname, policy.Generation = renewedTLSHostname, 2
	if err := c.Update(ctx, &policy); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	backend := provider.model.Routes[0].Rules[0].Backends[0]
	if backend.TLSHostname != renewedTLSHostname || backend.TLSProvenance != "operator-policy:2" {
		t.Fatalf("provider retained stale hub intent: %+v", backend)
	}
	if err := c.Delete(ctx, &policy); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	assertHTTPGatewayReadiness(t, c, gateway, false)
	if provider.withdrawals == 0 {
		t.Fatal("deleting the hub policy did not withdraw HTTPS")
	}
	var service fleetnetv1alpha1.ServiceImport
	if err := c.Get(ctx, client.ObjectKey{Namespace: "store", Name: "api"}, &service); err != nil || len(service.Status.Clusters) != 2 {
		t.Fatalf("TLS withdrawal changed baseline MCS membership: %+v %v", service.Status, err)
	}
}

func TestTLSControllerDoesNotAcceptMissingPolicyTarget(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, _ := tlsControllerFixture(t, 1)
	service := &fleetnetv1alpha1.ServiceImport{ObjectMeta: metav1.ObjectMeta{Namespace: "store", Name: "api"}}
	if err := c.Delete(ctx, service); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileTLSPolicies(ctx, gateway); err != nil {
		t.Fatal(err)
	}
	var policy gatewayv1.BackendTLSPolicy
	if err := c.Get(ctx, client.ObjectKey{Namespace: "store", Name: "api-tls"}, &policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Status.Ancestors) != 1 {
		t.Fatalf("missing policy target diagnostics: %+v", policy.Status)
	}
	accepted := meta.FindStatusCondition(policy.Status.Ancestors[0].Conditions, "Accepted")
	if accepted == nil || accepted.Status != metav1.ConditionFalse || accepted.Reason != tlsPolicyTargetNotFound {
		t.Fatalf("nonexistent target was accepted: %+v", accepted)
	}
}

func TestTLSControllerRejectsCompetingOperatorPoliciesWithoutMutatingSpecs(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, provider := tlsControllerFixture(t, 1)
	foreign := hubTLSBackendPolicy("store", "api")
	foreign.Name, foreign.UID, foreign.Generation = "competing", "competing", 1
	if err := c.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}); err != nil {
		t.Fatal(err)
	}
	if provider.calls != 0 {
		t.Fatal("competing hub policies authorized traffic")
	}
	var current gatewayv1.BackendTLSPolicy
	if err := c.Get(ctx, client.ObjectKeyFromObject(foreign), &current); err != nil {
		t.Fatal(err)
	}
	if len(current.OwnerReferences) != 0 || !reflect.DeepEqual(current.Spec, foreign.Spec) {
		t.Fatal("foreign policy was mutated")
	}
	if len(current.Status.Ancestors) != 1 {
		t.Fatalf("competing policy lacks Gateway diagnostics: %+v", current.Status)
	}
	accepted := meta.FindStatusCondition(current.Status.Ancestors[0].Conditions, "Accepted")
	if accepted == nil || accepted.Status != metav1.ConditionFalse || accepted.Reason != "Conflicted" {
		t.Fatalf("competing policy not reported as conflicted: %+v", accepted)
	}
}
