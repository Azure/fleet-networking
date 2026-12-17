//go:build e2e

/*
Copyright (c) Microsoft Corporation.
Licensed under the MIT license.
*/

package e2e

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cdn/armcdn/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork/v9"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	fleetnetv1alpha1 "go.goms.io/fleet-networking/api/v1alpha1"
	"go.goms.io/fleet-networking/pkg/annotations"
	"go.goms.io/fleet-networking/pkg/common/objectmeta"
	"go.goms.io/fleet-networking/pkg/common/origintls"
	"go.goms.io/fleet-networking/pkg/common/uniquename"
	"go.goms.io/fleet-networking/pkg/providers/azure/frontdoor"
	"go.goms.io/fleet-networking/test/e2e/framework"
	tlsfixture "go.goms.io/fleet-networking/test/fixtures/origintls"
)

//go:embed fixtures/https_server.py
var privateHTTPSServer string

var _ = Describe("Gateway private HTTPS proof", Serial, Label("afd-private-https-proof"), func() {
	It("proves both TLS hops, WAF enforcement and updates, policy switching, probes, hub-policy withdrawal, no HTTP fallback and cleanup using installed controllers", func(ctx SpecContext) {
		if os.Getenv("ENABLE_AFD_PRIVATE_HTTPS_PROOF") != "true" {
			Skip("Explicit live authorization and ENABLE_AFD_PRIVATE_HTTPS_PROOF=true are required")
		}
		Expect(os.Getenv("ENABLE_AZURE_FRONT_DOOR")).To(Equal("true"))
		Expect(retainedAFDSetup).To(BeFalse(), "TLS proof does not support retained resources or secret fixtures")
		fixture, err := tlsfixture.FromEnv(os.Getenv)
		Expect(err).NotTo(HaveOccurred(), "TLS Secret fixture inputs must be explicitly configured")
		hostname := fixture.Hostname
		preflightPrivateHTTPSNamespace(ctx, fixture.Namespace)
		waitPrivateHTTPController(ctx)
		credential, err := azidentity.NewDefaultAzureCredential(nil)
		Expect(err).NotTo(HaveOccurred())
		scope := frontdoor.ResourceScope{SubscriptionID: subscriptionID, ResourceGroup: atmResourceGroup}
		wafID, err := privateHTTPSWAFPolicyID(scope, os.Getenv("E2E_RUN_ID"), os.Getenv("E2E_RESOURCE_PREFIX"), os.Getenv("AFD_WAF_POLICY_ID"))
		Expect(err).NotTo(HaveOccurred(), "HTTPS setup must provision the run-owned test WAF")
		resources, err := armresources.NewClient(scope.SubscriptionID, credential, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(verifyPrivateHTTPSWAFPolicy(ctx, resources, wafID, os.Getenv("E2E_RUN_ID"), true)).To(Succeed())
		replacementWAFID := wafID + "replacement"
		Expect(verifyPrivateHTTPSWAFPolicy(ctx, resources, replacementWAFID, os.Getenv("E2E_RUN_ID"), true)).To(Succeed())
		verifier, err := frontdoor.NewRouteProvisioner(scope, credential, nil)
		Expect(err).NotTo(HaveOccurred())
		profiles, err := armcdn.NewProfilesClient(scope.SubscriptionID, credential, nil)
		Expect(err).NotTo(HaveOccurred())
		services, err := armnetwork.NewPrivateLinkServicesClient(scope.SubscriptionID, credential, nil)
		Expect(err).NotTo(HaveOccurred())
		service := createPrivateHTTPSWorkload(ctx, fixture)
		class := framework.GatewayClass("https-proof-"+service.Namespace, gatewayControllerName)
		Expect(hubCluster.Client().Create(ctx, class)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(client.IgnoreNotFound(hubCluster.Client().Delete(ctx, class))).To(Succeed())
		}, NodeTimeout(time.Minute))
		gateway := framework.Gateway(service.Namespace, "private-https", class.Name, "", map[string]string{
			annotations.AFDResourceGroupAnnotation: scope.ResourceGroup,
			annotations.AFDWAFPolicyIDAnnotation:   wafID,
		})
		gateway.Spec.Listeners = []gatewayv1.Listener{{Name: "https", Protocol: gatewayv1.HTTPSProtocolType, Port: 443,
			TLS: &gatewayv1.ListenerTLSConfig{Mode: ptr.To(gatewayv1.TLSModeTerminate), Options: map[gatewayv1.AnnotationKey]gatewayv1.AnnotationValue{
				gatewayv1.AnnotationKey(origintls.DefaultCertificateOption): "true",
			}}}}
		Expect(hubCluster.Client().Create(ctx, gateway)).To(Succeed())
		var identity corev1.Namespace
		Expect(hubCluster.Client().Get(ctx, client.ObjectKey{Name: metav1.NamespaceSystem}, &identity)).To(Succeed())
		owner := frontdoor.GatewayOwner{HubUID: string(identity.UID), Namespace: gateway.Namespace,
			Name: gateway.Name, UID: string(gateway.UID), ResourceGroup: scope.ResourceGroup}
		roots, err := frontdoor.BuildRootRequests(scope, owner)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func(ctx SpecContext) { cleanupPrivateHTTPGateway(ctx, gateway, scope, owner, roots, profiles) }, NodeTimeout(privateHTTPCleanupNodeTimeout))
		route := framework.HTTPRouteToFleetServiceImport(service.Namespace, "private-https", gateway.Name, "", service.Name, 443, 1)
		route.Spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{Type: ptr.To(gatewayv1.PathMatchPathPrefix), Value: ptr.To("/")}}}
		Expect(hubCluster.Client().Create(ctx, route)).To(Succeed())
		model := waitPrivateHTTPModel(ctx, gateway, route, service.Name, credential, true)
		plan, err := frontdoor.PlanBackends(model)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func(ctx SpecContext) {
			if CurrentSpecReport().Failed() {
				reportPrivateHTTPDiagnostics(ctx, "HTTPS proof failure", scope, owner, plan, credential, gateway)
			}
		}, NodeTimeout(privateHTTPDiagnosticTimeout+time.Minute))
		waitPrivateHTTPPhase(ctx, "HTTPS exact private-link approvals", func(ctx context.Context) error {
			requests, err := collectPrivateHTTPApprovalRequests(ctx, services, scope, roots, service.Namespace, plan.PrivateLinks)
			if err != nil {
				return err
			}
			if err := privateHTTPApprovalsComplete(requests); err != nil {
				if os.Getenv("ENABLE_AFD_PRIVATE_LINK_AUTO_APPROVAL") == "true" {
					return approvePrivateHTTPRequests(ctx, services, scope, roots, service.Namespace, plan.PrivateLinks, requests)
				}
				return err
			}
			return nil
		})
		var published string
		waitEnabledGraph := func(phase string) {
			waitPrivateHTTPPhase(ctx, phase, func(ctx context.Context) error {
				var current gatewayv1.Gateway
				if err := hubCluster.Client().Get(ctx, client.ObjectKeyFromObject(gateway), &current); err != nil {
					return err
				}
				if current.Annotations[annotations.AFDWAFPolicyIDAnnotation] != model.WAFPolicyID {
					return fmt.Errorf("Gateway WAF annotation does not match expected policy")
				}
				host, err := privateHTTPGatewayState(&current, true, 1)
				if err != nil {
					return err
				}
				observed, err := verifier.VerifyEnabledHTTPPreview(ctx, owner, model)
				if err != nil {
					return err
				}
				if observed != host {
					return fmt.Errorf("published hostname differs from the observed owned endpoint")
				}
				if published != "" && published != host {
					return fmt.Errorf("WAF change replaced the AFD endpoint hostname")
				}
				published = host
				return nil
			})
		}
		waitEnabledGraph("HTTPS enabled graph")
		members := make(map[string]bool)
		for _, member := range memberClusters {
			members[member.Name()] = true
		}
		httpClient := privateHTTPClient()
		DeferCleanup(httpClient.CloseIdleConnections)
		seen := make(map[string]bool)
		checkTraffic := func(ctx context.Context, expected map[string]bool) error {
			nonce := uniquename.RandomLowerCaseAlphabeticString(24)
			reply, err := requestPrivateHTTP(ctx, httpClient, "https://"+published+"/", nonce)
			if err != nil {
				return err
			}
			member, err := validatePrivateHTTPResponse(reply, service.Namespace, nonce, published, expected)
			if err != nil {
				return err
			}
			var tls struct{ SNI, Protocol string }
			if err := json.Unmarshal(reply.Body, &tls); err != nil {
				return err
			}
			if tls.SNI != hostname || (tls.Protocol != "TLSv1.2" && tls.Protocol != "TLSv1.3") {
				return fmt.Errorf("application did not observe the selected SNI over TLS")
			}
			if !seen[member] {
				AddReportEntry("private HTTPS response "+member, string(reply.Body))
				seen[member] = true
			}
			if len(seen) != len(expected) {
				return fmt.Errorf("only %d of %d eligible members answered over HTTPS", len(seen), len(expected))
			}
			return nil
		}
		waitPrivateHTTPPhase(ctx, "verified end-to-end TLS traffic", func(ctx context.Context) error { return checkTraffic(ctx, members) })
		By("proving WAF blocking on root and nested paths while ordinary HTTPS traffic still reaches private members")
		waitWAFEnforcement := func(phase, blockedPath, allowedPath string) {
			var wafBlocked privateHTTPStabilityWindow
			waitPrivateHTTPPhase(ctx, phase, func(ctx context.Context) error {
				for _, path := range []string{blockedPath, "/nested" + blockedPath + "/resource"} {
					reply, err := requestPrivateHTTP(ctx, httpClient, "https://"+published+path, uniquename.RandomLowerCaseAlphabeticString(24))
					if err != nil {
						return wafBlocked.observe(time.Now(), err)
					}
					if err := validatePrivateHTTPSWAFBlock(reply); err != nil {
						return wafBlocked.observe(time.Now(), err)
					}
				}
				if allowedPath != "" {
					nonce := uniquename.RandomLowerCaseAlphabeticString(24)
					reply, err := requestPrivateHTTP(ctx, httpClient, "https://"+published+allowedPath, nonce)
					if err != nil {
						return wafBlocked.observe(time.Now(), err)
					}
					if _, err := validatePrivateHTTPResponse(reply, service.Namespace, nonce, published, members); err != nil {
						return wafBlocked.observe(time.Now(), err)
					}
				}
				return wafBlocked.observe(time.Now(), checkTraffic(ctx, members))
			})
		}
		waitWAFEnforcement("HTTPS WAF enforcement", privateHTTPSWAFBlockPath, privateHTTPSWAFUpdatedPath)
		AddReportEntry("HTTPS WAF proof", map[string]string{
			"policyID": wafID, "mode": "Prevention", "blockedPath": privateHTTPSWAFBlockPath,
			"evidence": "exact custom 403 response with Azure edge reference; ordinary private HTTPS requests succeeded",
		})
		By("updating the attached WAF rule without changing the Gateway")
		var beforeRuleUpdate gatewayv1.Gateway
		Expect(hubCluster.Client().Get(ctx, client.ObjectKeyFromObject(gateway), &beforeRuleUpdate)).To(Succeed())
		Expect(updatePrivateHTTPSWAFRule(ctx, resources, wafID, os.Getenv("E2E_RUN_ID"))).To(Succeed())
		waitWAFEnforcement("HTTPS live WAF rule update", privateHTTPSWAFUpdatedPath, privateHTTPSWAFBlockPath)
		var afterRuleUpdate gatewayv1.Gateway
		Expect(hubCluster.Client().Get(ctx, client.ObjectKeyFromObject(gateway), &afterRuleUpdate)).To(Succeed())
		Expect(afterRuleUpdate.Spec).To(Equal(beforeRuleUpdate.Spec))
		Expect(afterRuleUpdate.Annotations).To(Equal(beforeRuleUpdate.Annotations))
		waitEnabledGraph("HTTPS graph after external WAF rule update")
		AddReportEntry("HTTPS WAF live rule update", map[string]string{
			"policyID": wafID, "blockedPath": privateHTTPSWAFUpdatedPath, "allowedPath": privateHTTPSWAFBlockPath,
		})

		By("switching the Gateway to the second run-owned WAF policy")
		beforeSwitch := afterRuleUpdate.DeepCopy()
		afterRuleUpdate.Annotations[annotations.AFDWAFPolicyIDAnnotation] = replacementWAFID
		Expect(hubCluster.Client().Patch(ctx, &afterRuleUpdate, client.MergeFrom(beforeSwitch))).To(Succeed())
		model.WAFPolicyID = replacementWAFID
		waitEnabledGraph("HTTPS graph after WAF policy switch")
		waitWAFEnforcement("HTTPS switched WAF policy enforcement", privateHTTPSWAFBlockPath, privateHTTPSWAFUpdatedPath)
		waitPrivateHTTPPhase(ctx, "original WAF detached after policy switch", func(ctx context.Context) error {
			return verifyPrivateHTTPSWAFPolicy(ctx, resources, wafID, os.Getenv("E2E_RUN_ID"), true)
		})
		AddReportEntry("HTTPS WAF policy switch", map[string]string{
			"previousPolicyID": wafID, "policyID": replacementWAFID,
			"blockedPath": privateHTTPSWAFBlockPath, "allowedPath": privateHTTPSWAFUpdatedPath,
		})
		for _, member := range memberClusters {
			waitPrivateHTTPSProbe(ctx, member, service, hostname)
		}
		Eventually(ctx, func() error {
			reply, err := requestPrivateHTTP(ctx, httpClient, "http://"+published+"/", uniquename.RandomLowerCaseAlphabeticString(24))
			if err != nil {
				return err
			}
			return validatePrivateHTTPBlocked(reply, service.Namespace)
		}, privateHTTPTrafficTimeout, privateHTTPPoll).Should(Succeed(), "HTTP must neither deliver the application nor redirect")

		By("deleting the operator-authored hub TLS policy and requiring global withdrawal")
		var policy gatewayv1.BackendTLSPolicy
		policyKey := client.ObjectKey{Namespace: service.Namespace, Name: service.Name + "-tls"}
		Expect(hubCluster.Client().Get(ctx, policyKey, &policy)).To(Succeed())
		Expect(policy.OwnerReferences).To(BeEmpty(), "operator policy must never become controller-owned")
		Expect(hubCluster.Client().Delete(ctx, &policy, client.Preconditions{UID: &policy.UID})).To(Succeed())
		var blocked privateHTTPStabilityWindow
		waitPrivateHTTPPhase(ctx, "HTTPS withdrawal", func(ctx context.Context) error {
			var current gatewayv1.Gateway
			if err := hubCluster.Client().Get(ctx, client.ObjectKeyFromObject(gateway), &current); err != nil {
				return blocked.observe(time.Now(), err)
			}
			if _, err := privateHTTPGatewayState(&current, false, 1); err != nil {
				return blocked.observe(time.Now(), err)
			}
			reply, err := requestPrivateHTTP(ctx, httpClient, "https://"+published+"/", uniquename.RandomLowerCaseAlphabeticString(24))
			if err == nil {
				err = validatePrivateHTTPBlocked(reply, service.Namespace)
			}
			return blocked.observe(time.Now(), err)
		})
		cleanupPrivateHTTPGateway(ctx, gateway, scope, owner, roots, profiles)
		By("verifying controller-owned profile cleanup preserved the externally managed test WAF and removed its association")
		waitPrivateHTTPPhase(ctx, "WAF survives controller cleanup without associations", func(ctx context.Context) error {
			for _, id := range []string{wafID, replacementWAFID} {
				if err := verifyPrivateHTTPSWAFPolicy(ctx, resources, id, os.Getenv("E2E_RUN_ID"), true); err != nil {
					return err
				}
			}
			return nil
		})
	}, SpecTimeout(privateHTTPSpecTimeout))
})

