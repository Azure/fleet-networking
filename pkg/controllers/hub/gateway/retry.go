/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package gateway

import (
	"sync"
	"time"

	"k8s.io/client-go/util/workqueue"
	"k8s.io/klog/v2"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"go.goms.io/fleet-networking/pkg/providers/azure/frontdoor"
)

// Only fresh isolation evidence permits long recovery waits; a submitted disable
// or an earlier reconciliation's disabled endpoint is not sufficient.
type gatewayRetryLimiter struct {
	mu          sync.Mutex
	isolated    map[reconcile.Request]bool
	unconfirmed workqueue.TypedRateLimiter[reconcile.Request]
	recovery    workqueue.TypedRateLimiter[reconcile.Request]
}

func newGatewayRetryLimiter() *gatewayRetryLimiter {
	// These caps limit each delay, never the number of attempts or outage duration.
	return &gatewayRetryLimiter{
		isolated:    make(map[reconcile.Request]bool),
		unconfirmed: workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](5*time.Second, 30*time.Second),
		recovery:    workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](5*time.Second, 30*time.Minute),
	}
}

func (l *gatewayRetryLimiter) observe(request reconcile.Request, isolated bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err == nil || l.isolated[request] != isolated {
		l.forget(request)
	}
	if err != nil && isolated {
		l.isolated[request] = true
	}
}

func (l *gatewayRetryLimiter) When(request reconcile.Request) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	limiter := l.unconfirmed
	if l.isolated[request] {
		limiter = l.recovery
	}
	delay := limiter.When(request)
	klog.V(2).InfoS("Scheduling Gateway error retry", "gateway", klog.KRef(request.Namespace, request.Name),
		"isolationObserved", l.isolated[request], "retryAfter", delay)
	return delay
}

func (l *gatewayRetryLimiter) NumRequeues(request reconcile.Request) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.isolated[request] {
		return l.recovery.NumRequeues(request)
	}
	return l.unconfirmed.NumRequeues(request)
}

func (l *gatewayRetryLimiter) Forget(request reconcile.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forget(request)
}

func (l *gatewayRetryLimiter) forget(request reconcile.Request) {
	delete(l.isolated, request)
	l.unconfirmed.Forget(request)
	l.recovery.Forget(request)
}

func gatewayIsolationObserved(staging *gatewayStaging) bool {
	if staging == nil {
		return false
	}
	confirmed := func(result frontdoor.EndpointSuspensionResult) bool {
		return result.State == frontdoor.EndpointSuspended || result.State == frontdoor.EndpointAbsent
	}
	if staging.suspension != nil {
		return staging.err == nil && confirmed(*staging.suspension)
	}
	// Provider error results retain the freshly observed safety-suspension state.
	return staging.http != nil && confirmed(staging.http.Suspension)
}
