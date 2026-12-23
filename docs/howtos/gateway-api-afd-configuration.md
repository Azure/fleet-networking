# Zero-Public-Exposure Ingress with Azure Front Door

> [!IMPORTANT]
> This guide describes the proposed GEP-1748 implementation on the
> `rchinchani/gep-1748-gateway-api` branch. The controller is not yet released.
> The manifests define the intended user contract and will become runnable as
> the implementation phases are completed.
> The explicitly enabled manager now reconciles the supported private HTTP
> graph, requests Private Link connections, and associates the Disabled route
> once its private backends are configured and provisioned. Pending or absent
> approval does not block that association or activation. After verifying the
> complete owned/private graph, Fleet enables the endpoint first, observes it,
> then enables and observes the route. Pending PLS requests still require
> authorized approval for connectivity; Fleet does not grant itself approval.
> Gateway/listener `Programmed=True` and hostname publication require the complete
> matching, enabled ARM configuration with accepted provisioning. They do not
> guarantee Private Link approval, edge propagation or application health.
>
> **Rationale:** our retained diagnostic delivered HTTP 200 from both private
> members while AFD origin approval remained null and endpoint/route/origin
> deployment remained `NotStarted`. Requiring those positive projections caused
> a controller deadlock. AFD approval null/Pending and deployment absent/
> NotStarted/InProgress are therefore advisory, not activation/readiness gates.
> Actual provisioning failures, rejection/disconnection/timeout, private-target
> drift, foreign ownership and unsupported inventory remain explicit failures.
> The Fleet activation tag records controller history, not Azure DNS validation.
> An already Enabled, pending-tag endpoint is adopted only after strict graph
> verification. The successful live traffic required user-performed enablement;
> the updated automatic controller path still needs a separately authorized live
> proof. Endpoint-first ordering follows that observed sequence, not a claim that
> Azure universally requires it.
>
> The approved first Azure execution subset is narrower than the full examples:
> one HTTP/80 listener with no hostname restriction, root `PathPrefix: /`,
> and one logical ServiceImport backend port across all rules. Backends must be
> in the HTTPRoute namespace; ReferenceGrants do not enable cross-namespace
> backends in this release. Cross-namespace HTTPRoute-to-Gateway attachment
> remains subject to listener `allowedRoutes`. Pure request
> construction now produces this complete graph with both endpoint and route
> disabled. The enabled manager uses the complete provider lifecycle rather
> than repeatedly replaying disabled-only staging. AFD remains disabled by
> default. Live Azure convergence, identity/permissions, private HTTP delivery,
> Host/probe behavior, withdrawal and cleanup must still be proven in a separately
> authorized run before release or operational-readiness claims.
> Hostname/custom-domain routing, Exact/non-root paths, multiple
> logical backends and filters remain outside that execution
> subset and are explicitly left unprogrammed. The hostname-based examples
> below still describe the future contract, not a working deployment today.
> Optional existing WAF policy association is implemented for the generated
> default endpoint domain; live WAF enforcement remains separately unverified.

The Gateway controller shares the platform Azure cloud-config read/write rate
limits across its AFD clients. Local token exhaustion waits within the existing
request context instead of repeatedly restarting graph reconciliation; it does
not raise QPS/bursts or bypass Azure HTTP 429 handling and SDK retries. Cancellation
or an insufficient request budget returns an error, never a readiness result.
These locally verified retry/teardown fixes still require a new authorized live
proof; they do not establish end-to-end ingress readiness.

This guide describes **Zero-Public-Exposure Ingress**, the Fleet product solution
for multi-cluster application ingress through Azure Front Door (AFD) Premium.
The only supported origin topology is **AFD with Private Link to internal load
balancers**:

```mermaid
flowchart LR
    CLIENT["Clients"] --> AFD["Public AFD Premium edge"]
    subgraph MEMBER["Private member origin"]
        PLS["Private Link Service"]
        ILB["Internal Azure Load Balancer"]
        APP["Application"]
        PLS --> ILB --> APP
    end
    AFD -->|"Private Link"| PLS
```

Zero public exposure applies to member application origins: they have no public
load balancer frontend or public origin endpoint. AFD remains the public
client-facing edge. Public member origins and AFD Standard are not supported;
Standard does not support Private Link origins.

<!-- Decision: Private Link is the only supported origin topology and requires
AFD Premium. Connectivity and SKU are product constraints, not customer choices. -->

The solution uses:

- Gateway API resources in the Fleet hub.
- A Fleet `ServiceImport` as the only supported `HTTPRoute` backend.
- A matching `Service` and `ServiceExport` in every participating member
  cluster.
- Optional attachment to an existing Azure Front Door WAF policy.

