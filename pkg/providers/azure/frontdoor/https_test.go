/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package frontdoor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"
	"k8s.io/utils/ptr"

	"go.goms.io/fleet-networking/pkg/controllers/hub/gatewaymodel"
)

func httpsModel() gatewaymodel.GlobalGateway {
	model := backendModel()
	model.Listeners[0].Protocol, model.Listeners[0].Port, model.Listeners[0].DefaultCertificate = "HTTPS", 443, true
	backend := &model.Routes[0].Rules[0].Backends[0]
	backend.TLSHostname, backend.TargetUID, backend.TLSProvenance = "origin.example.com", "service-import-uid", "source-digest"
	backend.HealthProbe = gatewaymodel.HTTPSHealthProbe()
	return model
}

func httpsFixture(t *testing.T) (backendProvisioningFixture, armcdn.Route) {
	t.Helper()
	return httpsFixtureForModel(t, httpsModel())
}

func httpsFixtureForModel(t *testing.T, model gatewaymodel.GlobalGateway) (backendProvisioningFixture, armcdn.Route) {
	t.Helper()
	f, _ := routeFixture(t)
	snapshot := originSnapshot(t, model)
	f.snapshot.model, f.snapshot.origins, f.snapshot.first = snapshot.model, snapshot.origins, snapshot.first
	var err error
	f.graph, err = BuildHTTPPreviewRequests(f.snapshot.scope, f.snapshot.owner, f.snapshot.model)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := BuildHTTPPreviewRequests(f.snapshot.scope, f.snapshot.owner, f.snapshot.model)
	if err != nil {
		t.Fatal(err)
	}
	f.group.Properties.HealthProbeSettings = observed.Backends.OriginGroups[0].Parameters.Properties.HealthProbeSettings
	route := observed.Route
	route.ID, route.Name = ptr.To(f.graph.Roots.ProfileID+routeSuffix(f)), ptr.To(f.graph.RouteName)
	route.Properties.EndpointName = ptr.To(f.graph.Roots.EndpointName)
	route.Properties.ProvisioningState, route.Properties.DeploymentStatus = ptr.To(armcdn.AfdProvisioningStateSucceeded), ptr.To(armcdn.DeploymentStatusSucceeded)
	return f, route
}

func httpsReplacementFixture(t *testing.T, members int) (backendProvisioningFixture, armcdn.Route, []armcdn.AFDOrigin) {
	t.Helper()
	model := httpsModel()
	model.Routes[0].Rules[0].Backends[0].Origins = model.Routes[0].Rules[0].Backends[0].Origins[:members]
	f, route := httpsFixtureForModel(t, model)
	previous := httpsModel()
	previous.Routes[0].Rules[0].Backends[0].Origins = previous.Routes[0].Rules[0].Backends[0].Origins[:members]
	previous.Routes[0].Rules[0].Backends[0].TLSHostname = "previous.example.com"
	snapshot := originSnapshot(t, previous)
	retired := make([]armcdn.AFDOrigin, 0, len(snapshot.origins))
	for _, origin := range snapshot.origins {
		retired = append(retired, origin)
	}
	sort.Slice(retired, func(i, j int) bool { return *retired[i].ID < *retired[j].ID })
	return f, route, retired
}

func httpsInventoryWithOrigins(f backendProvisioningFixture, route armcdn.Route, origins []armcdn.AFDOrigin) []backendStep {
	steps := httpPreviewInventory(f, route)
	for i := range steps {
		if strings.HasSuffix(steps[i].suffix, "/origins") {
			steps[i].body = map[string]interface{}{inventoryValueField: origins}
		}
	}
	return steps
}

func TestHTTPSFullReplacementSuspendsThenStagesBeforePruning(t *testing.T) {
	for _, members := range []int{1, 2} {
		for _, enabled := range []bool{true, false} {
			t.Run(fmt.Sprintf("members=%d/enabled=%t", members, enabled), func(t *testing.T) {
				f, route, retired := httpsReplacementFixture(t, members)
				route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
				state := HTTPPreviewStaging
				if enabled {
					f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
					state = HTTPPreviewSuspending
				}
				steps := append(httpPreviewReads(f, route), httpsInventoryWithOrigins(f, route, retired)...)
				if enabled {
					steps = append(steps, suspendEndpointSteps(f)...)
				} else {
					steps = append(steps, f.roots()...)
					steps = append(steps, f.mutationSteps("origin create")...)
				}
				provider, calls := disabledGraphClient(t, f, steps, nil)
				got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
				if err != nil || got.State != state || got.EndpointHostName != "" || *calls != len(steps) {
					t.Fatalf("full replacement pruned before safe staging: %+v %v (%d/%d)", got, err, *calls, len(steps))
				}
				if enabled && got.Suspension.State != EndpointSuspensionPending {
					t.Fatalf("suspension submission reported as observed: %+v", got)
				}
				if !enabled && got.Staging.InventoryVerified {
					t.Fatal("replacement creation was reported as verified stale-origin absence")
				}
			})
		}
	}
}

