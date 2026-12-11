/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gatewayresolver

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/common/origintls"
)

func tlsBackendFixture() backendFixture {
	f := newBackendFixture()
	f.service.UID = "service-import-uid"
	f.service.Status.Ports[0].AppProtocol = ptr.To("https")
	for i := range f.exports {
		f.exports[i].Spec.Ports = append([]fleetnetv1alpha1.ServicePort(nil), f.service.Status.Ports...)
	}
	return f
}

func TestHubTLSPolicyAuthorizesBackendWithoutMemberTLSMetadata(t *testing.T) {
	for _, tt := range []struct {
		name, reason string
		change       func(*gatewayv1.BackendTLSPolicy)
		missing      bool
		duplicate    bool
	}{
		{name: "operator policy"},
		{name: "missing", missing: true, reason: "TLSPolicyNotFound"},
		{name: "duplicate", duplicate: true, reason: "ConflictingTLSPolicies"},
		{name: "wrong target", change: func(p *gatewayv1.BackendTLSPolicy) { p.Spec.TargetRefs[0].Kind = "Service" }, reason: "TLSPolicyNotFound"},
		{name: "wrong namespace", change: func(p *gatewayv1.BackendTLSPolicy) { p.Namespace = "other" }, reason: "TLSPolicyNotFound"},
		{name: "section", change: func(p *gatewayv1.BackendTLSPolicy) {
			p.Spec.TargetRefs[0].SectionName = ptr.To(gatewayv1.SectionName("https"))
		}, reason: "InvalidTLSPolicy"},
		{name: "wildcard hostname", change: func(p *gatewayv1.BackendTLSPolicy) { p.Spec.Validation.Hostname = "*.example.com" }, reason: "InvalidTLSPolicy"},
		{name: "missing trust", change: func(p *gatewayv1.BackendTLSPolicy) { p.Spec.Validation.WellKnownCACertificates = nil }, reason: "InvalidTLSPolicy"},
		{name: "missing UID", change: func(p *gatewayv1.BackendTLSPolicy) { p.UID = "" }, reason: "InvalidTLSPolicy"},
		{name: "missing generation", change: func(p *gatewayv1.BackendTLSPolicy) { p.Generation = 0 }, reason: "InvalidTLSPolicy"},
		{name: "deleting", change: func(p *gatewayv1.BackendTLSPolicy) {
			now := metav1.Now()
			p.DeletionTimestamp, p.Finalizers = &now, []string{"test"}
		}, reason: "InvalidTLSPolicy"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := tlsBackendFixture()
			policy := &gatewayv1.BackendTLSPolicy{
				ObjectMeta: metav1.ObjectMeta{Namespace: "store", Name: "operator-tls", UID: "hub-policy", Generation: 1},
				Spec: gatewayv1.BackendTLSPolicySpec{
					TargetRefs: []gatewayv1.LocalPolicyTargetReferenceWithSectionName{{LocalPolicyTargetReference: gatewayv1.LocalPolicyTargetReference{
						Group: gatewayv1.Group(fleetnetv1alpha1.GroupVersion.Group), Kind: "ServiceImport", Name: "api"}}},
					Validation: gatewayv1.BackendTLSPolicyValidation{Hostname: "origin.example.com",
						WellKnownCACertificates: ptr.To(gatewayv1.WellKnownCACertificatesSystem)},
				},
			}
			if tt.change != nil {
				tt.change(policy)
			}
			scheme := runtime.NewScheme()
			for _, install := range []func(*runtime.Scheme) error{corev1.AddToScheme, fleetnetv1alpha1.AddToScheme, gatewayv1.Install} {
				if err := install(scheme); err != nil {
					t.Fatal(err)
				}
			}
			objects := []client.Object{f.service}
			for i := range f.exports {
				objects = append(objects, &f.exports[i], &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: f.exports[i].Namespace}})
			}
			if !tt.missing {
				objects = append(objects, policy)
			}
			if tt.duplicate {
				other := policy.DeepCopy()
				other.Name, other.UID = "competing", "competing"
				objects = append(objects, other)
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
			backend, err := ResolveBackendUnindexed(context.Background(), c, "store", f.ref, true)
			if tt.reason != "" {
				var resolution *ResolutionError
				if !errors.As(err, &resolution) || resolution.Reason != tt.reason || len(backend.Origins) != 0 {
					t.Fatalf("backend=%+v error=%v want %s", backend, err, tt.reason)
				}
			} else if err != nil || len(backend.Origins) != 2 || backend.TLSHostname != "origin.example.com" ||
				backend.TLSProvenance != "hub-policy:1" || backend.HealthProbe.Protocol != "HTTPS" {
				t.Fatalf("backend=%+v error=%v", backend, err)
			}
		})
	}
}

