/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package trafficmanagerbackend

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/go-cmp/cmp"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	prometheusclientmodel "github.com/prometheus/client_model/go"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	fleetnetv1beta1 "go.goms.io/fleet-networking/api/v1beta1"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
	"go.goms.io/fleet-networking/test/common/metrics"
	"go.goms.io/fleet-networking/test/common/trafficmanager/fakeprovider"
	"go.goms.io/fleet-networking/test/common/trafficmanager/validator"
)

const (
	timeout     = time.Second * 10
	longTimeout = time.Second * 60
	interval    = time.Millisecond * 250
)

var (
	testNamespace = fakeprovider.ProfileNamespace
	serviceName   = fakeprovider.ServiceImportName
	backendWeight = int64(10)
	// Define event constants for testing
	wantAcceptedEvent      = corev1.Event{Type: corev1.EventTypeNormal, Reason: backendEventReasonAccepted, ReportingController: ControllerName}
	wantDeletedEvent       = corev1.Event{Type: corev1.EventTypeNormal, Reason: backendEventReasonDeleted, ReportingController: ControllerName}
	wantAzureAPIErrorEvent = corev1.Event{Type: corev1.EventTypeWarning, Reason: backendEventReasonAzureAPIError, ReportingController: ControllerName}
)

func resetTrafficManagerBackendMetricsRegistry() {
	trafficManagerBackendStatusLastTimestampSeconds.Reset()
}

func deletePendingTrafficManagerBackendMetric(backend *fleetnetv1beta1.TrafficManagerBackend) {
	trafficManagerBackendStatusLastTimestampSeconds.DeleteLabelValues(
		backend.Namespace, backend.Name, strconv.FormatInt(backend.Generation, 10),
		string(fleetnetv1beta1.TrafficManagerBackendConditionAccepted),
		string(metav1.ConditionUnknown),
		string(fleetnetv1beta1.TrafficManagerBackendReasonPending),
	)
}

func trafficManagerBackendForTest(name, profileName, serviceImportName string) *fleetnetv1beta1.TrafficManagerBackend {
	return &fleetnetv1beta1.TrafficManagerBackend{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: fleetnetv1beta1.TrafficManagerBackendSpec{
			Profile: fleetnetv1beta1.TrafficManagerProfileRef{
				Name: profileName,
			},
			Backend: fleetnetv1beta1.TrafficManagerBackendRef{
				Name: serviceImportName,
			},
			Weight: ptr.To(backendWeight),
		},
	}
}

func trafficManagerProfileForTest(name string) *fleetnetv1beta1.TrafficManagerProfile {
	return &fleetnetv1beta1.TrafficManagerProfile{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: testNamespace,
		},
		Spec: fleetnetv1beta1.TrafficManagerProfileSpec{
			ResourceGroup: fakeprovider.DefaultResourceGroupName,
		},
	}
}

func buildFalseCondition(generation int64) []metav1.Condition {
	return []metav1.Condition{
		{
			Status:             metav1.ConditionFalse,
			Type:               string(fleetnetv1beta1.TrafficManagerBackendConditionAccepted),
			Reason:             string(fleetnetv1beta1.TrafficManagerBackendReasonInvalid),
			ObservedGeneration: generation,
		},
	}
}

func buildUnknownCondition(generation int64) []metav1.Condition {
	return []metav1.Condition{
		{
			Status:             metav1.ConditionUnknown,
			Type:               string(fleetnetv1beta1.TrafficManagerBackendConditionAccepted),
			Reason:             string(fleetnetv1beta1.TrafficManagerBackendReasonPending),
			ObservedGeneration: generation,
		},
	}
}

func buildTrueCondition(generation int64) []metav1.Condition {
	return []metav1.Condition{
		{
			Status:             metav1.ConditionTrue,
			Type:               string(fleetnetv1beta1.TrafficManagerBackendConditionAccepted),
			Reason:             string(fleetnetv1beta1.TrafficManagerBackendReasonAccepted),
			ObservedGeneration: generation,
		},
	}
}

