# Proposal: End-to-end TLS with HTTPS private origins for GEP-1748

**Status:** experimental AFD implementation on this PR branch, not a released
or production-certified capability. The first iteration uses **BackendTLSPolicy
only on the Fleet hub**. The earlier member-policy/export/projection design is
superseded.

The [customer workflow](../howtos/gateway-api-afd-configuration.md#proposed-https-origins)
is the operational counterpart to this proposal. Azure's
[end-to-end TLS reference](https://learn.microsoft.com/nb-no/AZURE/frontdoor/end-to-end-tls?pivots=front-door-standard-premium)
defines the two independent TLS connections and origin certificate requirements.

## Goal and boundaries

Extend the merged GEP-1748 private HTTP origin path with:

- Client HTTPS to the generated Azure Front Door Premium endpoint, using AFD's
  implementation-managed edge certificate.
- AFD HTTPS to member applications through Private Link, their existing PLS and
  internal load balancers, using publicly trusted application certificates.
- Explicit hub-operator TLS configuration, strict origin name/chain checking,
  HTTPS health probes and no HTTP fallback.

This is TLS termination and re-encryption, not TLS passthrough. The member
origins remain private; the AFD edge is public. AFD Standard, public origins,
custom client domains/certificates, mTLS, private/custom CAs and per-member TLS
identities are outside this first iteration. Existing supported routing limits
remain: one listener, root prefix, one logical backend/port, no hostname
restrictions or filters in the executable subset. Optional existing WAF
association is implemented separately; see
[Optional WAF](gep-1748-gateway-api.md#optional-waf).

## Selected customer contract

| Actor | Configuration and ownership |
|---|---|
| Application owner | Member-local serving certificate/key and reload lifecycle; HTTPS workload, internal LoadBalancer Service and matching ServiceExport in each participating cluster |
| Hub operator | GatewayClass, HTTPS Gateway, HTTPRoute and one BackendTLSPolicy targeting the logical Fleet ServiceImport |
| Network/PLS owner | Private connectivity and explicit connection approval, unless separately authorized automation is configured |
| Fleet | Discovers private origins, resolves current hub policy, reconciles the owned AFD graph, and writes status; never provisions or reads application serving keys |

The application owner and hub operator agree one precise origin hostname before
enabling ingress. Every participating workload must present a certificate whose
DNS SAN covers that name, with valid server usage, validity and a chain trusted
by AFD. Members may use different keys/certificates covering the same identity.
Domain ownership and certificate issuance/delivery are application/platform
responsibilities, not effects of applying a policy.

Only the hub installs Gateway API v1.4.0's standard BackendTLSPolicy CRD,
served as `gateway.networking.k8s.io/v1`. A same-namespace operator policy
targets `networking.fleet.azure.com/ServiceImport`:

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
```

`store-origin.example.com` is a placeholder for an approved, publicly certifiable
name, not an available fixture. Do not use a Kubernetes `.svc` name or IP address.
A wildcard certificate SAN may cover the chosen hostname, but the **policy
hostname itself must be precise**, not a wildcard.

Exactly one applicable policy is required. Multiple policies targeting the
backend are rejected even if their settings agree; Fleet does not select by
creation time/name or delete a competing policy. The supported policy has one
whole-resource target, `System` trust, no section, custom CA references,
subject-alternative-name overrides or implementation TLS options. Policies in
other namespaces or targeting another resource do not authorize this backend.
Policy status is diagnostic, never authorization.

There are no member BackendTLSPolicy resources, policy export annotations,
TLS metadata/heartbeats in InternalServiceExport, generated hub policy or
policy-based per-member eligibility voting. Member-only policy self-service and
member-local policy opt-out are deferred. Removing the shared hub policy
withdraws HTTPS for the logical backend, not one member.

## MCS API shape and compatibility invariants

Matching Service/ServiceExport names and namespaces retain their existing logical
service identity. Fleet's ServiceImport is in `networking.fleet.azure.com`, with
ports in status; this proposal neither replaces it with an upstream MCS resource
nor adds public TLS/certificate fields.

Member Service ports explicitly declare `appProtocol: https` and agree with the
selected ServiceImport port. Normal export conflict checks, source Service UID,
reserved member namespaces and complete private-origin inventory checks remain.
Incomplete or unattributable secure inventory cannot authorize a partial
backend. Existing discovery exclusions can reduce capacity only through the
existing exact-origin isolation/withdrawal path; a TLS policy does not override
membership, ownership or connectivity checks.

The hub policy supplies **configuration**, not proof that every member is serving
a current certificate. AFD enforces certificate trust and hostname verification
during TLS handshakes. AFD may send traffic to unhealthy origins when all origins
are unhealthy; probe failure alone is not administrative origin isolation.

## AFD mapping and reconciliation

The generated AFD hostname serves HTTPS using the implementation-managed edge
certificate, selected explicitly by the Gateway listener option
`networking.fleet.azure.com/afd-default-certificate: "true"`.
Listener `certificateRefs`, Gateway-wide `spec.tls` (including client-certificate
validation and backend client certificates), and custom edge hostnames are
rejected, not silently ignored. Gateway API 1.4 places client validation under
`spec.tls`, not the listener.
No member private key is copied to the hub or AFD.

| Setting | Required HTTPS behavior |
|---|---|
| Client listener | HTTPS/443 only, no HTTP forwarding or redirect |
| Route forwarding | HTTPS only; never `MatchRequest` or HTTP fallback |
| Origin port | Selected member HTTPS Service port |
| Origin name/SNI | Precise shared policy hostname |
| Origin HTTP Host | Preserve incoming request Host; omit `originHostHeader` |
| Certificate name check | Enabled |
| Origin-group health probe | HTTPS with the supported probe path/method |
| Connectivity | Exact owned Private Link/PLS binding and internal origin |

The policy hostname supplies origin TLS/SNI and certificate identity, not an
HTTP Host rewrite. Member applications must accept the forwarded request Host
independently of the certificate name used for the origin TLS connection.

The resolver reads current policies and complete inventory, including uncached
reads for provider authorization. The normalized backend binds the target
ServiceImport UID and hub policy UID/generation to that snapshot. Policy status
updates do not change this authorization token. Existing pre-/post-write
authorization detects policy replacement, configuration changes and deletion.
Errors are surfaced; unknown reads do not authorize stale writes or HTTP.

Fleet writes generation-aware BackendTLSPolicy ancestor status for the Gateway
being reconciled, using real attachments, optimistic locking and the API's
ancestor limit. Indexed cached inventory scopes status work to relevant routes,
target policies and previously published ancestors; each backend condition is
evaluated once per pass. This diagnostic cache does not replace uncached
provisioning authorization. Other Gateways' and controllers' ancestor entries and
the operator's spec/metadata/ownership are preserved. Missing targets, invalid
configuration and conflicts are not accepted.
When the final route disappears, Fleet removes its stale ancestor status but
does **not** delete the operator's policy.

Missing, invalid, competing or deleting policy cannot become an HTTP backend.
The existing owned-route suspension/withdrawal path removes delivery authority;
enforcement failures remain explicit errors and retry rather than claiming
traffic has stopped. Reconfiguration and Azure edge propagation are asynchronous:
status publication is not an instantaneous revocation guarantee.
Failed Kubernetes/ARM reads return reconciliation errors and retry without an
additional traffic-impacting AFD mutation solely because of the failed read.
This includes hub route/namespace reads, preparation/withdrawal revalidation,
ARM inventory/staging/cleanup reads, and post-provider status evaluation.
Existing traffic may continue during the outage; incomplete observations do not
authorize provisioning or fresh readiness. A later failed read cannot undo an
earlier write, and Kubernetes/ARM reads are not an atomic snapshot.
Successfully observed pending origin inventory still triggers guarded suspension
of enabled HTTPS ingress; safely disabled staging remains asynchronous.
A missing or changed HTTPS model after a successfully Programmed result for the
same Gateway UID/generation is a confirmed intent change. Revalidate that change
and ownership before suspension; failed current reads or recovered original
intent prevent withdrawal. Post-provider suspension runs outside status conflict
retries and does not depend on successful status persistence. Graph-write
failures, including ambiguous write timeouts, retain guarded safety suspension.
An owned-but-unready profile also requires checking endpoint isolation, and a
busy stale-origin operation cannot stand in for origin removal. Fresh provisioning
without an endpoint remains asynchronous.

The customer howto separately documents
[fail-open versus fail-closed behavior and enforcement limits](../howtos/gateway-api-afd-configuration.md#fail-open-and-fail-closed-behavior)
and the
[unconditional HTTP/HTTPS support and test selection](../howtos/gateway-api-afd-configuration.md#http-and-https-support-and-test-selection).

Reconciliation errors retry indefinitely, with no attempt limit or overall
outage timeout. Guarded suspension for confirmed unsafe intent or write errors
remains immediate; failed reads alone no longer trigger it. Error backoff
starts at 5 seconds and caps at 30 seconds while isolation is unconfirmed; only
freshly observed Disabled/Absent evidence permits exponential recovery delays
capped at 30 minutes. Losing that evidence resets short retries. Normal
asynchronous progress retains 30-second polling with 20% jitter, watch events
remain prompt, and successful reconciliation resets the error streak. See the
[retry phase table and enforcement limits](../howtos/gateway-api-afd-configuration.md#indefinite-retries-and-fail-closed-backoff).

Gateway `Programmed=True` and endpoint publication describe the matching,
enabled, provisioned graph. They do not prove Private Link approval, certificate
readiness, edge convergence or actual delivery. These must be independently
observed.

For both HTTP and HTTPS, degraded readiness retains aggregate excluded
member/backend binding counts,
with bounded per-backend member samples. Additional backend details may be
omitted to keep Gateway and listener condition messages within schema limits.
HTTP reports eligibility diagnostics without changing member selection; only
HTTPS includes the additional verified-member-isolation qualifier. Missing HTTP
exports may reflect aggregation delay and remain skippable; HTTPS still rejects
incomplete inventory. Deliberately zero-weight members are not degradation.

## Installation, migration and operations

HTTP and HTTPS are always supported when AFD is enabled; AFD itself remains
default-off. AFD-disabled startup has no TLS dependency. AFD-enabled startup
registers the typed BackendTLSPolicy `v1` indexes and informer unconditionally.
As with other Gateway APIs, unavailable `v1` blocks normal setup or initial cache
synchronization, and failed policy list/watch requests cannot satisfy cache
readiness. No CRD-definition read permission is required. HTTP-only test hubs
also require the policy API; HTTP listeners are not converted into HTTPS.

Members retain only existing private-origin discovery. They need no TLS flag,
policy CRD/watch/RBAC, TLS transport schema upgrade or hub CRD-read grant.
Hub policy RBAC is `get/list/watch`, plus status `get/update/patch`; no policy
spec create/update/delete or application Secret/Key Vault access is added.
See the [hub chart](../../charts/hub-gateway-controller-manager/README.md#opt-in-https-installation-and-upgrade).

Do not flip a live HTTP backend into HTTPS or disable AFD reconciliation while
HTTPS resources remain active. Quiesce and withdraw the old route, observe
cleanup, prepare member TLS, then apply the HTTPS configuration. For hostname
rotation, deploy certificates covering both old and new names everywhere before
the operator updates the **one hub policy**. Verify new SNI and fresh traffic
before retiring old coverage. Same-name certificate renewal is member-owned and
does not require a policy update.

Hostname changes replace origin identities. Complete replacement temporarily
suspends ingress: Fleet observes the endpoint Disabled, stages replacement
origins before pruning the last stale origin, and verifies stale absence and the
complete supported graph before reactivation. Plan for interruption; neither
dual-name certificates nor an accepted policy make rotation zero-downtime.

During teardown, remove hub routing and wait for owned AFD cleanup before
removing member workloads/certificates. The operator separately retires policies
when no consumers remain. Shared DNS, certificates, identities and unrelated
Azure resources are never deleted by Fleet.

## E2E testing requirements

AFD E2E runs select the installed-controller HTTPS fixture by default.
`ENABLE_AFD_PRIVATE_HTTPS_PROOF` defaults to AFD enablement. Set it to `false`
for local HTTP-only proof without changing the hub's HTTP/HTTPS support or
removing the policy API requirement. This is a local testing override;
AFD CI requires HTTPS and exposes no TLS opt-out parameter. CI resolves the
latest certificate backing-secret version once at preflight and reuses that
exact version throughout the job. Non-AFD runs remain unaffected.
See the [certificate fixture runbook](../../test/https-origins-certificates.md)
for approved DNS/public certificate inputs, secure runner download, member-only
Secrets and exact commands. No live setup/test/cleanup is authorized by this
proposal; subscription, resource group and operation scope need explicit approval.

| Scenario | Required evidence |
|---|---|
| Hub-only installation | Policy CRD and watch only on hub; ordinary member exports; least-privilege hub read/status RBAC |
| Positive private TLS | Exact private bindings/approvals, verified edge HTTPS, both-member delivery, member-observed TLS/SNI and real HTTPS probes |
| Hub policy changes | Current UID/generation observed after valid hostname changes; deletion, invalid settings and duplicates fail closed without member metadata |
| Custody and trust | No hub serving keys or verification bypass; wrong-name, expired, untrusted and incomplete-chain fixtures fail appropriately |
| Withdrawal and cleanup | No HTTP forwarding/redirect, sustained negative HTTPS evidence after hub-policy deletion, owned cleanup and unchanged baseline MCS membership |
| Lifecycle and isolation | Existing source discovery, member removal, private-origin drift and ownership failures retain exact isolation or explicit withdrawal/error behavior |
| Rotation/recovery | Same-name renewal, dual-name migration, policy recreation and controller restart tested without stale authority or unrelated deletion |
| Outage retry scheduling | Failed reads retry without additional uncertainty-triggered suspension; confirmed unsafe intent/write failures retain guarded suspension; short unconfirmed-isolation retries and isolated recovery capped at 30 minutes continue indefinitely; success resets and watch events bypass the delay |
| HTTP compatibility | AFD-disabled startup/install without policy CRD; AFD-enabled HTTP-only hubs retain the policy dependency and explicit HTTP listener behavior |

Offline tests cover resolver/controller/model/provider contracts, real envtest
admission/watches, chart/install behavior and fixture safety. Compiling a live
fixture is not a successful live run. Record failures/skips and missing
failure/rotation cases rather than claiming the entire matrix passed.

Historical run `195222105` at `280a619` passed its selected HTTPS spec using the
**superseded member-policy design**. The overall classic build result was
`PartiallySucceeded`. It is useful TLS data-plane evidence, but does **not**
validate this hub-only policy lifecycle. A new approved live run remains required.

## Alternatives and deferred decisions

Member Service-targeted policies with export/projection/freshness machinery were
removed from this first iteration to simplify ownership, installation and the
customer workflow. They may be reconsidered as a separate proposal with explicit
member authority/revocation semantics, not silently inferred from certificate
health. Per-member identities, custom trust, multiple TLS ports, client custom
domains and additional Gateway API policy features remain separate work.

## References

- [Merged GEP-1748 design](gep-1748-gateway-api.md)
- [Customer HTTPS workflow](../howtos/gateway-api-afd-configuration.md#proposed-https-origins)
- [AFD end-to-end TLS](https://learn.microsoft.com/azure/frontdoor/end-to-end-tls?pivots=front-door-standard-premium)
- [AFD Private Link to internal load balancers](https://learn.microsoft.com/azure/frontdoor/standard-premium/how-to-enable-private-link-internal-load-balancer)
- [Pinned Gateway API BackendTLSPolicy types](https://github.com/kubernetes-sigs/gateway-api/blob/v1.4.0/apis/v1/backendtlspolicy_types.go)