func preflightPrivateHTTPSNamespace(ctx context.Context, namespace string) {
	GinkgoHelper()
	for _, cluster := range fleet.Clusters() {
		err := cluster.Client().Get(ctx, client.ObjectKey{Name: namespace}, &corev1.Namespace{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "HTTPS proof refuses an existing namespace or an unverifiable namespace inventory")
	}
}

func createPrivateHTTPSWorkload(ctx context.Context, fixture tlsfixture.Config) corev1.Service {
	GinkgoHelper()
	servingSecret, err := fixture.Secret()
	Expect(err).NotTo(HaveOccurred(), "load protected member certificate files")
	workload := framework.NewWorkloadManager(fleet)
	service := workload.Service()
	service.Namespace = fixture.Namespace
	service.Annotations = map[string]string{objectmeta.ServiceAnnotationAzureLoadBalancerInternal: "true",
		objectmeta.ServiceAnnotationPLSName: service.Namespace, "service.beta.kubernetes.io/azure-pls-create": "true"}
	service.Spec.Ports = []corev1.ServicePort{{Name: "https", Protocol: corev1.ProtocolTCP, Port: 443, TargetPort: intstr.FromInt32(8443), AppProtocol: ptr.To("https")}}
	for _, cluster := range fleet.Clusters() {
		cluster := cluster
		namespace := framework.Namespace(service.Namespace)
		Expect(cluster.Client().Create(ctx, namespace)).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(client.IgnoreNotFound(cluster.Client().Delete(ctx, namespace, client.Preconditions{UID: &namespace.UID}))).To(Succeed())
			Eventually(ctx, func() bool {
				return apierrors.IsNotFound(cluster.Client().Get(ctx, client.ObjectKeyFromObject(namespace), &corev1.Namespace{}))
			},
				privateHTTPCleanupTimeout, privateHTTPConvergencePoll).Should(BeTrue())
		}, NodeTimeout(privateHTTPCleanupNodeTimeout))
	}
	for _, member := range memberClusters {
		Expect(member.Client().Create(ctx, servingSecret.DeepCopy())).To(Succeed())
		config := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: service.Namespace, Name: "https-server"}, Data: map[string]string{"server.py": privateHTTPSServer}}
		Expect(member.Client().Create(ctx, config)).To(Succeed())
		deployment := workload.Deployment(member.Name()).DeepCopy()
		container := &deployment.Spec.Template.Spec.Containers[0]
		container.Command, container.Args = []string{"python", "-u", "/fixture/server.py"}, nil
		container.Env = append(container.Env, corev1.EnvVar{Name: "FLEET_PROOF_ID", Value: service.Namespace})
		container.VolumeMounts = []corev1.VolumeMount{{Name: "fixture", MountPath: "/fixture", ReadOnly: true}}
		deployment.Spec.Template.Spec.Volumes = []corev1.Volume{
			{Name: "fixture", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: config.Name}}}},
		}
		Expect(fixture.Configure(deployment)).To(Succeed())
		Expect(member.Client().Create(ctx, deployment)).To(Succeed())
		Expect(member.Client().Create(ctx, service.DeepCopy())).To(Succeed())
		Expect(member.Client().Create(ctx, framework.ServiceExport(service.Namespace, service.Name))).To(Succeed())
	}
	policy := &gatewayv1.BackendTLSPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: service.Namespace, Name: service.Name + "-tls"},
		Spec: gatewayv1.BackendTLSPolicySpec{
			TargetRefs: []gatewayv1.LocalPolicyTargetReferenceWithSectionName{{LocalPolicyTargetReference: gatewayv1.LocalPolicyTargetReference{
				Group: gatewayv1.Group(fleetnetv1alpha1.GroupVersion.Group), Kind: "ServiceImport", Name: gatewayv1.ObjectName(service.Name)}}},
			Validation: gatewayv1.BackendTLSPolicyValidation{Hostname: gatewayv1.PreciseHostname(fixture.Hostname),
				WellKnownCACertificates: ptr.To(gatewayv1.WellKnownCACertificatesSystem)},
		}}
	Expect(hubCluster.Client().Create(ctx, policy)).To(Succeed())
	return service
}