func updateTrafficManagerProfileStatusToTrue(ctx context.Context, profile *fleetnetv1beta1.TrafficManagerProfile) {
	cond := metav1.Condition{
		Status:             metav1.ConditionTrue,
		Type:               string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
		ObservedGeneration: profile.Generation,
		Reason:             string(fleetnetv1beta1.TrafficManagerProfileReasonProgrammed),
	}
	meta.SetStatusCondition(&profile.Status.Conditions, cond)
	Expect(k8sClient.Status().Update(ctx, profile)).Should(Succeed())
}

// waitForTrafficManagerBackendPending waits until the backend observes an export's unprocessed generation,
// so that the transient Pending metric is always emitted before the export is marked processed.
func waitForTrafficManagerBackendPending(ctx context.Context, key types.NamespacedName) {
	Eventually(func() bool {
		backend := &fleetnetv1beta1.TrafficManagerBackend{}
		if err := k8sClient.Get(ctx, key, backend); err != nil {
			return false
		}
		cond := meta.FindStatusCondition(backend.Status.Conditions, string(fleetnetv1beta1.TrafficManagerBackendConditionAccepted))
		return cond != nil && cond.Reason == string(fleetnetv1beta1.TrafficManagerBackendReasonPending)
	}, timeout, interval).Should(BeTrue(), "trafficManagerBackend did not report Pending")
}

func updateInternalServiceExportProcessedGeneration(ctx context.Context, export *fleetnetv1alpha1.InternalServiceExport) {
	conflictCondition := meta.FindStatusCondition(export.Status.Conditions, string(fleetnetv1beta1.ServiceExportConflict))
	Expect(conflictCondition).NotTo(BeNil())
	conflictCondition.ObservedGeneration = export.Generation
	Expect(k8sClient.Status().Update(ctx, export)).Should(Succeed())
}

// validateTrafficManagerBackendMetricsEmitted validates the trafficManagerBackend status metrics are emitted and are emitted in the correct order.
func validateTrafficManagerBackendMetricsEmitted(wantMetrics ...*prometheusclientmodel.Metric) {
	Eventually(func() error {
		metricFamilies, err := ctrlmetrics.Registry.Gather()
		if err != nil {
			return fmt.Errorf("failed to gather metrics: %w", err)
		}
		var gotMetrics []*prometheusclientmodel.Metric
		for _, mf := range metricFamilies {
			if mf.GetName() == "fleet_networking_traffic_manager_backend_status_last_timestamp_seconds" {
				gotMetrics = mf.GetMetric()
			}
		}

		if diff := cmp.Diff(gotMetrics, wantMetrics, metrics.CmpOptions...); diff != "" {
			return fmt.Errorf("trafficManagerBackend status metrics mismatch (-got, +want):\n%s", diff)
		}

		return nil
	}, timeout, interval).Should(Succeed(), "failed to validate trafficManagerBackend status metrics")
}

func generateMetrics(
	backend *fleetnetv1beta1.TrafficManagerBackend,
	condition metav1.Condition,
) *prometheusclientmodel.Metric {
	return &prometheusclientmodel.Metric{
		Label: []*prometheusclientmodel.LabelPair{
			{Name: ptr.To("namespace"), Value: &backend.Namespace},
			{Name: ptr.To("name"), Value: &backend.Name},
			{Name: ptr.To("generation"), Value: ptr.To(strconv.FormatInt(backend.Generation, 10))},
			{Name: ptr.To("condition"), Value: ptr.To(condition.Type)},
			{Name: ptr.To("status"), Value: ptr.To(string(condition.Status))},
			{Name: ptr.To("reason"), Value: ptr.To(condition.Reason)},
		},
		Gauge: &prometheusclientmodel.Gauge{
			Value: ptr.To(float64(time.Now().UnixNano()) / 1e9),
		},
	}
}

