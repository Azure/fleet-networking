/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"go.goms.io/fleet-networking/pkg/annotations"
)

func TestInvalidGroupCannotReachProvider(t *testing.T) {
	for _, group := range []string{"", "/subscriptions/sub/resourceGroups/rg"} {
		c, g, _, _ := gatewayFixture(t, 1)
		addObservationHub(t, c)
		ctx := context.Background()
		if group == "" {
			delete(g.Annotations, annotations.AFDResourceGroupAnnotation)
		} else {
			g.Annotations[annotations.AFDResourceGroupAnnotation] = group
		}
		if err := c.Update(ctx, g); err != nil {
			t.Fatal(err)
		}
		stager := &fakeGraphStager{}
		r := &Reconciler{Client: c, APIReader: c, SubscriptionID: "sub", GraphStager: stager, ProfileCleanup: &fakeProfileCleaner{}}
		key := client.ObjectKeyFromObject(g)
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, key, g); err != nil {
			t.Fatal(err)
		}
		accepted := meta.FindStatusCondition(g.Status.Conditions, string(gatewayv1.GatewayConditionAccepted))
		if accepted == nil || accepted.Reason != "InvalidParameters" || !strings.Contains(accepted.Message, annotations.AFDResourceGroupAnnotation) ||
			stager.calls != 0 || stager.suspensions != 0 || meta.FindStatusCondition(g.Status.Conditions, scopeCondition) != nil {
			t.Fatalf("group=%q status=%v provider=%v", group, g.Status, stager)
		}
	}
}

func TestResumeBindingAfterFinalizerWriteFailed(t *testing.T) {
	ctx := context.Background()
	c, gw, _, _ := gatewayFixture(t, 1)
	addObservationHub(t, c)
	group := gw.Annotations[annotations.AFDResourceGroupAnnotation]
	failure := errors.New("metadata write unavailable")
	stager := &fakeGraphStager{}
	r := Reconciler{APIReader: c, SubscriptionID: "sub", GraphStager: stager, ProfileCleanup: &fakeProfileCleaner{}}
	r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
			return failure
		},
	})
	if _, err := r.stageGraph(ctx, gw); !errors.Is(err, failure) || stager.calls != 0 {
		t.Fatalf("provisioned without cleanup finalizer: calls=%d err=%v", stager.calls, err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(gw), gw); err != nil {
		t.Fatal(err)
	}
	if binding, err := recordedScope(gw); err != nil || binding.Owner.ResourceGroup != group || len(gw.Finalizers) != 0 {
		t.Fatalf("missing durable binding after interruption: binding=%v finalizers=%v err=%v", binding, gw.Finalizers, err)
	}
	restarted := Reconciler{Client: c, APIReader: c, SubscriptionID: r.SubscriptionID, GraphStager: stager, ProfileCleanup: r.ProfileCleanup}
	gw.Annotations[annotations.AFDResourceGroupAnnotation] = replacementCase
	if err := c.Update(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.stageGraph(ctx, gw); err != nil || stager.calls != 0 {
		t.Fatalf("replacement received writes: calls=%d err=%v", stager.calls, err)
	}
	gw.Annotations[annotations.AFDResourceGroupAnnotation] = group
	if err := c.Update(ctx, gw); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.stageGraph(ctx, gw); err != nil || stager.calls != 1 || stager.owner.ResourceGroup != group {
		t.Fatalf("failed to resume original scope: owner=%v calls=%d err=%v", stager.owner, stager.calls, err)
	}
}

func TestCompetingScopeBindings(t *testing.T) {
	const winningGroup = "winner"
	ctx := context.Background()
	c, gw, _, _ := gatewayFixture(t, 1)
	addObservationHub(t, c)
	r := Reconciler{Client: c, APIReader: c, SubscriptionID: "configured-subscription"}
	original := ownershipModel(t, c, gw)
	// Interleave a second reconcile after the first has read intent but before
	// its conditional status write. Annotation edits need not bump generation.
	stale := r
	stale.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, cl client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			current := gw.DeepCopy()
			current.Annotations[annotations.AFDResourceGroupAnnotation] = winningGroup
			if err := c.Update(ctx, current); err != nil {
				t.Fatal(err)
			}
			owner, err := r.prepareProvisioning(ctx, current, ownershipModel(t, c, current))
			if err != nil || owner.ResourceGroup != winningGroup {
				t.Fatalf("competing reconcile: owner=%v err=%v", owner, err)
			}
			return cl.SubResource(sub).Patch(ctx, obj, patch, opts...)
		},
	})
	if _, err := stale.prepareProvisioning(ctx, gw, original); !errors.Is(err, errProvisioningIntentChanged) {
		t.Fatalf("stale reconcile did not lose the lock: %v", err)
	}
	for _, drift := range []string{replacementCase, ""} {
		current := &gatewayv1.Gateway{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(gw), current); err != nil {
			t.Fatal(err)
		}
		if drift == "" {
			delete(current.Annotations, annotations.AFDResourceGroupAnnotation)
		} else {
			current.Annotations[annotations.AFDResourceGroupAnnotation] = drift
		}
		current.Annotations[annotations.AFDSKUAnnotation] = "invalid"
		if err := c.Update(ctx, current); err != nil {
			t.Fatal(err)
		}
		var class gatewayv1.GatewayClass
		if err := c.Get(ctx, client.ObjectKey{Name: string(current.Spec.GatewayClassName)}, &class); err != nil {
			t.Fatal(err)
		}
		model, err := r.resolve(ctx, current, &class)
		accepted := meta.FindStatusCondition(current.Status.Conditions, string(gatewayv1.GatewayConditionAccepted))
		if err != nil || model != nil || accepted == nil || accepted.Reason != "InvalidParameters" || !strings.Contains(accepted.Message, winningGroup) {
			t.Fatalf("drift %q: model=%v accepted=%v err=%v", drift, model, accepted, err)
		}
	}
	if err := c.Delete(ctx, gw); err != nil {
		t.Fatal(err)
	}
	cleaner := &fakeProfileCleaner{}
	restarted := Reconciler{Client: c, APIReader: c, SubscriptionID: r.SubscriptionID, ProfileCleanup: cleaner}
	current := &gatewayv1.Gateway{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(gw), current); err != nil {
		t.Fatal(err)
	}
	reconfigured := restarted
	reconfigured.SubscriptionID = "another-subscription"
	if _, err := reconfigured.finalize(ctx, current); err == nil || len(cleaner.owners) != 0 {
		t.Fatalf("subscription change redirected cleanup: owners=%v err=%v", cleaner.owners, err)
	}
	if _, err := restarted.finalize(ctx, current); err != nil || len(cleaner.owners) != 1 || cleaner.owners[0].ResourceGroup != winningGroup {
		t.Fatalf("cleanup after restart: owners=%v err=%v", cleaner.owners, err)
	}
}
