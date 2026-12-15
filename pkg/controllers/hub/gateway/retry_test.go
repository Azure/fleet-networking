/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/providers/azure/frontdoor"
)

func TestGatewayRetriesRequireFreshIsolation(t *testing.T) {
	for _, tt := range []struct {
		name       string
		state      frontdoor.EndpointSuspensionState
		suspendErr error
		provider   bool
		delays     []time.Duration
	}{
		{name: "disabled", state: frontdoor.EndpointSuspended,
			delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}},
		{name: "absent", state: frontdoor.EndpointAbsent,
			delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}},
		{name: "disable pending", state: frontdoor.EndpointSuspensionPending,
			delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second}},
		{name: "unknown", delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second}},
		{name: "failed disable", state: frontdoor.EndpointSuspended, suspendErr: errors.New("ARM unavailable"),
			delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second}},
		{name: "provider observed disabled", state: frontdoor.EndpointSuspended, provider: true,
			delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}},
		{name: "provider observed absent", state: frontdoor.EndpointAbsent, provider: true,
			delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second}},
		{name: "provider disable pending", state: frontdoor.EndpointSuspensionPending, provider: true,
			delays: []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 30 * time.Second, 30 * time.Second}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			c, gateway, _, r, provider := tlsControllerFixture(t, 1)
			request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
			if _, err := r.Reconcile(ctx, request); err != nil {
				t.Fatal(err)
			}
			r.retryLimiter = newGatewayRetryLimiter()
			failure := errors.New("status publication unavailable")
			provider.suspension.State, provider.err = tt.state, tt.suspendErr
			if tt.provider {
				provider.progress = frontdoor.HTTPPreviewProvisioningResult{
					State: frontdoor.HTTPPreviewSuspending, Suspension: provider.suspension,
				}
				provider.err = failure
			} else {
				// Confirmed revocation authorizes withdrawal; status failure keeps error retries active.
				if err := c.Delete(ctx, hubTLSBackendPolicy("store", "api")); err != nil {
					t.Fatal(err)
				}
				r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
					SubResourcePatch: func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
						return failure
					},
				})
			}
			for i, want := range tt.delays {
				result, err := r.Reconcile(ctx, request)
				wantWithdrawals := i + 1
				if tt.provider {
					wantWithdrawals = 0
				}
				if !errors.Is(err, failure) || (tt.suspendErr != nil && !errors.Is(err, tt.suspendErr)) ||
					result.RequeueAfter != 0 || provider.withdrawals != wantWithdrawals {
					t.Fatalf("retry %d hid errors, bypassed the error queue, or postponed suspension: result=%+v err=%v withdrawals=%d",
						i, result, err, provider.withdrawals)
				}
				if got := r.retryLimiter.When(request); got != want {
					t.Fatalf("retry %d delay=%s, want %s", i, got, want)
				}
			}
			assertHTTPGatewayReadiness(t, c, gateway, !tt.provider)

			// Old disabled evidence must not survive failure to read the Gateway itself.
			r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return failure
				},
			})
			if _, err := r.Reconcile(ctx, request); !errors.Is(err, failure) {
				t.Fatalf("read failure lost: %v", err)
			}
			if got := r.retryLimiter.When(request); got > 30*time.Second {
				t.Fatalf("unverified Gateway retained long recovery delay: %s", got)
			}
		})
	}
}

func TestGatewayIsolatedRetryCapAndReset(t *testing.T) {
	cause := errors.New("outage")
	limiter := newGatewayRetryLimiter()
	request := ctrl.Request{}
	limiter.observe(request, true, cause)
	want := 5 * time.Second
	for i := 0; i < 100; i++ {
		if got := limiter.When(request); got != want {
			t.Fatalf("recovery retry %d delay=%s, want %s", i, got, want)
		}
		want = min(2*want, 30*time.Minute)
	}
	if limiter.NumRequeues(request) != 100 {
		t.Fatal("capped recovery stopped counting/scheduling retries")
	}
	limiter.observe(request, false, cause)
	if got := limiter.When(request); got != 5*time.Second {
		t.Fatalf("loss of isolation did not restart short backoff: %s", got)
	}
	limiter.observe(request, true, cause)
	if got := limiter.When(request); got != 5*time.Second {
		t.Fatalf("new isolation reused an earlier recovery streak: %s", got)
	}
	limiter.observe(request, false, nil)
	if limiter.NumRequeues(request) != 0 {
		t.Fatal("success did not forget retries")
	}
	limiter.observe(request, true, cause)
	if got := limiter.When(request); got != 5*time.Second {
		t.Fatalf("new outage did not start at initial delay: %s", got)
	}
	limiter.Forget(request)
	if limiter.NumRequeues(request) != 0 {
		t.Fatal("queue Forget retained retries")
	}
}