// validateEmittedEvents validates the distinct events emitted for a trafficManagerBackend, in the order they were first emitted.
// The events.k8s.io/v1 API records a new Event whenever the resourceVersion of the regarding object changes, so the same
// event may be recorded more than once.
func validateEmittedEvents(backend *fleetnetv1beta1.TrafficManagerBackend, want []corev1.Event) {
	var got corev1.EventList
	Expect(k8sClient.List(ctx, &got, client.InNamespace(testNamespace),
		client.MatchingFieldsSelector{Selector: fields.OneTermEqualSelector("involvedObject.name", backend.Name)})).Should(Succeed())

	equalEvent := func(a, b corev1.Event) bool {
		return a.Reason == b.Reason && a.Type == b.Type && a.ReportingController == b.ReportingController
	}
	slices.SortStableFunc(got.Items, func(a, b corev1.Event) int {
		return a.EventTime.Compare(b.EventTime.Time) // sort by time
	})
	var distinct []corev1.Event
	for _, e := range got.Items {
		if !slices.ContainsFunc(distinct, func(d corev1.Event) bool { return equalEvent(d, e) }) {
			distinct = append(distinct, e)
		}
	}
	diff := cmp.Diff(distinct, want, cmp.Comparer(equalEvent))
	Expect(diff).To(BeEmpty(), "Event list mismatch (-got, +want):\n%s, %v", diff, got.Items)
}