func TestHTTPSReplacementRequiresStaleAbsenceBeforeReactivation(t *testing.T) {
	for _, members := range []int{1, 2} {
		for _, phase := range []string{"stale remains", "deletion pending", "stale absent"} {
			t.Run(fmt.Sprintf("members=%d/%s", members, phase), func(t *testing.T) {
				f, route, retired := httpsReplacementFixture(t, members)
				route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
				origins := make([]armcdn.AFDOrigin, 0, members+1)
				for i := 0; i < members; i++ {
					origins = append(origins, f.originRead(i).body.(armcdn.AFDOrigin))
				}
				if phase != "stale absent" {
					if phase == "deletion pending" {
						retired[0].Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateDeleting)
					}
					origins = append(origins, retired[0])
				}
				steps := append(httpPreviewReads(f, route), httpsInventoryWithOrigins(f, route, origins)...)
				state := HTTPPreviewPending
				switch phase {
				case "stale remains":
					suffix := "/originGroups/" + f.graph.Backends.OriginGroups[0].Name + "/origins/" + *retired[0].Name
					steps = append(steps, backendStep{method: http.MethodGet, suffix: suffix, status: http.StatusOK, body: retired[0]})
					steps = append(steps, f.roots()...)
					steps = append(steps, backendStep{method: http.MethodDelete, suffix: suffix, status: http.StatusNoContent})
				case "stale absent":
					steps = append(steps, enableEndpointStep(f))
					state = HTTPPreviewEndpointEnabling
				}
				// Every phase starts a fresh provider, as after a controller restart.
				provider, calls := disabledGraphClient(t, f, steps, nil)
				got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
				if err != nil || got.State != state || got.EndpointHostName != "" || *calls != len(steps) {
					t.Fatalf("replacement reactivated before verified absence: %+v %v (%d/%d)", got, err, *calls, len(steps))
				}
			})
		}
	}
}

func TestHTTPSReplacementCreationFailureRemainsSuspended(t *testing.T) {
	f, route, retired := httpsReplacementFixture(t, 1)
	route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
	steps := append(httpPreviewReads(f, route), httpsInventoryWithOrigins(f, route, retired)...)
	steps = append(steps, f.roots()...)
	staging := f.mutationSteps("origin create")
	staging[len(staging)-1].status = http.StatusForbidden
	steps = append(steps, staging...)
	steps = append(steps, f.roots()...)
	provider, calls := routeProvisioningClient(t, f, steps, nil)
	got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
	var responseErr *azcore.ResponseError
	if !errors.As(err, &responseErr) || responseErr.StatusCode != http.StatusForbidden ||
		got.State != HTTPPreviewSuspending || got.Suspension.State != EndpointSuspended ||
		got.EndpointHostName != "" || *calls != len(steps) {
		t.Fatalf("replacement failure hid enforcement/error state: %+v %v (%d/%d)", got, err, *calls, len(steps))
	}
}