The existing examples configure HTTP listeners. The
[proposed HTTPS workflow](#proposed-https-origins) adds HTTPS on both connections
with a hub-only BackendTLSPolicy. It is an experimental follow-up, not part of
the merged HTTP capability.

> [!IMPORTANT]
> **AFD Private Link approval is asynchronous and is a provisioning dependency.**
> Creating a Gateway or PLS does not mean traffic is ready. Members with
> private-origin discovery and scoped permission approve matching connections;
> other requests require an authorized owner. Verify private connectivity and
> delivery independently. See
> [Approve the AFD private endpoint connections](#4-approve-the-afd-private-endpoint-connections).

## Optional Traffic Manager resilience

**Azure Traffic Manager (ATM) is not a prerequisite for this solution.** For an
explicitly enabled AFD deployment, AFD-only is the default: customers do not need
to create Traffic Manager profiles/backends or configure a standby ingress.

> [!NOTE]
> Fleet's ATM-to-AFD ingress composition is not implemented. There is currently
> no supported Gateway annotation that enables it. The existing Traffic Manager
> ServiceImport backend integration is a different feature, not a prerequisite
> or an automatic failover layer for AFD.

AFD-only uses AFD's built-in resilience and eligible private member origins; it
does not provide an independent path around an AFD-wide outage. The separate
[optional ATM resilience proposal](../design/gep-1748-optional-atm-resilience.md)
describes future opt-in infrastructure, certificates, monitoring and failover
expectations. Those additional requirements do not apply to the standard setup
or block the planned AFD-only HTTPS implementation.

## Common prerequisites

> [!IMPORTANT]
> This integration requires a Fleet Manager with a managed hub. Hubless Fleet Manager resources
> do not have the Kubernetes configuration plane or hub-side `ServiceImport` aggregation used by
> the Gateway controller. Upgrade a hubless Fleet Manager by enabling its hub and reconciling
> existing members before following this guide. The upgrade cannot be reversed.

Before configuring the solution:

1. Confirm that the Fleet Manager has a managed hub. For a hubless Fleet Manager, follow the
   [hub upgrade guidance](https://learn.microsoft.com/azure/kubernetes-fleet/upgrade-hub-cluster-type)
   and reconcile its existing members.
2. Register every workload cluster as a healthy member of the same Fleet.
3. Install the Fleet hub and member networking controllers.
   Install the updated InternalServiceExport CRD on the hub first, then enable
   member `enablePrivateLinkOriginDiscovery` with Azure discovery and approval
   permissions. This setting is independent of Traffic Manager. See the
   [member chart discovery guide](../../charts/member-net-controller-manager/README.md#private-origin-discovery-for-zero-public-exposure-ingress).
4. Install Gateway API `v1.4.0` standard CRDs in the Fleet hub, including
   BackendTLSPolicy `v1`. Every AFD-enabled hub requires the policy API, including
   [HTTP-only test hubs](#http-and-https-support-and-test-selection).
5. Install the proposed `hub-gateway-controller-manager` in the Fleet hub using
   the [independent chart guide](../../charts/hub-gateway-controller-manager/README.md).
   The chart requires an explicit image, defaults to AFD disabled, and references
   an existing platform-owned Azure cloud-config Secret when enabled. It packages
   the opt-in private HTTP provisioning/observation/owned-cleanup runtime.
   Enabling it now authorizes controller AFD writes for supported Gateway intent;
   it is not an observation-only mode and does not itself prove live delivery.
6. Configure the controller with:
   - An Azure subscription.
   - An approved workload or managed identity.
   - Permission to manage AFD resources in each group that authorized Gateway
     owners will select in that subscription. Create the groups beforehand.
   - Hub Gateway controller identity permission
     `Microsoft.Network/privateLinkServices/read` on every linked member PLS.
     AFD resource-group access alone (for example, CDN Profile Contributor)
     does not grant this linked-resource permission. For least privilege, an
     authorized platform owner can assign Reader on each actual PLS resource
     once it exists, before origin provisioning. This is separate from member
     discovery permissions and grants no connection-approval capability.
   - AFD Premium and Private Link-only origins as mandatory product settings.
7. Confirm the platform-installed GatewayClass is accepted:

   ```bash
   kubectl get gatewayclass azure-fleet-afd
   ```

   Expected status:

   ```text
   NAME              CONTROLLER                          ACCEPTED
   azure-fleet-afd   networking.fleet.azure.com/afd     True
   ```

The examples use these placeholders:

| Placeholder | Description |
|---|---|
| `${MEMBER_CONTEXT}` | `kubectl` context for one Fleet member cluster. |
| `${HUB_CONTEXT}` | `kubectl` context for the Fleet hub. |
| `${NAMESPACE}` | Application namespace, such as `store`. |
| `${SERVICE_NAME}` | Service and ServiceExport name, such as `store-api`. |
| `${APP_HOSTNAME}` | Public application hostname, such as `store.example.com`. |
| `${WAF_POLICY_ID}` | Optional full resource ID of an existing AFD WAF policy. |

Repeat the member-cluster steps for every cluster that should contribute an
origin to the multi-cluster service.

## Responsibility and resource placement

| Configuration or action | Applied or performed by | Where |
|---|---|---|
| Install Gateway API CRDs | Fleet platform operator | Fleet hub |
| Install and configure `hub-gateway-controller-manager` | Fleet platform operator | Fleet hub |
| Create `GatewayClass/azure-fleet-afd` | Fleet platform operator, normally through the controller Helm chart | Fleet hub; cluster-scoped |
| Configure controller subscription, identity, and feature flag | Fleet platform operator | Gateway controller deployment in the Fleet hub |
| Grant AFD and origin-discovery Azure permissions | Azure subscription or resource-group owner | Azure RBAC |
| Deploy application workload | Application team or Fleet placement controller | Every selected member cluster |
| Create the application `Service` and `ServiceExport` | Application team or Fleet placement controller | Every selected member cluster |
| Create the internal Load Balancer and PLS | AKS cloud provider, in response to the member `Service` annotations | Azure resources associated with each member cluster |
| Create and aggregate `ServiceImport` | Fleet networking controllers | Fleet hub |
| Own Private Link-only origin policy and health-probe configuration | Fleet platform operator | Gateway controller configuration; no customer ServiceImport edits |
| Create `Gateway` with its AFD resource group annotation and create `HTTPRoute` | Fleet platform operator or authorized ingress owner | Fleet hub |
| Create and maintain WAF policy | Security owner | Azure |
| Add the optional WAF policy annotation to `Gateway` | Fleet platform operator or authorized ingress owner after authorization from the security owner | Fleet hub |
| Create and reconcile AFD resources | Hub Gateway controller | Azure, in the group selected by the Gateway |
| Approve AFD-to-PLS private endpoint connections | Network or security owner | Azure PLS for each member cluster |
| Create application DNS records | DNS owner | Authoritative public DNS zone |

Customers do not create or annotate `ServiceImport` directly. Fleet creates it
from matching member-cluster exports. Application teams need access only to
their member-cluster resources; the platform operator or an authorized ingress
owner performs the hub-side steps below.

Private Link is mandatory without a connectivity annotation. Health-probe
settings are controller/platform-owned rather than required customer
configuration on a generated ServiceImport. This guide does not require a
customer-selected probe path.

The approved initial HTTP-preview policy is HTTP `GET /` every 30 seconds on the
selected ServiceImport backend port. Forwarded application requests preserve the
incoming Host header by omitting the optional ARM `originHostHeader` property,
as described in [AFD origin host header behavior](https://learn.microsoft.com/azure/frontdoor/origin#origin-host-header).
An explicit empty string is not equivalent: Azure rejects that request.
An observed nonempty override remains unready and requires explicit platform
repair; the controller does not assume an omitted PATCH field clears it.
Applications must return HTTP 200 to the probes. The controller programs this
policy from the resolver's desired backend; live request/probe Host behavior
remains a provider-verification gate. Probes are
sent from distributed AFD edge locations, so the aggregate rate can exceed one
request per 30 seconds.

<!-- Decision: Do not require afd-origin-connectivity or afd-health-probe-path
annotations on ServiceImport. Customers may not have access to the hub, and
Fleet owns these generated resources. Private Link is mandatory. If configurable
probe settings or other backend settings are needed later, consider a
platform-owned ConfigMap; its schema, scope, defaults, and reconciliation are
future design work, not a supported configuration API today. -->

## Configure AFD with Private Link to internal load balancers

In this topology, each member application is exposed through an internal Azure
Load Balancer and an Azure Private Link Service (PLS). AFD Premium creates a
private endpoint connection to each PLS. The member Services are not exposed as
public origins.

This is the only supported topology for Zero-Public-Exposure Ingress and is
intended to support SFI-NS253 because the member workloads do not require public
IP addresses. The current PR provides discovery, private backend resolution and
control-plane reconcilers; it does not yet implement or certify the complete
Private Link data path.

### 1. Create an internal LoadBalancer Service and PLS in each member cluster

**Actor:** Application team or Fleet placement controller

**Target:** Every participating member cluster

```yaml
apiVersion: v1
kind: Service
metadata:
  name: store-api
  namespace: store
  annotations:
    service.beta.kubernetes.io/azure-load-balancer-internal: "true"
    service.beta.kubernetes.io/azure-pls-create: "true"
    service.beta.kubernetes.io/azure-pls-name: store-api-pls
spec:
  type: LoadBalancer
  selector:
    app: store-api
  ports:
  - name: http
    protocol: TCP
    port: 8080
    targetPort: 8080
---
apiVersion: networking.fleet.azure.com/v1alpha1
kind: ServiceExport
metadata:
  name: store-api
  namespace: store
```

Apply the manifest to every private-backend member cluster:

```bash
kubectl --context "${MEMBER_CONTEXT}" apply -f private-backend.yaml
```

Verify that the Service address is private and the export is valid:

```bash
kubectl --context "${MEMBER_CONTEXT}" \
  --namespace "${NAMESPACE}" get service "${SERVICE_NAME}" -o wide

kubectl --context "${MEMBER_CONTEXT}" \
  --namespace "${NAMESPACE}" get serviceexport "${SERVICE_NAME}" -o yaml
```

Do not continue until each `ServiceExport` reports `Valid=True` and
`Conflict=False`.

Also verify that Azure created the PLS in the AKS node resource group:

```bash
az network private-link-service show \
  --resource-group "${AKS_NODE_RESOURCE_GROUP}" \
  --name store-api-pls \
  --query "{id:id,provisioningState:provisioningState}" \
  --output yaml
```

The AKS cloud provider creates the internal load balancer and PLS. With private
origin discovery enabled, the member networking controller discovers the PLS
resource ID, Azure location, internal IP, and provisioning readiness and
transports them in `InternalServiceExport.spec.privateLinkOrigin`. These fields
are not added to public `ServiceImport.status`. Discovery readiness does not
represent approval of an AFD private endpoint connection.

Members without ready private discovery contribute no origin; remaining ready
private members continue serving. If none remain, Fleet withdraws the owned
route and origins rather than falling back to public connectivity. Malformed
source identity, conflicting exports or public topology still fail closed.

### Member and ServiceExport lifecycle

An origin requires an active exporting member in `ServiceImport.status.clusters`,
its non-deleting reserved hub namespace, a current matching InternalServiceExport,
and ready private discovery. Joining a Fleet alone does not create an origin.
ServiceExport and member changes reuse the existing export bridge and dependency
watches; delayed aggregation/discovery does not withdraw other eligible members.

Fleet adds new/re-exported bindings before pruning verified retired origins,
without disabling the remaining private graph. A changed Service UID or PLS
binding gets a new origin identity. After the last eligible origin disappears,
Fleet disables the endpoint, removes its owned route, then removes retired
origins through bounded operations. The profile, Disabled endpoint and empty
origin group remain reusable for re-export; Gateway deletion still performs
owned-profile cleanup. Unknown/foreign resources are never blindly deleted.

<!-- Decision: Source lifecycle, not stale AFD approval projections, determines
origin membership. Retain Disabled roots for re-export and stable hostname. -->

### 2. Create the Premium AFD Gateway and route

**Actor:** Fleet platform operator or authorized ingress owner

**Target:** Fleet hub

Replace `store-afd-rg` below with the name of an existing resource group in the
controller's subscription, not an ARM ID. The annotation is required; the Fleet
managed resource group is not a default. Once bound, the Gateway cannot switch
groups. To use another group, delete the Gateway, wait for cleanup, then create
a new Gateway. Only AFD Premium is supported.

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: store-private-global
  namespace: store
  annotations:
    networking.fleet.azure.com/afd-resource-group: store-afd-rg
    networking.fleet.azure.com/afd-sku: Premium_AzureFrontDoor
spec:
  gatewayClassName: azure-fleet-afd
  listeners:
  - name: http
    protocol: HTTP
    port: 80
    hostname: store.example.com
    allowedRoutes:
      namespaces:
        from: Same
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: store-private-api
  namespace: store
spec:
  parentRefs:
  - name: store-private-global
    sectionName: http
  hostnames:
  - store.example.com
  rules:
  - matches:
    - path:
        type: PathPrefix
        value: /
    backendRefs:
    - group: networking.fleet.azure.com
      kind: ServiceImport
      name: store-api
      port: 8080
      weight: 100
```

Apply the resources to the hub:

```bash
kubectl --context "${HUB_CONTEXT}" apply -f private-gateway.yaml
```

The Fleet group in `backendRefs` is intentional. This implementation follows
the GEP-1748 behavior while preserving the existing
`networking.fleet.azure.com/v1alpha1 ServiceImport` API.

The intended controller must reject an incompatible SKU or origin topology
explicitly rather than downgrade to public connectivity.

### 3. Optionally attach WAF to the private Gateway

**Actors:** Security owner creates and maintains the policy; Fleet platform
operator or authorized ingress owner attaches the approved policy

**Targets:** WAF policy in Azure; annotation on the `Gateway` in the Fleet hub

Attach an existing AFD Premium-compatible WAF policy:

```bash
kubectl --context "${HUB_CONTEXT}" \
  --namespace "${NAMESPACE}" annotate gateway store-private-global \
  networking.fleet.azure.com/afd-waf-policy-id="${WAF_POLICY_ID}" \
  --overwrite
```

WAF is optional and attached at the Gateway, not at an individual route.
The controller creates only the AFD security-policy association; it does not
create, modify, or delete the external WAF policy. Removing the annotation
removes only the AFD association.

The controller manages a `fleet-waf` security-policy child of the owned AFD
profile, covering the generated endpoint domain and all paths (`/*`). This
works with the supported HTTP and HTTPS listener subsets; custom domains
remain unsupported. Before creating, replacing or removing an association,
Fleet observes ingress Disabled, so these changes can interrupt traffic.
Requested protection must have matching configuration and observed
`Succeeded` provisioning before ingress is activated or `Programmed=True` is
published. Deployment absent/NotStarted/InProgress projections are advisory,
as for the other AFD resources; failed or unknown deployment still blocks.
Pending/failed provisioning or missing/mismatched associations never fall back
to an unprotected configuration. ARM configuration readiness does not establish
edge propagation or actual WAF enforcement; the HTTPS E2E proof checks both
allowed requests and deterministic blocking separately.

The hub identity needs security-policy read/write/delete permissions under the
AFD profile and permission to read and associate the referenced WAF policy,
including when it is in another resource group. ARM validates linked-policy
existence, access and Premium compatibility when the association is submitted;
errors are surfaced in reconciliation and Gateway status. No WAF definition
write/delete permission is needed. The security owner controls policy enablement,
rules and Detection/Prevention mode; association readiness does not prove that
requests are blocked. Verify actual enforcement in an authorized live test.

To explicitly opt out of WAF, remove the annotation:

```bash
kubectl --context "${HUB_CONTEXT}" \
  --namespace "${NAMESPACE}" annotate gateway store-private-global \
  networking.fleet.azure.com/afd-waf-policy-id-
```

### 4. Approve the AFD private endpoint connections

**Actor:** Network or security owner

**Target:** Each member cluster's PLS in Azure

> [!IMPORTANT]
> **AFD Private Link approval is asynchronous.** AFD must first create a
> connection request, which can remain pending until the member controller or
> PLS owner approves it.
> An empty pending-connection list does not prove approval or readiness; the
> request may not yet be visible. Approval is required for every connection
> used by the intended topology. AFD's origin status may remain null or Pending
> even after backend-side approval and working traffic; it is not a reliable
> confirmation signal.

**Automatic approval:** The member networking controller approves requests when
`enablePrivateLinkOriginDiscovery` is enabled and the member identity has
private endpoint connection read/write permission on the PLS. The controller
approves only Pending requests whose message ends with the hub-issued token for
the exported Service.
Other requests, including requests created before the feature, stay for manual
approval. See the
[member chart approval guide](../../charts/member-net-controller-manager/README.md#automatic-afd-private-link-approval)
for the trust boundary. The live Azure flow has not yet been validated end to
end; verify approval with the steps below.

For manual approval, repeat this process for the PLS in every participating member cluster.

Get the PLS resource ID:

```bash
export PLS_ID=$(az network private-link-service show \
  --resource-group "${AKS_NODE_RESOURCE_GROUP}" \
  --name store-api-pls \
  --query id \
  --output tsv)
```

List pending private endpoint connections:

```bash
az network private-endpoint-connection list \
  --id "${PLS_ID}" \
  --query "[?privateLinkServiceConnectionState.status=='Pending'].{name:name,id:id}" \
  --output table
```

Approve each connection after verifying that its request belongs to the
controller-owned AFD origin. Its description starts with
`Fleet AFD private origin for fleet-afd-` followed by the owned profile hash:

```bash
az network private-endpoint-connection approve \
  --id "${PRIVATE_ENDPOINT_CONNECTION_ID}" \
  --description "Approve Fleet Gateway AFD origin"
```

Do not configure broad PLS auto-approval unless the platform security owner has
approved that trust boundary.

After submitting approval, observe the connection state and AFD/Gateway status;
the approval command succeeding does not mean the data path is ready.

### 5. Verify the private configuration

**Actor:** Fleet platform operator, network owner, or authorized ingress owner

**Targets:** Gateway API status in the Fleet hub, AFD resources, and member PLS
connections in Azure

```bash
kubectl --context "${HUB_CONTEXT}" \
  --namespace "${NAMESPACE}" get gateway store-private-global -o yaml

kubectl --context "${HUB_CONTEXT}" \
  --namespace "${NAMESPACE}" get httproute store-private-api -o yaml
```

Private Link approval diagnostics are independent of configured programming.
`ResolvedRefs=True` validates the supported backend reference; `Programmed=True`
validates the owned, matching, enabled configuration, not successful traffic.
Verify the configuration and separately approve/inspect the exact backend-side
connections and test application delivery:

- Gateway `Accepted=True`.
- Gateway `Programmed=True`.
- Listener `Programmed=True`.
- HTTPRoute parent `Accepted=True`.
- HTTPRoute parent `ResolvedRefs=True`.
- Every AFD origin uses Private Link.
- No public AFD origin was created for the ServiceImport.
- Gateway `status.addresses` contains the AFD endpoint hostname.

For HTTP and HTTPS, `Programmed=True` can describe a reduced-capacity graph:
eligible private members continue serving while other expected members are
excluded. Gateway/listener messages retain total excluded backend/member bindings
and bounded member/reason samples; additional details may be omitted to fit the
condition-message limit. HTTP diagnostics describe eligibility, not application
health or the additional HTTPS isolation guarantee. Deliberately zero-weight
members do not count as degraded capacity.

Do not wait for AFD origin approval or `deploymentStatus=Succeeded` as a substitute
for traffic/probe evidence. Probe the configured protocol with fresh request
identifiers, verify expected member responses and Host preservation, and inspect
actual health-probe behavior. A generated `azurefd.net` hostname needs no custom
domain `_dnsauth` record. WAF/security-policy association is not required for
Private Link/basic AFD routing, but is outside the current Fleet execution subset.

The [Microsoft Q&A customer report](https://learn.microsoft.com/en-us/answers/questions/5988188/azure-front-door-premium-deployment-stuck-at-notst)
also describes HTTP 200 despite `NotStarted`/Pending projections. Our own ILB/PLS
diagnostic independently reproduced working traffic with null approval; neither
observation promises universal propagation timing.

The DNS owner creates the public DNS record for `${APP_HOSTNAME}` only after
the Gateway reports its AFD hostname. Follow the controller's status and
instructions for DNS ownership and custom-domain validation.

## Configure per-cluster traffic weights

**Actor:** Application or traffic-management owner

**Target:** `ServiceExport` in each member cluster

The existing ServiceExport annotation controls traffic
between member-cluster origins:

```bash
kubectl --context "${MEMBER_CONTEXT}" \
  --namespace "${NAMESPACE}" annotate serviceexport "${SERVICE_NAME}" \
  networking.fleet.azure.com/weight=100 \
  --overwrite
```

Use:

- `HTTPRoute.backendRefs[*].weight` to split traffic between logical
  ServiceImport backends.
- `ServiceExport` weight to split traffic between member clusters behind one
  ServiceImport.

## Remove the configuration

**Actors:** Fleet platform operator or authorized ingress owner removes hub
routing; application team or Fleet placement controller removes member resources

**Order:** Fleet hub first, then member clusters

Delete hub routing resources before deleting member Services:

```bash
kubectl --context "${HUB_CONTEXT}" \
  --namespace "${NAMESPACE}" delete httproute --all

kubectl --context "${HUB_CONTEXT}" \
  --namespace "${NAMESPACE}" delete gateway --all
```

Wait for Gateway finalizers to finish deleting controller-owned AFD resources.
Then delete ServiceExports and Services from each member cluster. Externally
managed WAF policies are never deleted by the Gateway controller.

## Proposed HTTPS origins

**Status:** experimental, opt-in PR implementation; the revised hub-only policy
workflow still requires a separately approved live run. This section supersedes
the earlier member-policy/export/projection proposal.

AFD terminates client TLS using the generated endpoint's certificate, then opens
a separate verified TLS connection to the private member application. This is
not passthrough. Follow Azure's
[end-to-end TLS requirements](https://learn.microsoft.com/nb-no/AZURE/frontdoor/end-to-end-tls?pivots=front-door-standard-premium).
Client HTTPS alone does not establish that the origin connection is encrypted.

### Ownership and customer experience

| Actor | Required work |
|---|---|
| Application owner | Serve HTTPS and deliver/renew trusted certificates locally in each member; export matching Services as before |
| Hub operator | Agree the shared origin hostname with the application owner; create the hub BackendTLSPolicy, Gateway and HTTPRoute |
| Network/PLS owner | Grant scoped PLS approval permissions for member discovery, or manually approve exact requests that the member does not approve |
| Fleet | Reconcile the private HTTPS graph and status, without handling application private keys |

**BackendTLSPolicy exists only on the hub**, targeting the existing logical
ServiceImport in the same namespace. The application owner needs no member
policy CRD, policy permissions or TLS controller flag. The tradeoff is deliberate:
member-only policy self-service and member-local policy opt-out are deferred.
A hostname change requires a coordinated hub-operator policy update.

The shared policy is TLS configuration, not a certificate-readiness attestation
from each member. Applying it does not issue certificates, approve connections
or authorize ingress without a Gateway/HTTPRoute.

### Proposed setup order

1. Agree one precise, controlled origin DNS name and publicly trusted serving
   certificate requirements. The examples below use `store-origin.example.com`
   as a placeholder, not a name you can enroll. Confirm DNS SAN coverage,
   server usage, validity, full intermediate chain and AFD trust.
2. Deliver a matching certificate/private key to **each member workload** using
   the application's approved mechanism. Azure Key Vault with the
   [AKS CSI provider](https://learn.microsoft.com/azure/aks/csi-secrets-store-driver)
   is one independent option; configure identity, permissions, format and reload
   for that application. Fleet does not install CSI, request certificates,
   retrieve keys or grant Key Vault access. Separate member keys covering the
   same hostname are supported and preferable to shared production keys.
3. Configure each private application to serve TLS and export the same Service
   name/namespace. Retain the internal LoadBalancer/PLS annotations from
   [the HTTP setup](#1-create-an-internal-loadbalancer-service-and-pls-in-each-member-cluster),
   but select the HTTPS port explicitly:

   ```yaml
   # Member Service fragment; retain the internal LB/PLS settings and selector.
   spec:
     type: LoadBalancer
     ports:
       - name: https
         port: 443
         targetPort: 8443
         protocol: TCP
         appProtocol: https
   ```

   The workload must already listen on 8443 with the approved key/chain.
   Continue using ordinary matching ServiceExports and member
   `enablePrivateLinkOriginDiscovery=true`. Fleet aggregates the ServiceImport;
   do not manually populate its status. No TLS metadata/heartbeat or
   member BackendTLSPolicy is exported.
4. On the **hub only**, explicitly install the pinned standard policy CRD
   before enabling AFD reconciliation:

   ```bash
   kubectl --context "${HUB_CONTEXT}" apply --server-side \
     -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.4.0/standard-install.yaml
   ```

   The hub requires BackendTLSPolicy `v1` with policy read/watch and status-update
   permissions, not CRD-definition read access.
   Gateway API 1.4.0's standard bundle includes this stable policy. Existing
   experimental policies need a coordinated storage-version migration before
   replacing their CRD; follow the
   [hub upgrade guidance](../../charts/hub-gateway-controller-manager/README.md#opt-in-https-installation-and-upgrade).
   Preserve existing hub/member Fleet CRDs; no TLS-specific InternalServiceExport
   upgrade is needed.
5. Enable the hub chart's `afd.enabled=true`, preserving its existing image,
   cloud-config and resource-group settings. HTTP and HTTPS are both supported;
   there is no separate TLS capability switch.
   The binary equivalent is `--enable-afd=true`.
   AFD itself remains default-off. See the
   [hub installation contract](../../charts/hub-gateway-controller-manager/README.md#opt-in-https-installation-and-upgrade).
6. The hub operator applies the policy and routing below after confirming the
   ServiceImport exists with the expected HTTPS port/membership.
7. Approve the exact private connections and independently verify both TLS hops,
   probes, private origins and both-member delivery before handing off the URL.

### Hub policy and routing

Apply these resources in the hub's `store` namespace after the operator has
configured the existing `fleet-afd` GatewayClass. Member ServiceExports must
identify the same `store/store` logical service. Replace `store-afd-rg` with
the name of an existing customer resource group in the controller's subscription.

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: BackendTLSPolicy
metadata:
  name: store-origin-tls
  namespace: store
spec:
  targetRefs:
    - group: networking.fleet.azure.com
      kind: ServiceImport
      name: store
  validation:
    hostname: store-origin.example.com
    wellKnownCACertificates: System
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: store-https
  namespace: store
  annotations:
    networking.fleet.azure.com/afd-resource-group: store-afd-rg
spec:
  gatewayClassName: fleet-afd
  listeners:
    - name: https
      protocol: HTTPS
      port: 443
      tls:
        mode: Terminate
        options:
          networking.fleet.azure.com/afd-default-certificate: "true"
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: store-https
  namespace: store
spec:
  parentRefs:
    - name: store-https
  rules:
    - matches:
        - path:
            type: PathPrefix
            value: /
      backendRefs:
        - group: networking.fleet.azure.com
          kind: ServiceImport
          name: store
          port: 443
```

Use the generated AFD hostname, not a custom client hostname. This first subset
has one HTTPS listener, the root prefix and one logical backend/port; hostname
restrictions, filters, custom edge certificates/domains and
additional routing forms remain unsupported.
Listener-provided certificates and client-certificate authentication (mTLS) are
not implemented. Fleet rejects nonempty listener `tls.certificateRefs` and any
Gateway-wide `spec.tls`, including empty blocks, frontend client validation and
backend client certificates. Gateway API 1.4 moved client validation from the
listener to this Gateway-wide configuration.

Exactly one same-namespace policy must target the whole ServiceImport. Only a
precise hostname and `System` trust are supported: no wildcard policy hostname,
IP address, custom CA reference, SAN override, section or TLS options. A valid
wildcard **certificate SAN** may cover the chosen precise hostname.
Competing policies fail closed even when identical; there is no winner selection.

Fleet does not create, adopt, edit or delete the operator's policy spec. It writes
only the current Gateway's generation-aware ancestor status, preserving other
Gateways' and controllers' entries. Removing a route removes its stale Fleet
ancestry, not shared consumers' entries or the operator's policy.

### Verification and failure behavior

Inspect hub policy ancestor conditions, HTTPRoute/Gateway conditions, membership
and exact AFD configuration. Require HTTPS-only forwarding and probes, the policy
hostname for origin TLS/SNI, preserved incoming HTTP Host, certificate name
checking enabled, selected HTTPS port, and exact private bindings. No key belongs
in hub policy, MCS fields, AFD manifests, logs or diagnostic bundles.

For forwarded application requests, Fleet omits `originHostHeader` for HTTPS as
for HTTP to preserve incoming Host. The policy hostname controls TLS identity,
not HTTP Host rewriting. Configure member applications to accept the forwarded
Host independently of their origin certificate name.

`Accepted` describes policy configuration, and `Programmed=True` describes the
enabled matching graph; neither proves application certificate health or traffic.
AFD verifies certificate chain/name on TLS handshakes. Wrong-name, untrusted,
expired or incomplete chains must not be repaired by disabling validation.

### Fail-open and fail-closed behavior

Here, **fail-open** means retaining an existing enabled AFD configuration while
retrying an observation failure. It never means bypassing authorization,
certificate validation or private connectivity. **Fail-closed** means requesting
withdrawal of owned ingress for confirmed invalid configuration/authorization
and the HTTPS safety cases described below.

> **Current HTTPS policy: retry failed Kubernetes/ARM reads without an additional
> traffic-impacting AFD change solely because of that failure. Confirmed unsafe
> intent and graph-write failures retain guarded fail-closed handling.**

Failed reads are not evidence of revocation. This applies to observation errors,
including timeouts, throttling, transport errors and read permission failures,
without guessing retryability from error text. Return the original error and
retry; do not provision or publish fresh readiness from incomplete observations.
Existing traffic may continue until reads recover. Successful observations of
invalid intent remain different from failed observations.

The table assumes an existing owned endpoint and the named reconciliation phase.
Every suspension attempt remains subject to fresh identity/ownership checks and
the caller's context; errors before a guard is established need not trigger it.
All returned errors continue retrying indefinitely, using the
[isolation-aware backoff](#indefinite-retries-and-fail-closed-backoff) below.

| Failure scenario | HTTP origins | HTTPS origins |
|---|---|---|
| Kubernetes routing/inventory resolution or preparation/withdrawal revalidation fails, including a transient timeout or throttling error | Return the error and retry; the read error alone does not authorize suspension. Existing configuration may continue serving. | Same. Even an earlier invalid model does not authorize withdrawal when current revalidation fails. |
| ARM observation fails after provider request preflight, including a transient/read-only failure | Return the error and retry; do not suspend solely for the observation error. | Same, including reads during disabled staging, origin cleanup and suspension revalidation; do not attempt an additional fallback suspension. |
| ARM graph write fails or times out | Return the error and retry; the error alone does not trigger an additional suspension. A timed-out write may already have applied. | Attempt guarded suspension and retry; a timeout is not proof that the graph write failed to apply. |
| A current, same-generation Programmed result encounters a read failure during post-provider intent revalidation | Reject stale readiness and retry; no suspension solely for the read error. | Same. A later failed read cannot undo a write already submitted earlier in the reconciliation. |
| Post-provider revalidation successfully observes a changed HTTPS model for the same Gateway identity/generation | Discard stale readiness and reconcile current intent. | Revalidate the change and cleanup ownership, then attempt guarded suspension outside status conflict retries. A failed current read or recovered original intent prevents suspension. |
| Only the Kubernetes status patch conflicts or fails, with otherwise successful intent evaluation | Retry conflicts, and return remaining errors for retry; status persistence alone does not trigger suspension. | Same. A status-write error alone is not the post-provider intent-verification failure described above. |
| Hub BackendTLSPolicy is missing, invalid, competing or deleting | Not an HTTP backend authorization input. | Withdraw/suspend the affected HTTPS path; never replace it with HTTP. |
| Gateway is confirmed unprogrammable, no effective routes remain, or AFD inventory shows unsafe configuration | Withdraw/suspend owned ingress after applicable revalidation. HTTP is not fail-open for known-invalid intent. | Withdraw/suspend owned ingress after applicable revalidation. |
| AFD origin inventory observation returns pending | Wait/retry without suspending solely because inventory is pending. | Attempt suspension if the endpoint is enabled, because excluded-origin absence cannot be verified; already-disabled staging remains asynchronous. |
| Provider graph budget expires while the caller's context remains active | Return the deadline error for retry; no additional suspension solely for the timeout. | If an ARM read timed out, return the error without additional suspension. A graph-write timeout still triggers guarded suspension using a separate bounded budget limited by the caller's context. |
| Fresh Gateway identity, cleanup ownership, profile ownership or endpoint identity cannot be verified | Do not issue an unauthorized suspension write; return the error. | Same. Fail-closed intent never permits guessing ownership; existing traffic may continue. |
| Caller is canceled or its deadline expires before the suspension write | Stop further writes under that context and surface the error. | Same. The separate suspension budget cannot override caller cancellation/deadline. |
| Required endpoint-disable write is denied or fails | Surface the withdrawal error and retry; existing traffic may continue. | Same. Attempted fail-closed enforcement is not successful enforcement. |
| Disablement is pending, or ARM reports Disabled but edge propagation is incomplete | Do not claim immediate traffic cessation; verify negative traffic evidence. | Same. `SuspensionPending` and observed Disabled configuration are not instantaneous edge-enforcement proof. |
| Backend certificate is expired, untrusted or has the wrong name | Not applicable to the HTTP origin hop. | AFD rejects the affected TLS handshake; Fleet readiness is configuration evidence, not certificate-health proof. No HTTP fallback or disabled validation. |

HTTPS retains existing configuration during observation failures rather than
treating unknown state as confirmed unsafe state. This is not a transactional
snapshot or a bounded-staleness guarantee: revocations can be delayed for the
duration of a read outage. Independently confirmed unsafe intent still permits
guarded withdrawal after the reads needed to authorize it succeed.

Missing, invalid, competing or deleting hub policy withdraws/suspends the affected
HTTPS path rather than falling back to HTTP. The shared policy applies to the
logical backend, so deletion is **global**, not a per-member opt-out. Suspension
disables the whole owned endpoint and can interrupt otherwise valid peer routes.
Serving remaining eligible private members at reduced capacity is different:
HTTPS readiness requires excluded origins to be verified absent from the owned
origin inventory.

**Guarded suspension is not an unconditional or instantaneous traffic-stop
guarantee.** Controller-side checks require current Gateway identity/generation,
hub identity, controller class, current withdrawal intent and cleanup ownership. The provider independently
verifies profile ownership and endpoint identity before a disable-only write.
Unknown ownership never authorizes mutation. Some errors occur before the
suspension guard is established; failed ownership reads, caller cancellation or
failed ARM writes can also prevent suspension, leaving existing traffic running.
Suspension has its own bounded provider budget but still honors the caller's
cancellation/deadline. Enforcement failures remain explicit errors/retries.

`SuspensionPending` is not proof that disablement completed; `Suspended` means
Disabled configuration was observed in ARM, not that every edge stopped serving.
Azure propagation and in-flight requests are asynchronous; require sustained
negative traffic evidence, not an instantaneous-stop assumption. Subsequent
reconciles can reactivate ingress only through the normal verified graph
activation path.

AFD's health-based behavior is separate: when all origins are unhealthy, AFD can
try those unhealthy origins. This does not disable TLS certificate checks.
Probe failure is therefore not a substitute for withdrawing an unauthorized
origin or verifying its absence.

#### Indefinite retries and fail-closed backoff

**Transient failures retry forever while the controller is running: there is no
attempt limit or total outage deadline.** Backoff caps limit only the interval
between attempts, not how long recovery is attempted. Errors remain surfaced;
the controller does not abandon the Gateway or switch to an insecure fallback.

| Retry phase | Scheduled error retry |
|---|---|
| Initial guarded suspension for confirmed unsafe intent or a graph-write failure | Attempt in the failing reconciliation, before waiting for a retry; fresh authorization/ownership checks still apply. Read failures alone do not trigger this attempt. |
| Isolation unconfirmed: disable pending/failed, ownership or inventory cannot be checked, or no fresh Disabled/Absent observation | Exponential delays of 5, 10, 20, then 30 seconds; continue every 30 seconds indefinitely. |
| Recovery after this attempt observes the owned endpoint Disabled or its roots absent | Exponential delays starting at 5 seconds and capped at 30 minutes; continue every 30 minutes indefinitely once capped. |
| Non-error asynchronous provisioning or suspension progress | Existing 30-second polling with up to 20% jitter; not an error-backoff streak. |

Long recovery backoff requires fresh isolation evidence from each failed attempt,
including the provider's error-triggered safety suspension or post-provider
intent-revalidation suspension. `SuspensionPending` is insufficient. If a later
attempt cannot verify isolation, it resets to the short retry schedule.
Consequently, a long ARM outage that prevents confirming disablement can remain
on the 30-second cap; it is not automatically moved to 30-minute retries.
Kubernetes/ARM read failures without fresh isolation evidence also stay on the
30-second cap indefinitely, without requesting suspension solely for those reads.
Observed Disabled/Absent is ARM configuration evidence, not instantaneous
edge-traffic proof.

Backoff is per Gateway and never holds a reconcile worker asleep. Gateway and
dependency watch events can trigger reconciliation before a scheduled retry.
Successful reconciliation resets the error streak, as does a controller restart;
the next error starts at 5 seconds. Each attempt rechecks current intent and
ownership before provisioning or suspension; earlier disabled evidence is not
reused as authorization.

The provider's 30-second graph and separate suspension budgets apply **per
attempt**, not to the total outage. Caller cancellation still stops that
attempt's writes, and controller shutdown stops its queue; neither authorizes
traffic or changes the fail-closed policy.

### Useful private preflight, not AFD proof

From an authorized private client, retain the origin name for SNI/name checks
while connecting to the internal Service address:

```bash
curl --fail-with-body --show-error \
  --resolve "${ORIGIN_TLS_HOSTNAME}:443:${MEMBER_ILB_IP}" \
  "https://${ORIGIN_TLS_HOSTNAME}/"
```

Then test `https://${AFD_HOSTNAME}/` using normal system verification and fresh,
noncached request identifiers. Correlate responses with member-observed TLS/SNI
and real HTTPS probe logs; verify both members. HTTP requests must neither
deliver the application nor redirect. Do not use `-k`, replace AFD trust or
manually repair ARM state to obtain a pass. Private preflight alone does not
prove AFD trust or its Private Link path.

### Rotation, rollback and teardown

Same-name renewal is application-owned: deliver a trusted replacement chain/key,
reload the workload, and prove fresh AFD handshakes. For hostname rotation,
prepare dual-name certificates in every member first, then have the operator
update the single hub policy and verify new SNI/traffic before retiring old names.

A hostname change replaces all origin identities and temporarily suspends
ingress. Fleet observes Disabled state, stages replacements before deleting the
last old origin, and requires verified stale-origin absence and complete graph
checks before reactivation. Plan a maintenance window; do not assume seamless
rotation.

Do not change a live HTTP route to HTTPS in place or remove policy as an HTTP
rollback. Quiesce/withdraw the old path, observe owned cleanup, and prepare the
replacement explicitly. Before disabling AFD reconciliation or downgrading the hub, remove
HTTPS routing while the enabled controller can clean up. Wait for Gateway
finalizers and negative traffic evidence, then retire unused operator policies
and member workloads/keys separately. Shared identities, DNS, certificates and
unrelated Azure assets are outside Fleet cleanup.

### HTTP and HTTPS support and test selection

AFD reconciliation always supports both HTTP/80 and HTTPS/443 listeners.
`afd.enabled` / `--enable-afd` still default to **`false`**; enabling AFD requires
the hub BackendTLSPolicy `v1` API, policy indexes/watches, cache readiness and
policy-specific RBAC, even when every current listener is HTTP. Listener protocol,
not a capability flag, determines the backend protocol and TLS validation.

The former `enableOriginTLS` Helm value, `--enable-origin-tls` binary flag and
`ENABLE_ORIGIN_TLS` test variable are retired. Remove them from saved release
values, deployment arguments and test configuration. HTTP-only testing no longer
has a mode that omits the policy API. Members still need no policy CRD or TLS
controller flag, and application certificates remain application-owned.

#### HTTP-only test selection

Use HTTP/80 listeners and HTTP-serving origins. For standalone E2E runs, set
`ENABLE_AFD_PRIVATE_HTTPS_PROOF=false` to select HTTP proof without HTTPS
certificate fixtures. Keep the hub policy API installed; this selector does not
change controller capability, policy watches, readiness or RBAC.

There is no automatic conversion or HTTP fallback for HTTPS resources. Before
disabling AFD reconciliation or downgrading the hub, withdraw active routing and
observe owned cleanup while the controller is still running.

#### Test coverage and test selection

For standalone/local E2E runs with `ENABLE_AZURE_FRONT_DOOR=true`:

| Test mode | `ENABLE_AFD_PRIVATE_HTTPS_PROOF` | What it exercises |
|---|---|---|
| HTTP proof | `false` | HTTP provisioning and lifecycle on the same HTTP/HTTPS-capable hub, without HTTPS proof certificate fixtures. The policy API is still required. |
| HTTPS proof | `true` | HTTPS policy enforcement, origin TLS/SNI, forwarding/probes and isolation, with the required certificate fixtures and authorized live Azure environment. |

Local AFD runs default HTTPS proof selection to `true`; non-AFD runs default it
to `false`. The installer always installs the pinned hub policy CRD for AFD.
Manager-setup and Helm tests verify the required policy dependency/RBAC;
listener tests verify both protocols without capability opt-in.

AFD CI requires HTTPS proof and has no TLS opt-out parameter. Selecting local
HTTP proof is not an escape hatch for making HTTPS CI pass without testing HTTPS.
Offline tests do not establish Azure certificate trust, permissions or delivery.

The [engineering proposal and test matrix](../design/gep-1748-https-origins-proposal.md#e2e-testing-requirements)
and [fixture runbook](../../test/https-origins-certificates.md) separate offline
validation from authorized live proof. Earlier member-policy live results do
not validate this revised hub-only lifecycle.

## Related design documents

- [GEP-1748 Gateway API for Fleet Global Ingress](../design/gep-1748-gateway-api.md)
- [GEP-1748 Gateway API Implementation Plan](../design/gep-1748-implementation-plan.md)
- [HTTPS origins proposal](../design/gep-1748-https-origins-proposal.md)
- [Exporting Services](../concepts/ExportingService/README.md)