func waitPrivateHTTPSProbe(ctx context.Context, member *framework.Cluster, service corev1.Service, hostname string) {
	GinkgoHelper()
	Eventually(ctx, func() error {
		var pods corev1.PodList
		if err := member.Client().List(ctx, &pods, client.InNamespace(service.Namespace), client.MatchingLabels(service.Spec.Selector)); err != nil {
			return err
		}
		for _, pod := range pods.Items {
			text, err := member.PodLogs(ctx, service.Namespace, pod.Name, &corev1.PodLogOptions{Container: "python", TailLines: ptr.To[int64](1000), LimitBytes: ptr.To[int64](privateHTTPMaxBody)})
			if err != nil {
				return err
			}
			for _, line := range strings.Split(text, "\n") {
				if !strings.HasPrefix(line, "{") {
					continue
				}
				var record struct {
					Event, SNI, Host, Protocol, Path string
					Probe                            bool
				}
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					return err
				}
				if record.Event == "tls_request" && record.Probe && record.Path == "/" && record.SNI == hostname && record.Host != "" &&
					(record.Protocol == "TLSv1.2" || record.Protocol == "TLSv1.3") {
					AddReportEntry("HTTPS probe Host "+member.Name(), record.Host)
					return nil
				}
			}
		}
		return fmt.Errorf("waiting for real HTTPS probe with expected SNI")
	}, privateHTTPTrafficTimeout, privateHTTPPoll).Should(Succeed())
}