func TestHTTPSRequestsEnforceIndependentTLSHops(t *testing.T) {
	model := httpsModel()
	scope, owner := ownershipFixture()
	graph, err := BuildHTTPPreviewRequests(scope, owner, model)
	if err != nil {
		t.Fatal(err)
	}
	props := requestProperties(t, graph.Route)
	requireJSON(t, props, "supportedProtocols", []string{"Https"})
	requireJSON(t, props, "forwardingProtocol", "HttpsOnly")
	requireJSON(t, props, "httpsRedirect", "Disabled")
	requireJSON(t, props, "linkToDefaultDomain", "Enabled")
	group := graph.Backends.OriginGroups[0]
	requireJSON(t, requestProperties(t, group.Parameters), "healthProbeSettings", map[string]any{
		"probeIntervalInSeconds": 30, "probePath": "/", "probeProtocol": "Https", "probeRequestType": "GET",
	})
	for _, origin := range group.Origins {
		props := requestProperties(t, origin.Parameters)
		requireJSON(t, props, "hostName", "origin.example.com")
		requireJSON(t, props, "httpsPort", 8080)
		requireJSON(t, props, "enforceCertificateNameCheck", true)
		if _, exists := props["httpPort"]; exists {
			t.Fatal("TLS request includes an HTTP origin port")
		}
		if _, exists := props["originHostHeader"]; exists {
			t.Fatal("Host override must be omitted, not empty")
		}
		if origin.Parameters.Properties.SharedPrivateLinkResource == nil {
			t.Fatal("TLS origin lost private target")
		}
	}
	for _, change := range []func(*gatewaymodel.GlobalGateway){
		func(m *gatewaymodel.GlobalGateway) {
			m.Listeners[0].Protocol = "HTTP"
			m.Listeners[0].Port = 80
			m.Listeners[0].DefaultCertificate = false
		},
		func(m *gatewaymodel.GlobalGateway) {
			b := &m.Routes[0].Rules[0].Backends[0]
			b.TLSHostname = ""
			b.TargetUID = ""
			b.TLSProvenance = ""
			b.HealthProbe = gatewaymodel.HTTPPreviewHealthProbe()
		},
		func(m *gatewaymodel.GlobalGateway) { m.Listeners[0].DefaultCertificate = false },
		func(m *gatewaymodel.GlobalGateway) { m.Routes[0].Rules[0].Backends[0].HealthProbe.Protocol = "HTTP" },
		func(m *gatewaymodel.GlobalGateway) {
			m.Routes[0].Rules[0].Backends[0].OriginHostHeader = "override.example.com"
		},
	} {
		model := httpsModel()
		change(&model)
		if got, err := BuildHTTPPreviewRequests(scope, owner, model); err == nil || !reflect.DeepEqual(got, HTTPPreviewRequests{}) {
			t.Fatalf("mixed/unsupported TLS graph accepted: %+v %v", got, err)
		}
	}
}

func TestHTTPSObservationChecksNamePortAndValidation(t *testing.T) {
	for _, change := range []func(*armcdn.AFDOrigin){
		func(o *armcdn.AFDOrigin) { o.Properties.HostName = ptr.To("different.example.com") },
		func(o *armcdn.AFDOrigin) { o.Properties.HTTPSPort = ptr.To[int32](8443) },
		func(o *armcdn.AFDOrigin) { o.Properties.EnforceCertificateNameCheck = ptr.To(false) },
		func(o *armcdn.AFDOrigin) { o.Properties.OriginHostHeader = ptr.To("stale.example.com") },
	} {
		snapshot := originSnapshot(t, httpsModel())
		origin := snapshot.origins[snapshot.first]
		change(&origin)
		snapshot.origins[snapshot.first] = origin
		observed, err := snapshot.observe()
		if err != nil || observed.OriginsConverged {
			t.Fatalf("TLS drift accepted: %+v %v", observed, err)
		}
	}
}

func TestHTTPSProviderReadbackAndWithdrawal(t *testing.T) {
	f, route := httpsFixture(t)
	f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
	route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
	steps := append(httpPreviewReads(f, route), httpPreviewInventory(f, route)...)
	provider, calls := disabledGraphClient(t, f, steps, nil)
	got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
	if err != nil || got.State != HTTPPreviewProgrammed || got.EndpointHostName == "" || *calls != len(steps) {
		t.Fatalf("HTTPS readback not programmed: %+v %v (%d/%d)", got, err, *calls, len(steps))
	}
	if err := verifyWithdrawalRoute(f.graph, route); err != nil {
		t.Fatalf("TLS route cannot be withdrawn: %v", err)
	}
}

