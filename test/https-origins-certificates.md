# First-party certificate fixtures for end-to-end AFD TLS

**Status: experimental fixture; revised hub-only policy proof not yet live-verified.**
Use this guide with the [engineering scenario matrix](../docs/design/gep-1748-https-origins-proposal.md#e2e-testing-requirements)
and [E2E environment guide](README.md). Obtain explicit authorization for the
subscription, resource group, Kubernetes contexts, certificate/DNS operations
and create/test/cleanup scope before provisioning anything. No live operations
are authorized by this document.

The installed-controller fixture is selected by default for AFD E2E runs and
uses the `afd-private-https-proof` label. Non-AFD runs do not select it. Set
`ENABLE_AFD_PRIVATE_HTTPS_PROOF=false` for an HTTP-only proof run without
changing controller capability or removing its policy API dependency.
The fixture exercises system-verified edge
HTTPS, member TLS/SNI and real probe logs, exact Private Link approvals, no HTTP
fallback/redirect, both-member delivery, operator hub-policy deletion,
sustained withdrawal, deterministic WAF blocking and owned cleanup. Setup
automatically creates two run-scoped Premium Prevention WAF policies and grants
the hub identity access on those policies only. The test attaches the first, verifies
normal traffic plus exact custom 403 blocking at root-level and nested paths,
then changes its live blocking rule without editing the Gateway and verifies
that the new path blocks while the old path reaches the application. It switches
the Gateway to the second policy and requires the inverse traffic behavior,
the exact new ARM association, and the same AFD hostname. Each phase requires
one minute of allowed/blocked evidence. Gateway cleanup must preserve both
detached policies. Shared harness cleanup then deletes both verified run-owned
WAF policies after associations are gone. These new update/switch phases have
not yet been verified in a live run.
No existing WAF policy or new user-supplied policy ID is required.
Include WAF provisioning/costs, association, scoped RBAC and deletion in the
approved live scope; see the [HTTPS E2E guide](README.md#installed-controller-private-https-proof-prepared-not-live-verified).
This is not
a claim that the entire engineering scenario matrix has been proven live.

## Observed live validation

On 2026-12-08, Azure CI run `195222105` at commit `280a619` exercised the
**superseded member-policy design**:
the selected `afd-private-https-proof` spec passed, with 1 of 45 specs run and
44 skipped. It verified exact Private Link approvals, the enabled HTTPS graph,
both TLS hops and member probe evidence, no HTTP fallback, sustained isolation
after one member's annotation-only opt-out, all-ineligible withdrawal and owned
cleanup. Agent logs were published and the pipeline resource cleanup completed.
The overall classic build result was `PartiallySucceeded`, not a clean
full-pipeline success.

The HTTPS suite, including fixture cleanup, took about 81 minutes 31 seconds;
the full pipeline took about 2 hours 21 minutes. These are single-run
observations, not a propagation SLA or a guarantee for future runs.
This proof does not certify the full failure/rotation scenario matrix or
production readiness. It predates the subscription/hostname run-parameter
wiring and does not validate that later CI change or the revised hub-only
policy lifecycle. A new approved live run is required for the current design.

## Executable fixture interface

After obtaining scope approval, use the existing E2E environment with candidate
images. Supply `ENABLE_AZURE_FRONT_DOOR=true`,
`ENABLE_AFD_PRIVATE_HTTPS_PROOF=true`, `AZURE_SUBSCRIPTION_ID`,
`AZURE_RESOURCE_GROUP` and the normal verified hub/member contexts.
HTTPS proof defaults to AFD enablement and can be deselected for local
HTTP-only testing with `ENABLE_AFD_PRIVATE_HTTPS_PROOF=false`. HTTP and HTTPS
support remain unconditional whenever AFD reconciliation is enabled.
The existing
install script installs the pinned standard policy CRD **only on the hub**
before enabling AFD reconciliation. Members retain private-origin discovery;
they require no policy CRD, TLS flag, TLS transport schema or hub-schema reads.
The script grants no AKV/Secret access to the controllers.

Supply these environment variables; **all values are identifiers, not secrets**:

| Variable | Required value |
|---|---|
| `ORIGIN_TLS_HOSTNAME` | Approved precise DNS SAN shared by the members |
| `ORIGIN_TLS_NAMESPACE` | Fresh, preauthorized `https-proof-*` namespace, absent from hub and both members |
| `ORIGIN_AKV_NAME` | Download wrapper: existing Azure Key Vault name, not its URL |
| `ORIGIN_AKV_CERT_NAME` | Download wrapper: backing-secret name containing the exportable key and full chain |
| `ORIGIN_AKV_CERT_VERSION` | Download wrapper: required exact 32-hex-digit **backing-secret** version; CI resolves its `latest` parameter before invoking the wrapper |
| `ORIGIN_CERT_CHAIN_FILE` | Go runner: absolute path to the protected PEM leaf/intermediate chain; generated by the wrapper |
| `ORIGIN_KEY_FILE` | Go runner: absolute path to the protected matching PEM private key; generated by the wrapper |

No PEM, PFX password, client secret or token belongs in environment-variable
values, command arguments, logs or the checkout. File paths are not key contents.
The runner accepts only regular owner-only files, each at most 1 MiB, and checks
the key pair and DNS SAN before creating fixture resources.

Azure Pipelines AFD jobs resolve `originCertificateSecretVersion=latest` once
at preflight, validate that exact version's private key before setup, and publish
the resolved version for later steps. Explicit exact-version overrides remain
supported. A certificate rotation is picked up by the next job; preflight and
fixture download never intentionally select different versions within one job.
No private material is saved or printed during preflight. HTTPS tests separately
use `bash test/scripts/origin-tls-e2e.sh` inside the authenticated test task.
The wrapper downloads the exact pinned version with the existing service
connection, extracts the key-associated leaf before appending the CA certificates,
and converts the complete chain and key into mode `0600` files in a
private mode `0700` agent-temporary directory, then invokes `make e2e-tests`.
Staging inside the checkout or log-artifact directory is rejected. Exit and
INT/TERM traps remove only these generated files/directory, including on failure;
abrupt agent loss relies on disposable agent cleanup. No key files are carried
across pipeline tasks or through provisioning.
See the [CI preflight](README.md#afd-certificate-access-preflight-in-azure-pipelines).

Before invoking the tests, the wrapper logs only the extracted leaf's public
subject, issuer, validity dates, SHA-256 fingerprint and subject alternative
names, alongside the configured `ORIGIN_TLS_HOSTNAME`. It does not dump PEM,
PKCS12 or private-key contents. If hostname validation fails, compare the DNS
SANs in this diagnostic with the configured concrete hostname. A wildcard SAN
such as `*.example.com` covers `origin.example.com`, not `a.origin.example.com`
or `example.com`; a Common Name alone is insufficient. Keep the approved origin
identity and certificate aligned rather than selecting an arbitrary SAN or
disabling validation.

Set `afdOnly=true` in the existing pipeline to run only AFD jobs. HTTPS support
and proof are required in AFD CI; the pipeline has no TLS opt-out parameter.
Use the local proof selector for HTTP-only testing. Supply
`azureSubscriptionId` and `originTLSHostname` as run parameters, or leave their
`use-pipeline-variable` defaults to reuse saved non-secret `AZURE_SUBSCRIPTION_ID`
and `ORIGIN_TLS_HOSTNAME` pipeline variables, as described in the
[pipeline instructions](README.md#afd-https-in-the-existing-azure-pipeline).
Only the existing runner/service connection needs AKV secret-read permission
and network access. No serving-identity tenant/client/name/resource-ID variables,
identity ARM reads, federated credentials, CSI provider, OIDC issuer or Workload
Identity provisioning are required. No identity or Key Vault permissions are
added or changed.

For an explicitly approved local run, use the same wrapper from the repository
root with an already authorized Azure CLI session and temporary storage outside
the checkout/artifacts. An approved owner can instead provide protected
certificate/key files and invoke `bash test/scripts/run-e2e.sh` directly;
there is no automatic delivery, identity, protocol or trust fallback.

The Go fixture refuses existing namespaces, then creates immutable
`kubernetes.io/tls` Secrets named `origin-serving-tls` only in the fresh member
namespaces. It never copies the Secret into the hub. Pods mount `/tls/tls.crt`
and `/tls/tls.key` read-only with mode `0400`, without Kubernetes API tokens or
Azure credentials. This fixture's Python process runs as root; a non-root
application needs deliberately configured file ownership/access.
Keys now intentionally enter member-cluster Kubernetes Secret storage; restrict
namespace/Secret RBAC and retain platform encryption safeguards.
The customer [application-delivery workflow](../docs/howtos/gateway-api-afd-configuration.md#proposed-setup-order)
remains an independent application-delivery option, not this fixture's mechanism.

The proof selects only the HTTPS label, retaining traffic/probe/withdrawal
checks. It never renders private material or changes/deletes AKV objects.
Retention mode is rejected; UID-precondition cleanup removes only namespaces
created by this run and the owned Gateway/profile.

The fixture creates one operator-authored policy on the hub, targeting the
ServiceImport, and later deletes it with a UID precondition. It requires the
Gateway to become unprogrammed with no published address and one uninterrupted
minute of valid blocked-HTTPS observations within the existing 45-minute
convergence phase. An invalid observation resets the interval. A transient
request/TLS failure is not accepted as withdrawal proof. There is no member
policy opt-out phase in this first iteration.

Compile without live operations using
`go test -tags=e2e ./test/e2e -run '^$'`. This does **not** run the proof.
Offline configuration/mount tests are
`go test ./test/fixtures/origintls ./test/scripts`. Certificate validation tests
are `python3 -m unittest discover -s test/e2e/fixtures -p 'test_*.py' -v`
(Python 3 and OpenSSL required); generated local CA/certificates are disposable
unit-test data, never positive live fixtures.

## What the first-party test owner must obtain

| Fixture | Owner and required result |
|---|---|
| Client-facing hostname/certificate | Platform operator supplies the observed generated AFD HTTPS URL. Azure provides/renews its edge certificate; do not request an origin certificate for an `azurefd.net` name. |
| Origin SNI hostname | Test/DNS owner reserves a precise DNS name under an approved, controlled domain. `store-origin.example.com` is documentation only, not a name you can enroll. |
| Member 1 serving certificate/key | Approved certificate owner supplies a publicly trusted server certificate with that DNS SAN and its matching application-usable private key. |
| Member 2 serving certificate/key | This disposable fixture copies one approved pinned AKV key pair into each member's local TLS Secret. Production applications should prefer separate member keys for the same DNS identity. |
| Renewal and negative fixtures | Certificate/test owners plan permitted issuance, reload, rotation and isolated failure cases before the run. |

Keep the public repository free of real tenant/subscription/service identifiers,
internal enrollment instructions, internal DNS names, certificate request
records, private keys, PFX files, rendered Secrets and credentials. Use the
authorized internal run record for actual identities, enrollment references,
owners and custody evidence; never record key material there either.

## 1. Reserve an origin name, not a public application endpoint

1. Ask the first-party service's DNS/certificate owner for a dedicated,
   non-sensitive test name in an approved domain for the target cloud. Record
   the owning service, authorized requester, renewal contact and retirement
   date in the internal run record.
2. Obtain authorization to enroll that exact DNS SAN and to perform the
   issuer's domain-control validation. Domain ownership, issuer authorization
   and access to a member namespace are different permissions.
3. Use a publicly certifiable DNS name, not a Kubernetes `.svc` name, private
   IP address, invented suffix or the generated AFD endpoint name. Public
   certificate issuance can disclose the name through certificate transparency.
4. Arrange the approved domain-control validation method, such as DNS-based
   validation where the issuer supports it. A public validation record does
   not require exposing the application. Do not publish a public member
   LoadBalancer or add a public origin to complete issuance.
5. Agree this identity with the hub operator, who creates one same-namespace
   BackendTLSPolicy targeting the logical Fleet ServiceImport. Application
   owners configure member HTTPS serving and ordinary ServiceExports, not
   member policies. The operator owns shared hostname/System trust and the
   Gateway/HTTPRoute ingress authorization. Policy alone creates no ingress.

AFD's exact Private Link/PLS association supplies private connectivity. The
origin hostname supplies TLS SNI/name validation; neither a DNS record nor
domain enrollment alone proves that private path. Verify the supported
DNS/Private Link combination in the live test.

## 2. Obtain an approved publicly trusted certificate

### Can first-party testers use OneCert?

**Only through an authorized enrollment path that issues an AFD-trusted public
server certificate.** Do not assume a certificate is suitable because it was
obtained through OneCert or is trusted on a corporate workstation. An internal
enterprise-CA chain is not a valid positive fixture for this proposal.

The first-party certificate owner must use the current internal OneCert/domain
registration and enrollment runbooks to:

1. Verify/register the controlled domain and authorize the owning service and
   requesting identity for that namespace.
2. Select an approved public-CA server-TLS enrollment profile, not an internal
   CA or client-authentication-only profile. Confirm the resulting root is
   allowed by AFD's current trust requirements, not merely by local policy.
3. Request the exact DNS SAN, server-authentication use and an approved key
   algorithm/size. For identity-rotation tests, prearrange certificates covering
   both the old and new names in every participating member.
4. Choose approved key custody and workload delivery before enrollment. This
   example application needs access to a usable certificate/private-key pair;
   a downloadable public `.cer` file alone cannot configure its TLS server.
5. Complete issuer validation, retrieve the leaf/intermediate chain and arrange
   authorized private-key delivery to the application. Record issuance,
   expiry/renewal, delivery/reload and teardown owners.

OneCert-specific portal URLs, issuer/profile identifiers and internal access
procedures are deliberately not reproduced in this public repository. Resolve
them with the service's certificate owner using the authoritative internal
runbook. If that path cannot supply a public chain or approved key delivery,
record the fixture as blocked; do not select an internal issuer or bypass
certificate checks just to make the test run.

### Key Vault/CSR and key delivery considerations

Use the organization's supported enrollment integration where available. For
an approved external-signing workflow, [Key Vault CSR creation and merge](https://learn.microsoft.com/azure/key-vault/certificates/create-certificate-signing-request)
supports generating a key/CSR, having the authorized CA sign it and merging
the signed chain back with the original key. A CSR/public certificate contains
no private key; sending a CSR to the approved issuer does not mean sending
the private key. A non-integrated issuer does not provide automatic renewal
merely because the certificate is stored in Key Vault.

If policy permits export for this disposable fixture, use the existing approved
runner identity to read the certificate's **backing secret**, not just the
public certificate. [Key Vault certificate export](https://learn.microsoft.com/azure/key-vault/certificates/how-to-export-certificate)
requires an exportable key and authorized secret access. The CI wrapper retrieves
the Base64 PKCS12 secret and extracts the PEM key and complete chain for member
TLS Secret creation. Public certificate/key components are not a usable serving
key pair. See [certificate components](https://learn.microsoft.com/azure/key-vault/certificates/about-certificates).
Non-exportable/HSM-backed keys cannot be made exportable by this fixture. If export is
prohibited, mark this fixture blocked rather than weakening key policy or
giving Fleet controllers Key Vault/private-key access.

## 3. Validate before deploying

Before the run, the certificate owner verifies issuance, DNS SAN, server usage,
expiry and full chain against AFD's current allowed roots through the approved
certificate-management process. Runner export is restricted to the explicitly
approved disposable fixture described above, not a general validation requirement.

After Secret mounting, but **before binding its serving listener**, the Python
application loads the key and chain and performs an in-memory server/client TLS
handshake using its system trust store, hostname verification with SAN rather
than CN fallback, and server-authentication checks. This verifies the actual
loaded key/chain without an external listener or copying it out of the pod.
It requires at least seven days remaining validity. Wrong name, bad trust,
missing/mismatched key, expired/near-expiry certificate or unsuitable server
usage prevents startup. There is no production custom-trust/verification bypass.
Pod-local trust is still a preflight, not proof of AFD trust; the real AFD
traffic/probe assertions remain required.

This server loads the certificate only at startup, and this fixture's Secret is
immutable. Do not change the pinned version during the basic proof. Use a fresh,
approved fixture for another version. Renewal/hot reload and the full negative matrix remain separate,
explicitly authorized exercises.

## 4. Deploy and prove both TLS connections

Prepare the approved runner download and member-only TLS Secret delivery above.
The independent [proposed customer setup](../docs/howtos/gateway-api-afd-configuration.md#proposed-setup-order)
allows application-owned delivery such as CSI; do not combine that mechanism
with this executable Secret fixture.
The application actor needs member workload/Secret permissions, not policy
permissions. The platform operator owns the single hub BackendTLSPolicy,
Gateway/HTTPRoute authorization and endpoint handoff. Fleet writes only its
own policy status, never policy spec or ownership. Inspect current hub policy
UID/generation, real Gateway ancestry, complete source inventory and exact
private bindings. Missing/invalid/competing policy must withdraw HTTPS globally;
it is not a per-member revocation signal. Offline tests cover policy updates,
duplicates, invalid settings and deletion. The installed live fixture currently
covers deletion, not the entire failure/rotation matrix.
Runtime certificate failures remain separate from controller-observed policy
errors; health-probe failure alone does not administratively isolate an origin.
Do not copy the member key into the hub, AFD or public MCS fields.

Before going through AFD, use the [private preflight](../docs/howtos/gateway-api-afd-configuration.md#useful-private-preflight-not-afd-proof)
from an authorized private client to check actual certificate presentation,
selected Service port and SNI/Host behavior. Then use the operator-supplied
generated hostname with normal verification:

```bash
# AFD_HOSTNAME is supplied by the platform operator; no hub access is needed.
curl --verbose --fail-with-body --show-error --get \
  --data-urlencode "proof=$(date +%s)-${RANDOM}" \
  "https://${AFD_HOSTNAME}/"
```

Require edge certificate/name/chain verification plus correlated member
TLS/SNI/request logs, exact private bindings, HTTPS probes and both-member
responses. Client HTTPS alone does not prove origin TLS. Fresh HTTP requests
must not forward to the application. Do not use `-k`, replace AFD trust,
override client SNI/Host or manually repair an ARM graph to obtain a pass.
Record only sanitized public certificate metadata/fingerprints in evidence.

## 5. Prepare rotation, failures and retirement

| Fixture or operation | Preparation and guardrail |
|---|---|
| Same-name renewal | Obtain a second trusted AKV issuance/backing-secret version before expiry; use a fresh approved fixture/Secret and replace the application. Prove fresh AFD handshakes, not only pooled connections. |
| Origin-name rotation | Reserve/enroll the new name and deploy dual-name coverage everywhere, then coordinate the single hub-policy update with its operator. Plan for temporary ingress suspension while Fleet stages replacements and verifies stale-origin absence; this rotation lifecycle is not yet live-verified. Verify new SNI/fresh traffic before retiring old coverage. |
| Wrong-name failure | Use a certificate for another authorized test name in an isolated fixture. Do not request someone else's identity. |
| Untrusted chain | Use a disposable local test CA only for the negative case; never add it as AFD trust or call it a positive fixture. |
| Expired certificate | Arrange an authorized retained expired test certificate/key or wait for an approved short-lived fixture to expire. Do not change clocks or attempt to backdate a public-CA issuance. |
| Incomplete chain | Use an isolated chain that demonstrably fails at AFD; cached/fetched intermediates can invalidate a naive negative test. |
| Cleanup | Collect sanitized evidence, have the operator withdraw hub routing and confirm no delivery/owned cleanup, then retire unused operator policies and member workloads/TLS Secrets. Fleet never deletes the operator policy. The runner removes its generated temporary files; UID-guarded namespace deletion removes the fixture's policy and member Secrets. The fixture deletes no AKV objects or external federation; owners retire dedicated grants/certificates separately within approved scope. Do not delete shared DNS, identities or issuers. |

If a negative certificate cannot be obtained safely or a case is not executed,
report it as blocked/skipped rather than manufacturing a pass. Certificate
issuance and validation records remain in the approved internal run record,
not the public evidence bundle.

## Public references

- [AFD end-to-end TLS and certificate requirements](https://learn.microsoft.com/azure/frontdoor/end-to-end-tls?pivots=front-door-standard-premium)
- [AFD Private Link ILB identity and SNI](https://learn.microsoft.com/azure/frontdoor/standard-premium/how-to-enable-private-link-internal-load-balancer)
- [Key Vault certificate composition and exportability](https://learn.microsoft.com/azure/key-vault/certificates/about-certificates)