func TestGatewayWatchInterruptsLongRecoveryBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, gateway, _, r, provider := tlsControllerFixture(t, 1)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	if _, err := r.Reconcile(ctx, request); err != nil {
		cancel()
		t.Fatal(err)
	}
	r.retryLimiter = newGatewayRetryLimiter()
	failure := errors.New("provider outage after observed isolation")
	provider.progress = frontdoor.HTTPPreviewProvisioningResult{
		State:      frontdoor.HTTPPreviewSuspending,
		Suspension: frontdoor.EndpointSuspensionResult{State: frontdoor.EndpointSuspended},
	}
	provider.err = failure
	provider.suspension.State = frontdoor.EndpointSuspended
	r.retryLimiter.observe(request, true, failure)
	for i := 0; i < 20; i++ {
		r.retryLimiter.When(request)
	}
	scheduled := make(chan time.Duration, 2)
	observed := make(chan error, 2)
	events := make(chan event.GenericEvent, 2)
	worker, err := controller.NewUnmanaged("gateway-retry-test", controller.Options{
		SkipNameValidation: ptr.To(true),
		RateLimiter:        recordingGatewayRetryLimiter{TypedRateLimiter: r.retryLimiter, scheduled: scheduled},
		Reconciler: reconcile.Func(func(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
			result, err := r.Reconcile(ctx, req)
			observed <- err
			return result, err
		}),
	})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := worker.Watch(source.Channel(events, &handler.EnqueueRequestForObject{})); err != nil {
		cancel()
		t.Fatal(err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- worker.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Errorf("controller shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("controller did not stop after cancellation")
		}
	})
	events <- event.GenericEvent{Object: gateway}
	select {
	case err := <-observed:
		if !errors.Is(err, failure) {
			t.Fatalf("controller lost reconcile error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("initial watch event was not reconciled")
	}
	select {
	case delay := <-scheduled:
		if delay != 30*time.Minute {
			t.Fatalf("controller scheduled %s, want capped recovery retry", delay)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("error was not scheduled through the configured rate limiter")
	}
	provider.err = nil
	provider.progress = frontdoor.HTTPPreviewProvisioningResult{
		State: frontdoor.HTTPPreviewProgrammed, EndpointHostName: "verified.azurefd.net",
	}
	events <- event.GenericEvent{Object: gateway}
	select {
	case err := <-observed:
		if err != nil {
			t.Fatalf("recovery watch failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch event waited behind the 30-minute retry")
	}
	if r.retryLimiter.NumRequeues(request) != 0 {
		t.Fatal("watch-driven successful reconciliation did not reset backoff")
	}
}

func TestGatewayReadFailuresRetryIndefinitelyWithoutWithdrawal(t *testing.T) {
	ctx := context.Background()
	c, gateway, _, r, provider := tlsControllerFixture(t, 1)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gateway)}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	r.retryLimiter = newGatewayRetryLimiter()
	failure := errors.New("backend inventory outage")
	r.APIReader = failingBackendInventory(c, failure)
	want := 5 * time.Second
	for i := 0; i < 100; i++ {
		result, err := r.Reconcile(ctx, request)
		if !errors.Is(err, failure) || result.RequeueAfter != 0 || provider.calls != 1 || provider.withdrawals != 0 {
			t.Fatalf("read retry %d hid the error or mutated AFD: result=%+v err=%v provider=%+v", i, result, err, provider)
		}
		if got := r.retryLimiter.When(request); got != want {
			t.Fatalf("read retry %d delay=%s, want %s", i, got, want)
		}
		want = min(2*want, 30*time.Second)
	}
	assertHTTPGatewayReadiness(t, c, gateway, false)
}

type recordingGatewayRetryLimiter struct {
	workqueue.TypedRateLimiter[reconcile.Request]
	scheduled chan<- time.Duration
}

func (l recordingGatewayRetryLimiter) When(request reconcile.Request) time.Duration {
	delay := l.TypedRateLimiter.When(request)
	l.scheduled <- delay
	return delay
}

func failingBackendInventory(c client.Client, failure error) client.Reader {
	return interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*fleetnetv1alpha1.InternalServiceExportList); ok {
				return failure
			}
			return cl.List(ctx, list, opts...)
		},
	})
}