func TestHTTPSIsolationPrunesBeforeAddingAndRequiresAbsence(t *testing.T) {
	f, route := httpsFixture(t)
	f.endpoint.Properties.EnabledState, route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled), ptr.To(armcdn.EnabledStateEnabled)
	inventory := httpPreviewInventory(f, route)
	stale := f.originRead(0).body.(armcdn.AFDOrigin)
	stale.Name = ptr.To(resourceName("fleet-origin", "excluded-source"))
	stale.ID = ptr.To(f.graph.Roots.ProfileID + "/originGroups/" + f.graph.Backends.OriginGroups[0].Name + "/origins/" + *stale.Name)
	at := len(f.roots()) + 3
	inventory[at].body.(map[string]interface{})[inventoryValueField] = []interface{}{f.originRead(1).body, stale}
	steps := append(httpPreviewReads(f, route), inventory...)
	suffix := "/originGroups/" + f.graph.Backends.OriginGroups[0].Name + "/origins/" + *stale.Name
	steps = append(steps, backendStep{method: http.MethodGet, suffix: suffix, status: http.StatusOK, body: stale})
	steps = append(steps, f.roots()...)
	steps = append(steps, backendStep{method: http.MethodDelete, suffix: suffix, status: http.StatusNoContent})
	provider, calls := disabledGraphClient(t, f, steps, nil)
	got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
	if err != nil || got.State != HTTPPreviewPending || got.EndpointHostName != "" || *calls != len(steps) {
		t.Fatalf("TLS isolation reported prematurely: %+v %v (%d/%d)", got, err, *calls, len(steps))
	}
}

func TestHTTPSReadTimeoutPreservesCancellationWithoutSuspension(t *testing.T) {
	for _, tt := range []struct {
		name          string
		callerTimeout time.Duration
		cancelCaller  bool
		wantErr       error
	}{
		{"graph deadline", time.Minute, false, context.DeadlineExceeded},
		{"caller cancellation", time.Minute, true, context.Canceled},
		{"caller deadline", 10 * time.Second, false, context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, _ := httpsFixture(t)
				f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
				steps := f.roots()[:1]
				ctx, cancel := context.WithTimeout(context.Background(), tt.callerTimeout)
				defer cancel()
				provider, calls := routeProvisioningClient(t, f, steps, func(n int) {
					if n == 1 {
						if tt.cancelCaller {
							cancel()
						} else {
							time.Sleep(31 * time.Second)
						}
					}
				})
				got, err := provider.ReconcileHTTPPreview(ctx, f.snapshot.owner, f.snapshot.model)
				if !errors.Is(err, tt.wantErr) || got.State == HTTPPreviewSuspending || got.EndpointHostName != "" ||
					got.Suspension.State != "" || *calls != len(steps) {
					t.Fatalf("incorrect timeout enforcement: %+v %v (%d/%d)", got, err, *calls, len(steps))
				}
				if tt.name == "graph deadline" && ctx.Err() != nil {
					t.Fatalf("graph timeout exhausted the caller budget: %v", ctx.Err())
				}
			})
		})
	}
}

func TestHTTPSARMReadFailuresRetryWithoutSuspension(t *testing.T) {
	for _, phase := range []string{"enabled", "disabled staging", "stale origin cleanup", "missing origin creation", "pending profile withdrawal"} {
		f, route := httpsFixture(t)
		f.endpoint.Properties.EnabledState, route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled), ptr.To(armcdn.EnabledStateEnabled)
		reads := append(httpPreviewReads(f, route), httpPreviewInventory(f, route)...)
		switch phase {
		case "disabled staging":
			f.endpoint.Properties.EnabledState, route.Properties.EnabledState = ptr.To(armcdn.EnabledStateDisabled), ptr.To(armcdn.EnabledStateDisabled)
			reads = append(httpPreviewReads(f, route), completeStagingSteps(f, route)...)
		case "stale origin cleanup":
			stale := retiredOrigin(t, f, "removed-member")
			origins := []armcdn.AFDOrigin{f.originRead(0).body.(armcdn.AFDOrigin), f.originRead(1).body.(armcdn.AFDOrigin), stale}
			reads = append(httpPreviewReads(f, route), httpsInventoryWithOrigins(f, route, origins)...)
			reads = append(reads, backendStep{method: http.MethodGet,
				suffix: "/originGroups/" + f.graph.Backends.OriginGroups[0].Name + "/origins/" + *stale.Name,
				status: http.StatusOK, body: stale})
			reads = append(reads, f.roots()...)
		case "missing origin creation":
			reads = append(httpPreviewReads(f, route), httpsInventoryWithOrigins(f, route, []armcdn.AFDOrigin{f.originRead(1).body.(armcdn.AFDOrigin)})...)
			reads = append(reads, f.roots()...)
			reads = append(reads, f.originRead(0))
		case "pending profile withdrawal":
			f.snapshot.profile.Properties.ProvisioningState = ptr.To(armcdn.ProfileProvisioningStateUpdating)
			reads = append(f.roots()[:1], f.roots()...)
		}
		for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusGatewayTimeout} {
			for i := range reads {
				t.Run(fmt.Sprintf("%s/status=%d/read=%d%s", phase, status, i, reads[i].suffix), func(t *testing.T) {
					// Any request after the failed read, including a fallback GET, fails the fixture.
					steps := append([]backendStep(nil), reads[:i+1]...)
					steps[i].status = status
					provider, calls := routeProvisioningClient(t, f, steps, nil)
					got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
					var responseErr *azcore.ResponseError
					if !errors.As(err, &responseErr) || responseErr.StatusCode != status ||
						got.State == HTTPPreviewSuspending || got.Suspension.State != "" ||
						got.EndpointHostName != "" || *calls != len(steps) {
						t.Fatalf("failed ARM read mutated traffic or hid its error: %+v %v (%d/%d)", got, err, *calls, len(steps))
					}
				})
			}
		}
	}
}