var _ = Describe("Test TrafficManagerBackend Controller", func() {
	BeforeEach(OncePerOrdered, func() {
		By("By Reset the metrics in registry")
		resetTrafficManagerBackendMetricsRegistry()

		By("By deleting all the events")
		Expect(k8sClient.DeleteAllOf(ctx, &corev1.Event{}, client.InNamespace(testNamespace))).Should(Succeed(), "failed to delete the events")
	})

	Context("When creating trafficManagerBackend with invalid profile", Ordered, func() {
		name := fakeprovider.ValidBackendName
		namespacedName := types.NamespacedName{Namespace: testNamespace, Name: name}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var wantMetrics []*prometheusclientmodel.Metric

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(name, "not-exist", "not-exist")
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       name,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, namespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()
		})
	})

	Context("When creating trafficManagerBackend with not found Azure Traffic Manager profile", Ordered, func() {
		profileName := "not-found-azure-profile"
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var wantMetrics []*prometheusclientmodel.Metric
		var wantEvents []corev1.Event

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, "not-exist")
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildUnknownCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)

			By("By validating events")
			// No events should be emitted for the backend as the profile is invalid.
			validateEmittedEvents(backend, nil)
		})

		It("Updating TrafficManagerProfile status to programmed true and it should trigger controller", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)

			By("By validating events")
			wantEvents = append(wantEvents, wantAzureAPIErrorEvent)
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			// No events should be emitted for deletion as the backend was never accepted.
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})
	})

	Context("When creating trafficManagerBackend and failing to get Azure Traffic Manager profile", Ordered, func() {
		profileName := fakeprovider.RequestTimeoutProfileName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var wantMetrics []*prometheusclientmodel.Metric
		var wantEvents []corev1.Event

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to programmed true", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, "not-exist")
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildUnknownCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)

			By("By validating events")
			wantEvents = append(wantEvents, wantAzureAPIErrorEvent)
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			// No events should be emitted for deletion as the backend was never accepted.
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})
	})

	Context("When creating trafficManagerBackend with Azure Traffic Manager profile which has nil properties", Ordered, func() {
		profileName := fakeprovider.ValidProfileWithNilPropertiesName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var wantMetrics []*prometheusclientmodel.Metric

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to programmed true", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, "not-exist")
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			// No events should be emitted for deletion as the backend was never accepted.
			validateEmittedEvents(backend, nil)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})
	})

	Context("When creating trafficManagerBackend with not accepted profile", Ordered, func() {
		profileName := fakeprovider.ValidProfileWithEndpointsName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend
		var wantMetrics []*prometheusclientmodel.Metric

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to programmed false", func() {
			By("By updating TrafficManagerProfile status")
			cond := metav1.Condition{
				Status:             metav1.ConditionFalse,
				Type:               string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
				ObservedGeneration: profile.Generation,
				Reason:             string(fleetnetv1beta1.TrafficManagerProfileReasonInvalid),
			}
			meta.SetStatusCondition(&profile.Status.Conditions, cond)
			Expect(k8sClient.Status().Update(ctx, profile)).Should(Succeed())
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, "not-exist")
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating TrafficManagerProfile status to accepted unknown and it should trigger controller", func() {
			By("By updating TrafficManagerProfile status")
			cond := metav1.Condition{
				Status:             metav1.ConditionUnknown,
				Type:               string(fleetnetv1beta1.TrafficManagerProfileConditionProgrammed),
				ObservedGeneration: profile.Generation,
				Reason:             string(fleetnetv1beta1.TrafficManagerProfileReasonPending),
			}
			meta.SetStatusCondition(&profile.Status.Conditions, cond)
			Expect(k8sClient.Status().Update(ctx, profile)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildUnknownCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			// No events should be emitted for deletion as the backend was never accepted.
			validateEmittedEvents(backend, nil)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})
	})

	Context("When creating trafficManagerBackend with invalid serviceImport (successfully delete stale endpoints)", Ordered, func() {
		profileName := fakeprovider.ValidProfileWithEndpointsName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend
		var wantMetrics []*prometheusclientmodel.Metric

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to programmed true", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, "not-exist")
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			// No events should be emitted for deletion as the backend was never accepted.
			validateEmittedEvents(backend, nil)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})
	})

	Context("When creating trafficManagerBackend with invalid serviceImport (fail to delete stale endpoints)", Ordered, func() {
		profileName := fakeprovider.ValidProfileWithFailToDeleteEndpointName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var wantEvents []corev1.Event

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to accepted true", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, "not-exist")
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				// not able to set the condition
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			wantEvents = append(wantEvents, wantAzureAPIErrorEvent)
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			// No events should be emitted for deletion as the backend was never accepted.
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})
	})

	Context("When creating trafficManagerBackend with valid serviceImport but internalServiceExport is not found", Ordered, func() {
		profileName := fakeprovider.ValidProfileWithEndpointsName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var serviceImport *fleetnetv1alpha1.ServiceImport

		var wantMetrics []*prometheusclientmodel.Metric

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to programmed true", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, serviceName)
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Creating a new ServiceImport", func() {
			serviceImport = &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      serviceName,
					Namespace: testNamespace,
				},
			}
			Expect(k8sClient.Create(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Updating the ServiceImport status", func() {
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: internalServiceExports[0].Spec.Ports,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: memberClusterNames[2], // not found internalServiceExport
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Validating trafficManagerBackend and should trigger controller to reconcile", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildUnknownCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			// No events should be emitted for deletion as the backend was never accepted.
			validateEmittedEvents(backend, nil)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})

		It("Deleting serviceImport", func() {
			deleteServiceImport(types.NamespacedName{Namespace: testNamespace, Name: serviceName})
		})
	})

	// The test below is too complex to validate the emitted metrics. Skipping it for now.
	Context("When creating trafficManagerBackend with valid serviceImport and internalServiceExports", Ordered, func() {
		profileName := fakeprovider.ValidProfileWithEndpointsName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var serviceImport *fleetnetv1alpha1.ServiceImport

		var wantMetrics []*prometheusclientmodel.Metric

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to programmed true", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, serviceName)
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Creating a new ServiceImport", func() {
			serviceImport = &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      serviceName,
					Namespace: testNamespace,
				},
			}
			Expect(k8sClient.Create(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Updating the ServiceImport status", func() {
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: internalServiceExports[0].Spec.Ports,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: memberClusterNames[0], // valid endpoint
					},
					{
						Cluster: memberClusterNames[1], // invalid endpoint
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Validating trafficManagerBackend", func() {
			atmEndpointName := fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0])
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointName,
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[0],
								},
								Weight: ptr.To(int64(1)), // the original weight is default to 1
							},
							Weight:     ptr.To(backendWeight), // populate the weight using atm endpoint
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointName),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating the ServiceImport status", func() {
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: internalServiceExports[0].Spec.Ports,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: memberClusterNames[0], // valid endpoint
					},
					{
						Cluster: memberClusterNames[3], // new endpoint
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Validating trafficManagerBackend", func() {
			atmEndpointNames := []string{
				fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0]),
				fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[3]),
			}
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildTrueCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointNames[0],
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[0],
								},
								Weight: ptr.To(int64(1)),
							},
							Weight:     ptr.To(backendWeight / 2), // populate the weight using atm endpoint
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointNames[0]),
						},
						{
							Name: atmEndpointNames[1],
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[3],
								},
								Weight: ptr.To(int64(1)),
							},
							Weight:     ptr.To(backendWeight / 2), // populate the weight using atm endpoint
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointNames[1]),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			// * true
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		var duplicateExport *fleetnetv1alpha1.InternalServiceExport
		It("Creating a second eligible internalServiceExport in the same member namespace", func() {
			duplicateExport = internalServiceExports[3].DeepCopy()
			duplicateExport.ObjectMeta = metav1.ObjectMeta{
				Name:       "duplicate-endpoint",
				Namespace:  internalServiceExports[3].Namespace,
				Finalizers: []string{objectmeta.InternalServiceExportFinalizer},
			}
			duplicateExport.Status = fleetnetv1alpha1.InternalServiceExportStatus{}
			Expect(k8sClient.Create(ctx, duplicateExport)).Should(Succeed())
			duplicateExport.Status.Conditions = []metav1.Condition{{
				Type:               string(fleetnetv1beta1.ServiceExportConflict),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: duplicateExport.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             "NoConflictFound",
			}}
			Expect(k8sClient.Status().Update(ctx, duplicateExport)).Should(Succeed())
		})

		It("Validating trafficManagerBackend excludes the ambiguous cluster", func() {
			atmEndpointName := fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0])
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointName,
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{Cluster: memberClusterNames[0]},
								Weight:        ptr.To(int64(1)),
							},
							Weight:     ptr.To(backendWeight),
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointName),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * true
			// * false
			wantMetrics = append(wantMetrics[1:], generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Deleting the duplicate internalServiceExport without updating the ServiceImport", func() {
			Expect(k8sClient.Delete(ctx, duplicateExport)).Should(Succeed())
		})

		It("Validating trafficManagerBackend recovers the cluster endpoint", func() {
			atmEndpointNames := []string{
				fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0]),
				fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[3]),
			}
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildTrueCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointNames[0],
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{Cluster: memberClusterNames[0]},
								Weight:        ptr.To(int64(1)),
							},
							Weight:     ptr.To(backendWeight / 2),
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointNames[0]),
						},
						{
							Name: atmEndpointNames[1],
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{Cluster: memberClusterNames[3]},
								Weight:        ptr.To(int64(1)),
							},
							Weight:     ptr.To(backendWeight / 2),
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointNames[1]),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			// * true
			wantMetrics = append(wantMetrics[1:], generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Removing the duplicate internalServiceExport finalizer", func() {
			Eventually(func() error {
				export := &fleetnetv1alpha1.InternalServiceExport{}
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(duplicateExport), export); err != nil {
					return client.IgnoreNotFound(err)
				}
				controllerutil.RemoveFinalizer(export, objectmeta.InternalServiceExportFinalizer)
				return k8sClient.Update(ctx, export)
			}, timeout, interval).Should(Succeed())
		})

		It("Updating the internalServiceExport weight", func() {
			internalServiceExport := &fleetnetv1alpha1.InternalServiceExport{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: internalServiceExports[0].Namespace, Name: internalServiceExports[0].Name}, internalServiceExport)).Should(Succeed())
			internalServiceExport.Spec.Weight = ptr.To(int64(2))
			Expect(k8sClient.Update(ctx, internalServiceExport)).Should(Succeed(), "failed to create internalServiceExport")
			updateInternalServiceExportProcessedGeneration(ctx, internalServiceExport)
		})

		It("Validating trafficManagerBackend", func() {
			atmEndpointNames := []string{
				fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0]),
				fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[3]),
			}
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildTrueCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointNames[0],
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[0],
								},
								Weight: ptr.To(int64(2)),
							},
							Weight:     ptr.To(int64(7)), // 2/3 of the 10
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointNames[0]),
						},
						{
							Name: atmEndpointNames[1],
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[3],
								},
								Weight: ptr.To(int64(1)),
							},
							Weight:     ptr.To(int64(4)), // 1/3 of 10
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointNames[1]),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// A spec update can briefly make the export's processed generation stale.
			deletePendingTrafficManagerBackendMetric(backend)
			// Metrics are sorted by timestamp
			// * false
			// * true
			// It overwrites the previous one as they have the same condition.
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating the ServiceImport status", func() {
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: internalServiceExports[0].Spec.Ports,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: memberClusterNames[4], // would fail to create atm endpoint
					},
					{
						Cluster: memberClusterNames[0], // valid endpoint
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Validating trafficManagerBackend", func() {
			atmEndpointName := fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0])
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointName,
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[0],
								},
								Weight: ptr.To(int64(2)),
							},
							Weight:     ptr.To(int64(7)), // 2/3 of the 10 as the weight is calculated before the endpoints are created
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointName),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * true
			// * false
			wantMetrics = wantMetrics[1:] // The new one will overwrite the first one.
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating the ServiceImport status", func() {
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: internalServiceExports[0].Spec.Ports,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: memberClusterNames[5], // would fail to create atm endpoint
					},
					{
						Cluster: memberClusterNames[0], // valid endpoint
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildUnknownCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * true
			// * false
			// * unknown
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating the ServiceImport status", func() {
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: internalServiceExports[0].Spec.Ports,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: memberClusterNames[0], // valid endpoint
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Validating trafficManagerBackend", func() {
			atmEndpointName := fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0])
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildTrueCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointName,
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[0],
								},
								Weight: ptr.To(int64(2)),
							},
							Weight:     ptr.To(int64(10)),
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointName),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			// * unknown
			// * true
			wantMetrics = wantMetrics[1:] // The new one will overwrite the first one.
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating the internalServiceExport to invalid endpoint", func() {
			internalServiceExport := &fleetnetv1alpha1.InternalServiceExport{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: internalServiceExports[0].Namespace, Name: internalServiceExports[0].Name}, internalServiceExport)).Should(Succeed())
			internalServiceExport.Spec.IsInternalLoadBalancer = true
			Expect(k8sClient.Update(ctx, internalServiceExport)).Should(Succeed(), "failed to create internalServiceExport")
			waitForTrafficManagerBackendPending(ctx, backendNamespacedName)
			updateInternalServiceExportProcessedGeneration(ctx, internalServiceExport)
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * true
			// * unknown (the export update can briefly make its processed generation stale)
			// * false
			wantMetrics = wantMetrics[1:] // The new one will overwrite the first one.
			wantMetrics[0] = generateMetrics(backend, buildUnknownCondition(backend.Generation)[0])
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating the internalServiceExport to valid endpoint", func() {
			internalServiceExport := &fleetnetv1alpha1.InternalServiceExport{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: internalServiceExports[0].Namespace, Name: internalServiceExports[0].Name}, internalServiceExport)).Should(Succeed())
			internalServiceExport.Spec.IsInternalLoadBalancer = false
			Expect(k8sClient.Update(ctx, internalServiceExport)).Should(Succeed(), "failed to create internalServiceExport")
			waitForTrafficManagerBackendPending(ctx, backendNamespacedName)
			updateInternalServiceExportProcessedGeneration(ctx, internalServiceExport)
		})

		It("Validating trafficManagerBackend", func() {
			atmEndpointName := fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[0])
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildTrueCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointName,
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[0],
								},
								Weight: ptr.To(int64(2)),
							},
							Weight:     ptr.To(int64(10)), // only 1 endpoint
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointName),
						},
					},
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			// * unknown (the export update can briefly make its processed generation stale)
			// * true
			wantMetrics = append(wantMetrics[:1], wantMetrics[2:]...) // The new one will overwrite the middle one.
			wantMetrics[0] = generateMetrics(backend, buildUnknownCondition(backend.Generation)[0])
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Updating weight to 0", func() {
			Expect(k8sClient.Get(ctx, backendNamespacedName, backend)).Should(Succeed(), "failed to get trafficManagerBackend")
			backend.Spec.Weight = ptr.To(int64(0))
			Expect(k8sClient.Update(ctx, backend)).Should(Succeed(), "failed to update trafficManagerBackend")
		})

		It("Validating trafficManagerBackend", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildTrueCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * unknown
			// * false
			// * true
			// * true with new generation
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})

		It("Deleting serviceImport", func() {
			deleteServiceImport(types.NamespacedName{Namespace: testNamespace, Name: serviceName})
		})
	})

	Context("When creating trafficManagerBackend with valid serviceImport and internalServiceExports (403 error)", Ordered, func() {
		profileName := fakeprovider.ValidProfileWithEndpointsName
		profileNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: profileName}
		var profile *fleetnetv1beta1.TrafficManagerProfile
		backendName := fakeprovider.ValidBackendName
		backendNamespacedName := types.NamespacedName{Namespace: testNamespace, Name: backendName}
		var backend *fleetnetv1beta1.TrafficManagerBackend

		var serviceImport *fleetnetv1alpha1.ServiceImport

		var wantMetrics []*prometheusclientmodel.Metric
		var wantEvents []corev1.Event

		It("Creating a new TrafficManagerProfile", func() {
			By("By creating a new TrafficManagerProfile")
			profile = trafficManagerProfileForTest(profileName)
			Expect(k8sClient.Create(ctx, profile)).Should(Succeed())
		})

		It("Updating TrafficManagerProfile status to programmed true", func() {
			By("By updating TrafficManagerProfile status")
			updateTrafficManagerProfileStatusToTrue(ctx, profile)
		})

		It("Creating a new ServiceImport", func() {
			serviceImport = &fleetnetv1alpha1.ServiceImport{
				ObjectMeta: metav1.ObjectMeta{
					Name:      serviceName,
					Namespace: testNamespace,
				},
			}
			Expect(k8sClient.Create(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Simulating a 403 error response from the provider server and updating the ServiceImport status", func() {
			// The test is running in sequence, so it's safe to set this value.
			fakeprovider.EnableEndpointForbiddenErr()
			serviceImport.Status = fleetnetv1alpha1.ServiceImportStatus{
				Ports: internalServiceExports[0].Spec.Ports,
				Clusters: []fleetnetv1alpha1.ClusterStatus{
					{
						Cluster: memberClusterNames[6], // 403 error
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, serviceImport)).Should(Succeed(), "failed to create serviceImport")
		})

		It("Creating TrafficManagerBackend", func() {
			backend = trafficManagerBackendForTest(backendName, profileName, serviceName)
			Expect(k8sClient.Create(ctx, backend)).Should(Succeed())
		})

		It("Should set trafficManagerBackend as accepted false", func() {
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildFalseCondition(backend.Generation),
				},
			}
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, timeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)

			By("By validating events")
			wantEvents = append(wantEvents, wantAzureAPIErrorEvent)
			validateEmittedEvents(backend, wantEvents)
		})

		It("Should reconcile the endpoint back after the provider server stops returning 403", func() {
			fakeprovider.DisableEndpointForbiddenErr()
			atmEndpointName := fmt.Sprintf(AzureResourceEndpointNameFormat, backendName+"#", serviceName, memberClusterNames[6])
			want := fleetnetv1beta1.TrafficManagerBackend{
				ObjectMeta: metav1.ObjectMeta{
					Name:       backendName,
					Namespace:  testNamespace,
					Finalizers: []string{objectmeta.TrafficManagerBackendFinalizer, objectmeta.MetricsFinalizer},
				},
				Spec: backend.Spec,
				Status: fleetnetv1beta1.TrafficManagerBackendStatus{
					Conditions: buildTrueCondition(backend.Generation),
					Endpoints: []fleetnetv1beta1.TrafficManagerEndpointStatus{
						{
							Name: atmEndpointName,
							From: &fleetnetv1beta1.FromCluster{
								ClusterStatus: fleetnetv1beta1.ClusterStatus{
									Cluster: memberClusterNames[6],
								},
								Weight: ptr.To(int64(1)), // the original weight is default to 1
							},
							Weight:     ptr.To(backendWeight), // populate the weight using atm endpoint
							Target:     ptr.To(fakeprovider.ValidEndpointTarget),
							ResourceID: fmt.Sprintf(fakeprovider.EndpointResourceIDFormat, fakeprovider.DefaultSubscriptionID, fakeprovider.DefaultResourceGroupName, profileName, atmEndpointName),
						},
					},
				},
			}
			// The controller should reconcile the trafficManagerBackend using backoff algorithm.
			// It may take longer and depends on the failure times.
			validator.ValidateTrafficManagerBackend(ctx, k8sClient, &want, longTimeout)
			validator.ValidateTrafficManagerBackendConsistently(ctx, k8sClient, &want)

			By("By validating the status metrics")
			// Metrics are sorted by timestamp
			// * false
			// * true
			wantMetrics = append(wantMetrics, generateMetrics(backend, want.Status.Conditions[0]))
			validateTrafficManagerBackendMetricsEmitted(wantMetrics...)

			By("By validating events")
			wantEvents = append(wantEvents, wantAcceptedEvent)
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerBackend", func() {
			err := k8sClient.Delete(ctx, backend)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerBackend")
		})

		It("Validating trafficManagerBackend is deleted", func() {
			validator.IsTrafficManagerBackendDeleted(ctx, k8sClient, backendNamespacedName, timeout)

			By("By validating the status metrics")
			validateTrafficManagerBackendMetricsEmitted()

			By("By validating events")
			wantEvents = append(wantEvents, wantDeletedEvent)
			validateEmittedEvents(backend, wantEvents)
		})

		It("Deleting trafficManagerProfile", func() {
			err := k8sClient.Delete(ctx, profile)
			Expect(err).Should(Succeed(), "failed to delete trafficManagerProfile")
		})

		It("Validating trafficManagerProfile is deleted", func() {
			validator.IsTrafficManagerProfileDeleted(ctx, k8sClient, profileNamespacedName, timeout)
		})

		It("Deleting serviceImport", func() {
			deleteServiceImport(types.NamespacedName{Namespace: testNamespace, Name: serviceName})
		})
	})
})

func deleteServiceImport(name types.NamespacedName) {
	serviceImport := &fleetnetv1alpha1.ServiceImport{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name.Name,
			Namespace: name.Namespace,
		},
	}
	Expect(k8sClient.Delete(ctx, serviceImport)).Should(Succeed(), "failed to delete serviceImport")

	Eventually(func() error {
		if err := k8sClient.Get(ctx, name, serviceImport); !errors.IsNotFound(err) {
			return fmt.Errorf("serviceImport %s still exists or an unexpected error occurred: %w", name, err)
		}
		return nil
	}, timeout, interval).Should(Succeed(), "Failed to remove serviceImport %s ", name)
}