func TestHubTLSPolicyReadFailureIsNotAuthorization(t *testing.T) {
	readErr := errors.New("policy read forbidden")
	reader := interceptor.NewClient(resolverClient(t), interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return readErr
		},
	})
	policy, err := ResolveTLSPolicy(context.Background(), reader, "store", "api")
	if policy != nil || !errors.Is(err, readErr) {
		t.Fatalf("policy read failure became authorization: policy=%+v err=%v", policy, err)
	}
}

func TestTLSBackendPreservesPrivateOriginValidation(t *testing.T) {
	for _, tt := range []struct {
		name, reason string
		change       func(*backendFixture)
	}{
		{"missing inventory", "IncompleteInventory", func(f *backendFixture) { f.exports = f.exports[:1] }},
		{"unaggregated source", "IncompleteInventory", func(f *backendFixture) { f.service.Status.Clusters = f.service.Status.Clusters[:1] }},
		{"foreign source", "InvalidExport", func(f *backendFixture) { f.exports[0].Namespace = "not-a-member" }},
		{"explicit HTTPS required", "UnsupportedProtocol", func(f *backendFixture) { f.service.Status.Ports[0].AppProtocol = nil }},
		{"port mismatch", "InvalidExport", func(f *backendFixture) { f.exports[0].Spec.Ports[0].TargetPort.IntVal++ }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := tlsBackendFixture()
			tt.change(&f)
			_, err := Resolve("store", f.ref, f.service, f.exports, true)
			var resolution *ResolutionError
			if !errors.As(err, &resolution) || resolution.Reason != tt.reason {
				t.Fatalf("error=%v want %s", err, tt.reason)
			}
		})
	}
}

func TestHTTPSListenerRequiresExplicitBothHopCapability(t *testing.T) {
	valid := gatewayv1.Listener{Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443,
		TLS: &gatewayv1.ListenerTLSConfig{Mode: ptr.To(gatewayv1.TLSModeTerminate),
			Options: map[gatewayv1.AnnotationKey]gatewayv1.AnnotationValue{gatewayv1.AnnotationKey(origintls.DefaultCertificateOption): "true"}}}
	if err := ValidateListener(valid, gatewayv1.GatewaySpec{Listeners: []gatewayv1.Listener{valid}}); err == nil {
		t.Fatal("TLS enabled by default")
	}
	for _, change := range []func(*gatewayv1.Listener){
		func(l *gatewayv1.Listener) { l.TLS = nil },
		func(l *gatewayv1.Listener) { l.Port = 80 },
		func(l *gatewayv1.Listener) { l.Hostname = ptr.To(gatewayv1.Hostname("custom.example.com")) },
		func(l *gatewayv1.Listener) {
			l.TLS.Options[gatewayv1.AnnotationKey(origintls.DefaultCertificateOption)] = "false"
		},
		func(l *gatewayv1.Listener) { l.TLS.Mode = ptr.To(gatewayv1.TLSModePassthrough) },
		func(l *gatewayv1.Listener) { l.TLS.CertificateRefs = []gatewayv1.SecretObjectReference{{Name: "cert"}} },
	} {
		listener := *valid.DeepCopy()
		change(&listener)
		if err := ValidateListener(listener, gatewayv1.GatewaySpec{Listeners: []gatewayv1.Listener{listener}}, true); err == nil {
			t.Fatalf("unsupported listener accepted: %+v", listener)
		}
	}
	for _, tls := range []*gatewayv1.GatewayTLSConfig{
		{},
		{Frontend: &gatewayv1.FrontendTLSConfig{}},
		{Frontend: &gatewayv1.FrontendTLSConfig{Default: gatewayv1.TLSConfig{Validation: &gatewayv1.FrontendTLSValidation{
			CACertificateRefs: []gatewayv1.ObjectReference{{Group: "", Kind: "ConfigMap", Name: "client-ca"}},
		}}}},
		{Backend: &gatewayv1.GatewayBackendTLS{ClientCertificateRef: &gatewayv1.SecretObjectReference{Name: "client-cert"}}},
	} {
		if err := ValidateListener(valid, gatewayv1.GatewaySpec{Listeners: []gatewayv1.Listener{valid}, TLS: tls}, true); err == nil {
			t.Fatalf("unsupported Gateway TLS accepted: %+v", tls)
		}
	}
	if err := ValidateListener(valid, gatewayv1.GatewaySpec{Listeners: []gatewayv1.Listener{valid}}, true); err != nil {
		t.Fatal(err)
	}
}