func TestHTTPSReadTransportFailureRetriesWithoutSuspension(t *testing.T) {
	f, _ := httpsFixture(t)
	failure := errors.New("ARM connection reset")
	options, _ := backendProvisioningOptions(t, f, nil, nil)
	requests := 0
	options.Transport = cleanupTransport(func(request *http.Request) (*http.Response, error) {
		requests++
		if request.Method != http.MethodGet {
			t.Fatalf("failed read triggered %s", request.Method)
		}
		return nil, failure
	})
	provider, err := NewRouteProvisioner(f.snapshot.scope, cleanupCredential{}, options)
	if err != nil {
		t.Fatal(err)
	}
	got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
	if !errors.Is(err, failure) || requests != 1 || got.State == HTTPPreviewSuspending || got.EndpointHostName != "" {
		t.Fatalf("transport failure hid its error or retried suspension: %+v %v requests=%d", got, err, requests)
	}
}

func TestHTTPSWriteFailureStillAttemptsSafetySuspension(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusGatewayTimeout} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, route := httpsFixture(t)
				f.endpoint.Properties.EnabledState, route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled), ptr.To(armcdn.EnabledStateEnabled)
				stale := retiredOrigin(t, f, "removed-member")
				origins := []armcdn.AFDOrigin{f.originRead(0).body.(armcdn.AFDOrigin), f.originRead(1).body.(armcdn.AFDOrigin), stale}
				steps := append(httpPreviewReads(f, route), httpsInventoryWithOrigins(f, route, origins)...)
				suffix := "/originGroups/" + f.graph.Backends.OriginGroups[0].Name + "/origins/" + *stale.Name
				steps = append(steps, backendStep{method: http.MethodGet, suffix: suffix, status: http.StatusOK, body: stale})
				steps = append(steps, f.roots()...)
				steps = append(steps, backendStep{method: http.MethodDelete, suffix: suffix, status: status})
				writeAt := len(steps)
				steps = append(steps, suspendEndpointSteps(f)...)
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				provider, calls := routeProvisioningClient(t, f, steps, func(n int) {
					if n == writeAt && status == http.StatusGatewayTimeout {
						// Only the graph budget expires; suspension must still honor the caller budget.
						time.Sleep(31 * time.Second)
					}
				})
				got, err := provider.ReconcileHTTPPreview(ctx, f.snapshot.owner, f.snapshot.model)
				if err == nil || got.State != HTTPPreviewSuspending || got.Suspension.State != EndpointSuspensionPending ||
					got.EndpointHostName != "" || *calls != len(steps) || ctx.Err() != nil {
					t.Fatalf("write failure bypassed bounded safety suspension: %+v %v (%d/%d) caller=%v", got, err, *calls, len(steps), ctx.Err())
				}
				if status == http.StatusGatewayTimeout && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("write deadline was lost: %v", err)
				}
				if status == http.StatusForbidden {
					var responseErr *azcore.ResponseError
					if !errors.As(err, &responseErr) || responseErr.StatusCode != status {
						t.Fatalf("write rejection was lost: %v", err)
					}
				}
			})
		})
	}
}

func TestPendingOriginInventorySuspendsOnlyEnabledHTTPS(t *testing.T) {
	for _, tt := range []struct {
		name            string
		secure, enabled bool
	}{
		{"enabled HTTPS", true, true},
		{"disabled HTTPS", true, false},
		{"enabled HTTP", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			model := backendModel()
			if tt.secure {
				model = httpsModel()
			}
			previous, _ := httpsFixtureForModel(t, model)
			backend := &model.Routes[0].Rules[0].Backends[0]
			if tt.secure {
				backend.ExcludedOrigins = []gatewaymodel.ExcludedOrigin{{Cluster: backend.Origins[1].Cluster, Reason: "PrivateOriginUnavailable"}}
			}
			backend.Origins = backend.Origins[:1]
			f, route := httpsFixtureForModel(t, model)
			route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
			if tt.enabled {
				f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
			}
			f.changeOrigin(0, func(origin *armcdn.AFDOrigin) {
				origin.Properties.ProvisioningState = ptr.To(armcdn.AfdProvisioningStateUpdating)
			})
			retained := f.originRead(0).body.(armcdn.AFDOrigin)
			origins := []armcdn.AFDOrigin{retained}
			for i := 0; i < 2; i++ {
				old := previous.originRead(i).body.(armcdn.AFDOrigin)
				if *old.Name != *retained.Name {
					origins = append(origins, old)
				}
			}
			inventory := httpsInventoryWithOrigins(f, route, origins)
			// Observation stops at the Updating origin before returning stale origins.
			inventory = inventory[:len(f.roots())+4]
			steps := append(httpPreviewReads(f, route), inventory...)
			if tt.secure && tt.enabled {
				steps = append(steps, suspendEndpointSteps(f)...)
			}
			provider, calls := routeProvisioningClient(t, f, steps, nil)
			got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
			state := HTTPPreviewPending
			if tt.secure && tt.enabled {
				state = HTTPPreviewSuspending
				if !errors.Is(err, errInventoryPending) || got.Suspension.State != EndpointSuspensionPending {
					t.Fatalf("pending HTTPS isolation did not attempt suspension: %+v %v", got, err)
				}
			} else if err != nil || !strings.Contains(got.Diagnostic, errInventoryPending.Error()) {
				t.Fatalf("safe staging or HTTP no longer remains asynchronous: %+v %v", got, err)
			}
			if got.State != state || got.EndpointHostName != "" || *calls != len(steps) {
				t.Fatalf("pending inventory changed readiness or write ordering: %+v %v (%d/%d)",
					got, err, *calls, len(steps))
			}
		})
	}
}

func TestPendingProfileChecksProtectionIsolation(t *testing.T) {
	for _, tt := range []struct {
		name        string
		secure      bool
		waf         bool
		profile     armcdn.ProfileProvisioningState
		endpoint    armcdn.EnabledState
		wantState   HTTPPreviewProvisioningState
		wantSuspend EndpointSuspensionState
	}{
		{"enabled HTTPS", true, false, armcdn.ProfileProvisioningStateUpdating, armcdn.EnabledStateEnabled, HTTPPreviewSuspending, EndpointSuspensionPending},
		{"disabled HTTPS", true, false, armcdn.ProfileProvisioningStateUpdating, armcdn.EnabledStateDisabled, HTTPPreviewPending, EndpointSuspended},
		{"fresh HTTPS profile", true, false, armcdn.ProfileProvisioningStateCreating, "", HTTPPreviewPending, EndpointAbsent},
		{"absent HTTPS profile", true, false, "", "", HTTPPreviewStaging, ""},
		{"enabled HTTP", false, false, armcdn.ProfileProvisioningStateUpdating, armcdn.EnabledStateEnabled, HTTPPreviewStaging, ""},
		{"enabled HTTP with WAF", false, true, armcdn.ProfileProvisioningStateUpdating, armcdn.EnabledStateEnabled, HTTPPreviewSuspending, EndpointSuspensionPending},
		{"disabled HTTP with WAF", false, true, armcdn.ProfileProvisioningStateUpdating, armcdn.EnabledStateDisabled, HTTPPreviewPending, EndpointSuspended},
		{"absent HTTP WAF profile", false, true, "", "", HTTPPreviewStaging, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			model := backendModel()
			if tt.secure {
				model = httpsModel()
				model.Routes[0].Rules[0].Backends[0].ExcludedOrigins = []gatewaymodel.ExcludedOrigin{
					{Cluster: "excluded-member", Reason: "PrivateOriginUnavailable"},
				}
			}
			if tt.waf {
				model.WAFPolicyID = testWAFPolicyID
			}
			f, _ := httpsFixtureForModel(t, model)
			f.snapshot.profile.Properties.ProvisioningState = ptr.To(tt.profile)
			if tt.profile == armcdn.ProfileProvisioningStateCreating {
				f.snapshot.profile.Properties.ResourceState = ptr.To(armcdn.ProfileResourceStateCreating)
			}
			f.endpoint.Properties.EnabledState = ptr.To(tt.endpoint)
			steps := []backendStep{f.roots()[0]}
			switch {
			case tt.profile == "":
				steps[0].status = http.StatusNotFound
				steps = append(steps, steps[0], backendStep{method: http.MethodPut,
					status: http.StatusAccepted, body: f.snapshot.profile, want: f.graph.Roots.Profile})
			case !tt.secure && !tt.waf:
				steps = append(steps, f.roots()[0])
			default:
				suspension := f.roots()
				if tt.endpoint == "" {
					suspension[1].status = http.StatusNotFound
				}
				if tt.endpoint == armcdn.EnabledStateEnabled {
					suspension = suspendEndpointSteps(f)
				}
				steps = append(steps, suspension...)
			}
			provider, calls := routeProvisioningClient(t, f, steps, nil)
			got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
			if err != nil || got.State != tt.wantState || got.Suspension.State != tt.wantSuspend ||
				got.EndpointHostName != "" || *calls != len(steps) {
				t.Fatalf("pending profile bypassed isolation or blocked safe provisioning: %+v %v (%d/%d)",
					got, err, *calls, len(steps))
			}
		})
	}
}

func TestBusyStaleOriginSuspendsOnlyEnabledHTTPS(t *testing.T) {
	for _, tt := range []struct {
		name            string
		secure, enabled bool
	}{
		{"enabled HTTPS", true, true},
		{"disabled HTTPS", true, false},
		{"enabled HTTP", false, true},
	} {
		for _, fresh := range []bool{false, true} {
			for _, busy := range []armcdn.AfdProvisioningState{
				armcdn.AfdProvisioningStateCreating, armcdn.AfdProvisioningStateUpdating, armcdn.AfdProvisioningStateDeleting,
			} {
				t.Run(fmt.Sprintf("%s/fresh=%t/%s", tt.name, fresh, busy), func(t *testing.T) {
					model := backendModel()
					if tt.secure {
						model = httpsModel()
						backend := &model.Routes[0].Rules[0].Backends[0]
						backend.ExcludedOrigins = []gatewaymodel.ExcludedOrigin{
							{Cluster: backend.Origins[0].Cluster + "-retired", Reason: "PrivateOriginUnavailable"},
						}
					}
					f, route := httpsFixtureForModel(t, model)
					route.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
					if tt.enabled {
						f.endpoint.Properties.EnabledState = ptr.To(armcdn.EnabledStateEnabled)
					}
					stale := retiredOrigin(t, f, "removed-member")
					actual := inventoryCopy(t, stale)
					actual.Properties.ProvisioningState = ptr.To(busy)
					if !fresh {
						stale = actual
					}
					origins := []armcdn.AFDOrigin{f.originRead(0).body.(armcdn.AFDOrigin), f.originRead(1).body.(armcdn.AFDOrigin), stale}
					steps := append(httpPreviewReads(f, route), httpsInventoryWithOrigins(f, route, origins)...)
					if fresh {
						suffix := "/originGroups/" + f.graph.Backends.OriginGroups[0].Name + "/origins/" + *stale.Name
						steps = append(steps, backendStep{method: http.MethodGet, suffix: suffix, status: http.StatusOK, body: actual})
					}
					if tt.secure && tt.enabled {
						steps = append(steps, suspendEndpointSteps(f)...)
					}
					provider, calls := routeProvisioningClient(t, f, steps, nil)
					got, err := provider.ReconcileHTTPPreview(context.Background(), f.snapshot.owner, f.snapshot.model)
					state := HTTPPreviewPending
					if tt.secure && tt.enabled {
						state = HTTPPreviewSuspending
						if !errors.Is(err, errInventoryPending) || got.Suspension.State != EndpointSuspensionPending {
							t.Fatalf("busy excluded origin bypassed HTTPS suspension: %+v %v", got, err)
						}
					} else if err != nil {
						t.Fatalf("busy origin blocked safe staging or HTTP: %+v %v", got, err)
					}
					if got.State != state || got.EndpointHostName != "" || *calls != len(steps) {
						t.Fatalf("busy origin changed readiness or write ordering: %+v %v (%d/%d)",
							got, err, *calls, len(steps))
					}
				})
			}
		}
	}
}
