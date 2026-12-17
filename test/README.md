# Local Developer E2E Guide

The E2E suite provisions one hub AKS cluster and two member AKS clusters, installs the Fleet
networking components, and runs the Ginkgo tests under `test/e2e`.

## Prerequisites

- [Go](https://go.dev/dl/) at the version declared in `go.mod`
- [Azure CLI](https://learn.microsoft.com/cli/azure/install-azure-cli)
- [Docker](https://docs.docker.com/engine/install/)
- [Helm](https://helm.sh/docs/intro/install/)
- [kubectl](https://kubernetes.io/docs/tasks/tools/)
- [`jq`](https://jqlang.github.io/jq/download/)
- [`yq`](https://github.com/mikefarah/yq#install)
- `sha256sum`
- Bash and GNU Make
- An Azure subscription in which the signed-in identity can provision the test resources and
  create the required role assignments

Sign in and select the subscription before starting:

```bash
az login
export AZURE_SUBSCRIPTION_ID=<YOUR-SUBSCRIPTION-ID>
az account set --subscription "${AZURE_SUBSCRIPTION_ID}"
```

The setup builds and pushes test images, creates an Azure Container Registry and AKS clusters, and
assigns Azure roles. Use a test subscription rather than a production subscription.

### AFD certificate-access preflight in Azure Pipelines

Only AFD jobs run the streaming private-key access check, before E2E setup.
The existing service connection must already have data-plane read access to the
certificate's backing secret; Contributor on the E2E resource group does not
grant AKV secret access, and the pipeline does not add Key Vault permissions.
This preserves the shared-resource-group boundaries introduced in #460.

The pipeline parameters `originKeyVaultName`, `originCertificateSecretName` and
`originCertificateSecretVersion` populate `ORIGIN_AKV_NAME`,
`ORIGIN_AKV_CERT_NAME` and `ORIGIN_AKV_CERT_VERSION`. Their defaults identify the
supplied `akse2efleetkeyvault` / `fleet-e2e-afd-custom-domain-cert` secret at its
latest backing-secret version by default. Override the vault/name for another
approved fixture; an exact 32-hex-digit version remains supported for deliberate
reproduction. With `originCertificateSecretVersion=latest`, preflight resolves
the current secret ID once and publishes its exact version for the remaining
job steps. A rotation affects the next job, not an already selected fixture.
Pinning is not proof of access or validity: the authorized CI connection must
verify that version before any setup. Lookup failures or invalid version IDs
fail closed. This preflight alone does not establish live TLS delivery.

The check streams the Base64 PKCS12 secret through OpenSSL and validates its
private key, without printing or saving private material. Read, decode, PFX and
key-check failures fail the job before setup; non-AFD jobs skip the secret read.
This is not proof of certificate name/trust/chain suitability or working
end-to-end TLS. HTTPS tests separately download the same pinned version
immediately before use and deliver member-local Kubernetes TLS Secrets.

### AFD HTTPS in the existing Azure Pipeline

Use the existing definition 489143 and the branch containing these changes.
Set `afdOnly=true` to skip non-AFD jobs; it defaults to `false`.
TLS capability and the installed-controller `afd-private-https-proof` are
required in AFD jobs. There is no pipeline TLS opt-out parameter; non-AFD
scenarios remain unchanged. AFD jobs require the approved origin hostname and
certificate inputs below. Local HTTP-only proof remains supported through
the proof selector documented below, without disabling controller TLS support.

Set the **non-secret** run parameters `azureSubscriptionId` to the approved test
subscription and `originTLSHostname` to the approved precise DNS SAN on the pinned
certificate. They populate `AZURE_SUBSCRIPTION_ID` and `ORIGIN_TLS_HOSTNAME`
without committing real environment values to YAML. The subscription must match
the selected service connection; setup checks this before provisioning.

Both parameters default to `use-pipeline-variable`, which leaves the existing
ADO pipeline variables unchanged. To avoid entering the values on every run,
save `AZURE_SUBSCRIPTION_ID` and `ORIGIN_TLS_HOSTNAME` as non-secret pipeline
variables once and leave the parameter defaults selected. A variable group is
not required. HTTP-only jobs do not require an origin hostname. The old
serving-identity tenant, client, name and ARM-resource-ID variables are no longer
used.

To save these values in ADO without changing the YAML:

1. Open **Pipelines > fleet-networking > Edit**. Seeing `.pipeline/e2e-tests.yaml`
   in the pipeline editor is expected; do not edit the file to save variables.
2. Select **Variables** in the editor toolbar, then add or update
   `AZURE_SUBSCRIPTION_ID` and `ORIGIN_TLS_HOSTNAME`. Enter the names without
   `$()` and leave **Keep this value secret** unchecked. Alternatively, open
   **More actions > Triggers > Variables**.
3. Save the pipeline variables. Do not create a variable group; the YAML does
   not reference one.
4. Select **Run pipeline**, choose the branch containing these changes, enable
   `afdOnly` if only AFD is wanted, and leave `azureSubscriptionId` and
   `originTLSHostname` at `use-pipeline-variable`. Keep the approved service
   connection and certificate parameters selected. Keep
   `originCertificateSecretVersion=latest` to follow rotations between jobs.

The [fixture runbook](https-origins-certificates.md#observed-live-validation)
records a historical scoped live proof of the superseded member-policy design.
The revised hub-only lifecycle is not yet live-verified. That HTTPS suite, including fixture
cleanup, took approximately 81 minutes; the full pipeline took approximately
2 hours 21 minutes. These are observations from one run, not timeout settings or
completion guarantees: AFD propagation and cleanup duration vary. An active
task's log might not yet be exposed by the log API; use the ADO live console for
current phase output rather than treating an old published log as a stalled test.

Keep the approved AKV reference parameters.
The job chooses `ORIGIN_TLS_NAMESPACE=https-proof-<E2E_RUN_ID>`; do not
precreate that namespace. Member setup no longer enables CSI, OIDC or Workload
Identity for this fixture. It neither looks up the pipeline managed identity nor
creates, lists or deletes its federated credentials. No additional managed
identity permissions are needed.

Inside the existing authenticated test task, `origin-tls-e2e.sh` downloads the
pinned Base64 PKCS12 backing secret using the service connection's existing
AKV access. The vault can live outside the test subscription/RG; its globally
unique name identifies the data-plane endpoint. OpenSSL extracts the
key-associated leaf first, then appends the CA certificates rather than assuming
PKCS12 bag order is TLS chain order. It writes the complete certificate chain
and matching private key to owner-only files in a private
agent-temporary directory outside the checkout and log artifacts. The files
exist only for the test invocation, not the provisioning phase. Exit and
interrupt/termination traps remove the generated files/directory, including
on download, conversion or test failure. Tests run in an isolated process group:
INT/TERM is forwarded, with five seconds for graceful shutdown before forced
termination. The wrapper waits before deleting certificate files and preserves
exit status 130/143. Abrupt agent loss or SIGKILL of the wrapper relies on
disposable agent cleanup.

The Go runner creates immutable `kubernetes.io/tls` Secrets only in the freshly
created member namespaces and mounts them read-only into the application.
The hub and Fleet controllers never receive serving keys or AKV credentials.
This intentionally stores keys in member-cluster Kubernetes Secret storage;
restrict namespace/Secret access and retain platform encryption safeguards.
No key material belongs in environment-variable values, command arguments,
logs, artifacts or committed/rendered manifests.

No vault, certificate, shared identity or AKV role grant is created or deleted.
The service connection must already have the required AKV data-plane access and
network path. The Go proof removes its namespaces with UID preconditions;
always-run pipeline cleanup retains the existing shared-RG ownership checks.
The run's
exact HTTPS namespace is included in profile cleanup, with the original hub-UID,
Gateway-UID/name, controller and resource-scope ownership checks still required.
Obtain approval for the test subscription, shared resource group and
setup/certificate-download/member-Secret/test/log/cleanup scope before queueing.
Customer-managed AKV CSI delivery remains an independent application-delivery option,
not a prerequisite for this E2E fixture. Offline checks or a
pipeline preview are not a successful live TLS run.

### Shared resource group

Use a pre-created test resource group of your choice. The identity must be able to manage test
resources and assign the necessary roles, including on AKS node resource groups.
For local runs, set the following in addition to the scenario variables:

```bash
export AZURE_RESOURCE_GROUP=<YOUR-TEST-RESOURCE-GROUP>
export E2E_RUN_ID=<unique-lowercase-run-id>
# Recommended: use a separate kubeconfig for this run.
export KUBECONFIG=<run-specific-kubeconfig-path>
# Required for Traffic Manager and for AFD automatic approval: the object ID of the signed-in
# service principal (Azure Pipelines derives it with test/scripts/caller-object-id.sh).
export E2E_TEST_PRINCIPAL_ID=<service-principal-object-id>
```

Use a unique `E2E_RUN_ID` for every concurrent run and retry; never reuse an ID while a prior run
or its cleanup is active. Use at most 63 lowercase letters, digits and hyphens, beginning with a
letter or digit. Setup does not check for existing run resources. Reusing an ID can overwrite
or delete resources from another run. Existing kubeconfig contexts can also be overwritten; use
a separate kubeconfig to avoid changing them.
For local AFD auto-approval, sign in as the specified service principal; otherwise disable
auto-approval and arrange manual approval by an authorized PLS owner.

`make e2e-cleanup` removes only verified run-owned resources and **never deletes the resource
group**. Keep the same run ID, kubeconfig and, for AFD auto-approval, principal ID for cleanup.
If cleanup fails, inspect remaining resources before retrying; there is no automatic stale-run
sweeper. Cleanup removes verified kubelet role assignments before deleting AKS clusters; other
cluster identity grants remain until cluster teardown completes.

Cleanup checks resource ownership but does not prevent deletion of resources from another run
using the same ID. It is not an Azure security boundary: an identity with Contributor on the group
can modify other runs' resources and delete the group.

## Choose an E2E scenario

All scenarios use the same setup, test, and cleanup targets. The environment variables determine
the cluster network topology and whether Traffic Manager reconciliation is enabled.

### Baseline Fleet networking

Use this scenario for ServiceExport, ServiceImport, MultiClusterService, and networking behavior
without Azure Traffic Manager:

```bash
export AZURE_RESOURCE_GROUP=<YOUR-RESOURCE-GROUP-NAME>
export AZURE_SUBSCRIPTION_ID=<YOUR-SUBSCRIPTION-ID>
export AZURE_NETWORK_SETTING=shared-vnet
export ENABLE_TRAFFIC_MANAGER=false
```

`AZURE_NETWORK_SETTING` supports:

- `shared-vnet`
- `dynamic-ip-allocation`
- `peered-vnet`
- `unsupported`

The scripts under `test/scripts` define each topology. `unsupported` verifies behavior when member
clusters do not have supported network connectivity.

### Azure Traffic Manager

Traffic Manager E2E provisions and validates real Azure Traffic Manager resources. It is supported
only with the shared-VNet topology:

```bash
export AZURE_RESOURCE_GROUP=<YOUR-RESOURCE-GROUP-NAME>
export AZURE_SUBSCRIPTION_ID=<YOUR-SUBSCRIPTION-ID>
export AZURE_NETWORK_SETTING=shared-vnet
export ENABLE_TRAFFIC_MANAGER=true
```

The setup configures the additional AKS identities, Azure role assignments, and controller feature
flags required by `test/e2e/traffic_manager_test.go`. Tests in that file skip when
`ENABLE_TRAFFIC_MANAGER` is not `true`. Because some tests update Traffic Manager endpoints that
target the members' public IPs directly, setup also grants `E2E_TEST_PRINCIPAL_ID` Network
Contributor on both member node resource groups.

### Azure Front Door and Gateway API

For the proposed end-to-end HTTPS follow-up, first-party test owners should
review the separate [origin hostname/certificate fixture guide](https-origins-certificates.md).
It covers approved DNS identity, conditional OneCert/public-CA enrollment,
private-key custody, the operator-authored hub ServiceImport policy,
preflight, rotation and negative fixtures. The explicitly gated executable
fixture is documented above; its revised hub-only lifecycle still needs live
validation. The implementation and
required live scenarios remain in the
[HTTPS proposal](../docs/design/gep-1748-https-origins-proposal.md#e2e-testing-requirements).

The separate Gateway manager has an opt-in local image build target. It requires
make, Docker/buildx and a Linux container builder:

```bash
make image-hub-gateway-controller-manager REGISTRY=fleet-networking TAG=dev
docker run --rm --network=none fleet-networking/hub-gateway-controller-manager:dev --help
```

The image uses the existing Azure Linux distroless/nonroot policy and compiles
the complete manager package. AFD remains disabled by default. Ordinary
`make image`/`make push` bundles include Gateway, reusing the existing GHCR
publication path. The MCR build/publish workflow has been removed.
No build/push installs or enables the controller.

The unit/integration workflow checks bundle membership, output modes and
architecture/tag overrides with GNU make dry runs. Native amd64 and arm64 jobs
then build and execute the separate Linux Gateway image, verify its architecture
and UID/GID, and run its entrypoint read-only without network access. A second
smoke starts the default-disabled manager with an unreachable loopback-only
synthetic kubeconfig and checks actual `/healthz` and `/readyz` responses through
an ephemeral host-loopback port. No Azure credentials or real cluster are used.
Each job also verifies actual registry export, manifest retrieval, pull and
nonroot execution using a disposable loopback-only registry. Plain HTTP is
limited to that local registry; production publication retains its existing
registry authentication and TLS configuration. MCR publication verifies both
Linux architectures in the combined Gateway manifest.

Current amd64 image build, restricted execution, disabled-manager probes and
local-registry delivery have passed under WSL, as have the repository-pinned full
lint and Helm contracts. Native arm64 CI execution and production-registry
publication remain unrun for this revision. Dry-run checks do not build or push
images, and none of these checks prove enabled informer startup or private HTTP
delivery.

The independent [Gateway chart](../charts/hub-gateway-controller-manager/README.md)
is disabled by default and requires an explicitly selected image. Its opt-in
render contract suite needs only Go and Helm v3.17.3, not Docker, a cluster or
Azure access:

```bash
go test -count=1 -tags=helm ./test/helm
```

The suite runs real Helm rendering and strict lint for disabled isolation,
enabled Secret/class/RBAC configuration, namespace consistency and identity
projection/reuse. The read-only `gateway-chart` CI job runs this command
separately. This does not install a controller or prove live RBAC, informers or
private HTTP. Ordinary Go tests do not require Helm.

Current origin-observation diagnostics reuse the manager's client-go recorder and
Prometheus registry. Package regressions cover post-status transition events,
unchanged/stale/overridden observations, failed/conflicting status patches,
fixed-label call count/duration, wrapped throttling and skipped calls:

```bash
go test -count=1 -skip '^TestAPIs$' ./pkg/controllers/hub/gateway ./cmd/hub-gateway-controller-manager
```

See the [event/metric reference](../charts/hub-gateway-controller-manager/README.md#origin-observation-diagnostics).
Owned-profile cleanup regressions additionally cover pending/absent/error/
ownership-conflict/throttled outcomes, skipped prerequisites, duration seconds,
unchanged pending polls, sanitized events, finalizer conflicts/failures and
missing/replaced Gateways. Completion requires persisted removal; metadata
retries do not repeat the provider call or its samples. Graph-operation
regressions cover disabled staging, empty-intent suspension and denied-reference
suspension: fixed labels, wrapped errors, sanitized attempt warnings, skipped
prerequisites, stale results and failed/conflicting status patches. A nil-error
call is not readiness or enforcement proof. Repeat these diagnostics without
starting manager setup multiple times:

```bash
go test -count=3 -run 'TestGatewayFinalizesOwnedProfileWithoutClass|TestProfileCleanup|TestOriginObservation|TestGraphOperation' ./pkg/controllers/hub/gateway
```

See the [cleanup event/metric reference](../charts/hub-gateway-controller-manager/README.md#owned-profile-cleanup-diagnostics).
See the [graph-operation event/metric reference](../charts/hub-gateway-controller-manager/README.md#graph-operation-diagnostics);
enabled startup now injects the complete HTTP lifecycle, not disabled-only staging.
Fake-recorder/registry tests and Helm RBAC rendering do not prove live API-server
event delivery, rate limiting or Azure/traffic behavior.

Complete HTTP controller unit tests cover ownership before provisioning, all
lifecycle states, stable enabled maintenance, exact Gateway/listener readiness
and address publication, status-conflict no-replay, stale cached/uncached
identity/authorization evidence, failure readiness clearing, withdrawal and
deletion priority. Approval/readiness Events require persisted current status.
These use fake Kubernetes clients/providers alongside separate SDK transport
regressions, not real Azure or installed-controller traffic evidence.

#### Gateway API-server integration

`pkg/controllers/hub/gateway` now has a Ginkgo `TestAPIs` suite using real
envtest API-server/etcd, the actual three Gateway controllers, caches/indexes and
native EventRecorder. It installs repository Fleet CRDs and the standard CRDs
from the Gateway API version selected by `go.mod` through a fixed read-only Go
module lookup. It does not copy schemas, call Azure or inject the SDK graph
stager.

Use Linux or WSL with Go available. Native Windows assets can start, but this
controller-runtime version cannot complete its signal-based teardown on Windows.
Use the existing Makefile-selected setup tool/asset versions for a focused run:

```bash
export KUBEBUILDER_ASSETS="$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.22 use 1.35.0 -p path)"
go test -race -count=1 -run '^(TestAPIs|TestIntegrationObservationHold)$' ./pkg/controllers/hub/gateway
go test -count=1 ./pkg/controllers/hub/gateway... ./cmd/hub-gateway-controller-manager
```

The existing `make test` CI path includes this suite. Missing assets/setup failures
are explicit failures, not silent skips. Without assets, use the unit-only
`-skip '^TestAPIs$'` command above. Run repeated integration checks in separate
`go test` processes rather than `-count>1`, preserving controller-runtime's
controller-name validation.

The lifecycle scenario verifies pending approval -> observed origin convergence
by changing only thread-safe fake provider state, without Kubernetes edits or
direct Reconcile calls. It retains the production 30-second-plus-jitter polling
cadence, invalidates/restores discovery through the actual export watch, and
checks current unprogrammed/address-free status. Approval/convergence/cleanup
Events are persisted through the real API server. A test-seeded ownership
finalizer remains while cleanup is pending and is released only after a later
absence observation, using server-assigned hub/Gateway/source-Service identities.
Its route lives in a different namespace from the Gateway with explicit
AllowedRoutes, but its backend is in the route namespace. Changing the backend
reference to another namespace preserves `Accepted=True` attachment but sets
`ResolvedRefs=False/RefNotPermitted`, even with a matching ReferenceGrant, and
suspends the fake endpoint. Deleting/recreating the grant cannot restore access;
missing backends cannot override namespace denial. Correcting the reference to
the route namespace exposes `BackendNotFound` until the ServiceImport and its
platform status are recreated. Dependency watches restore resolution/provisioning.
The Gateway spec/generation remain unchanged; route edits advance its generation.
These are local fake-provider assertions, not live Azure withdrawal or
transactional authorization proof.
The lifecycle also recreates the fixture source Service and transports its new
server-assigned UID, then replaces the exported PLS/frontend identity. Each
export spec change first retains stale unconflicted status: the Gateway rejects
that generation and observer calls stop after rejection settles, while route
references remain valid. Updating conflict status to the current generation
restores observation of the exact replacement origin through the export watch.
Gateway/HTTPRoute specs and generations remain unchanged. This proves imported
model replacement, not member discovery/transport, independent live Service/PLS
verification or Azure origin replacement/withdrawal.
After convergence, provider-only `Disconnected` and `Drifted` observations
replace stale convergence diagnostics through ordinary polling, persist matching
warning Events and recover after the fake returns `Ready`. Recovery requires
an increased persisted convergence Event occurrence count, not merely the
historical Event's existence. Gateway/HTTPRoute intent and backend objects remain
unchanged; route references remain valid and Gateway status stays unprogrammed
and address-free at each observed transition. The fake builds correlated origin
references/targets with the existing backend planner. This does not prove SDK
classification, real approval withdrawal, configuration repair or traffic safety.
An in-flight scenario holds a captured `Rejected` observation, changes the valid
exported private frontend and refreshes current conflict status, then waits until
the controller's own cache sees the exact replacement spec/status before release.
Subsequent observations return `Ready`: the replacement origin and a fresh
convergence Event occurrence must appear, without a stale rejection warning.
Gateway/HTTPRoute intent remains unchanged and current status stays unprogrammed
and address-free. The provider releases its mutex before the one-shot hold waits,
honors cancellation and has idempotent cleanup; table-driven unit tests cover release,
cancellation, captured-state stability and rejection of a second armed hold.
This synchronized case does not prove transactional cache freshness, concurrent
writer exclusion, actual ARM cancellation or Azure mutation safety.
The spec takes roughly four to five minutes including startup and production
polling intervals.

Focused, race-enabled and full Gateway/manager runs passed locally under WSL, with normal
manager/control-plane teardown and no remaining test-owned processes. This is
local API/cache/Event/finalizer evidence with fake providers and an envtest admin
identity, not deployed Helm RBAC/identity, actual AFD approval/provisioning,
recorder rate limits, `/readyz` HTTP integration or private-HTTP enforcement proof.
Restart, weight/member changes and actual production-provider work or
drift/revocation scenarios remain open; grant-status, fake-provider state or
in-flight-read coverage is not Azure traffic revocation proof.

The AFD-oriented E2E scenario has a baseline API-contract entry and an opt-in controller entry.
Setup installs the Gateway API CRDs in the hub. The baseline entry in
`test/e2e/gateway_api_test.go` verifies that the API server accepts and round-trips:

- `GatewayClass`, `Gateway`, and `HTTPRoute`
- Same-namespace Fleet `ServiceImport` backends
- Cross-namespace Fleet `ServiceImport` references and their `ReferenceGrant` objects
- The Gateway's Premium SKU and required AFD resource-group annotations and exact backend group, kind, port, and weight,
  without customer annotations on generated ServiceImports

Use the baseline environment:

```bash
export AZURE_RESOURCE_GROUP=<YOUR-RESOURCE-GROUP-NAME>
export AZURE_SUBSCRIPTION_ID=<YOUR-SUBSCRIPTION-ID>
export AZURE_NETWORK_SETTING=shared-vnet
export ENABLE_TRAFFIC_MANAGER=false
```

The setup does not deploy the separate Gateway manager. To enable the controller entry, first
start the current manager against the test hub in another terminal. Set `AFD_CLOUD_CONFIG` to a
valid Azure cloud-config JSON file containing the test subscription ID and
Azure authentication settings supported by the existing hub controller. Enabled
startup initializes authenticated AFD cleanup and origin-observation clients; credential construction
alone does not prove token acquisition or Azure permissions.
**The following command now enables AFD lifecycle writes for supported Gateway
intent**, not just observation. Use only an explicitly authorized scope:

```bash
kubectl config use-context "${HUB_CLUSTER:-hub}-admin"
go run ./cmd/hub-gateway-controller-manager \
  --enable-afd \
  --cloud-config="${AFD_CLOUD_CONFIG}" \
  --metrics-bind-address=0 \
  --health-probe-bind-address=0
```

Then set this in the terminal that runs the tests:

```bash
export ENABLE_GATEWAY_API=true
```

The controller entry waits for current-generation GatewayClass/Gateway acceptance and HTTPRoute
reference conditions. It checks missing-backend recovery and rejects cross-namespace
backends both with and without a ReferenceGrant; deleting/recreating a grant
cannot enable them. The baseline API round-trip accepts these manifests but does
not imply controller support. Gateways and listeners must remain
`Programmed=False`, with no fabricated Azure address or Azure cleanup finalizer.
If the flag is absent, this entry is explicitly skipped while the baseline entry still runs.

These tests use synthetic hub exports, not real private origins. They verify Kubernetes controller
status and dependency watches, not Azure resource provisioning, connection approval, or traffic.
These synthetic hostname-restricted fixtures remain outside the programmable
execution subset, so they create no AFD resources or Gateway cleanup finalizers.
For supported real private intent, the enabled manager now provisions resources
and persists cleanup ownership before doing so.
Ownership-preparation unit tests separately cover metadata-only finalizer
persistence/re-observation with uncached UID, class, route, namespace policy,
same-namespace backend rechecks. They reject cache-only field selectors and exercise
metadata conflicts, lost ownership, changed intent and read/write failures.
The helper itself makes no Azure requests. Injected-stager controller tests now
exercise it through reconciliation, asserting persisted ownership before staging,
no stage replay on metadata/status conflicts, nil-injection skips, deletion
priority, explicit errors and current-intent-only pending status. Neither an
observed disabled graph nor an SDK hostname publishes an address or sets
`Programmed=True`. Production instead injects the complete HTTP lifecycle, which
can publish readiness only after observed complete enabled-graph convergence.
Injected withdrawal tests additionally cover complete empty effective intent for
already-owned Gateways: uncached emptiness/identity/finalizer checks, no metadata
ownership writes, status-conflict retries without replaying suspension, stale
cache refusal, reattachment, provider errors and retained cleanup metadata.
SDK suspension tests assert GET-only absence handling and disable-only PATCH,
fresh observations after submission, cancellation/error preservation and no
dependency on backend/route clients or a hostname. They do not prove live traffic
revocation or selective withdrawal.
Backend-namespace denial tests cover present/deleting/absent grants, denied target
read avoidance even when the target is missing, current route evidence, grant
read avoidance, corrected intent during suspension and no ownership acquisition
for never-owned Gateways. Mixed denied/permitted or denied/unresolved route sets
must return no candidate and never stage a partial graph, but a separate current
authorization-only proof suspends the whole already-owned endpoint. This
intentionally interrupts permitted peers too. Tests cover backend API failures
without blocking suspension or unprogrammed status, preserved read/provider/
status errors, grant-read failures that cannot block denial, ignored cached
grants, grant recreation before the operation, route/ownership
drift, ineligible routes, fresh proof failure and status conflicts without
replaying Azure. The uncached reader rejects cache-only field selectors. These
are fake-client/provider checks, not live traffic enforcement evidence.
Separate provider unit tests exercise real SDK profile/disabled-endpoint
GET/PUT/PATCH serialization through fake HTTPS transport, including ownership,
restart, cancellation, error preservation and observed convergence. That
root behavior is composed into the enabled complete lifecycle; these tests are
not live Azure evidence.
Backend provider tests additionally cover origin-group/private-origin SDK
GET/PUT/PATCH operations behind observed owned disabled roots, including
pending approval without starving later origins. Those operations are composed
into the enabled complete lifecycle; expected-backend convergence alone is not
route readiness or stale cleanup.
Route provider tests compose that staging with SDK disabled HTTP route
GET/PUT/PATCH assertions, requiring matching accepted private configuration and
one shared budget/one write across dependencies. Routing drift is refused,
and successful submissions are not convergence. This disabled-stage coverage is
separate from full-lifecycle activation tests; neither proves live Azure behavior.
Composed graph tests additionally
enforce one shared deadline and at most one write across root/backend/route stages,
including disappearance of roots between stages and errors after initial root
convergence. Missing later-stage clients fail before root access.
After expected disabled-route convergence, composed staging reobserves owned
disabled roots and checks complete paginated endpoint/route/group/origin
membership. Tests cover empty first pages, unexpected later-page resources,
missing/duplicate/nil/malformed identities, casing and foreign-parent IDs,
fresh ownership/disabled-state refusal, collection 404/errors and cancellation.
For all four supported collections, missing/null arrays on either side of valid
records return zero staging result and stop on the ambiguous page. Explicit empty
first/final pages remain valid controls; continuation alone never proves absence.
Transport regressions keep expected GETs converged but change later collection
endpoint/route/group configuration or deployment, private-origin configuration,
or approval (including a second origin page). Conflicting reads return zero
staging result and stop without writes. Null/Pending approval and absent/
NotStarted/InProgress deployment are advisory; rejection, real failure and drift
remain blocked. Approval retains the asynchronous authorized PLS-owner action.
Positive controls preserve unmanaged load-balancing
defaults, equivalent ARM casing and empty optional route collections.
Pending/submitted provisioning stages skip inventory; all requests retain the shared deadline
and one-write bound. `inventoryVerified=true` does not publish an address or set
`Programmed=True`. Additional tests require
profile custom-domain/rule-set/security-policy/secret collections to be explicitly
empty on every page. Nonempty/nil records, omitted/null arrays and later-page
403/404 failures return no staging result. Missing inventory clients fail before
any ARM request; these observations share the same operation budget. Enabled lifecycle
injection requires profile collection read/list access, not Key Vault or
external WAF/certificate mutation privileges. Feature support, automatic migration
and live traffic proof remain separate work.
Stale-origin transport tests cover member removal, source Service UID/PLS
replacement, deterministic one-at-a-time DELETE, failed/rejected private stale
bindings, SDK success/404 submissions and restart while deletion is in progress.
Every desired origin and other inventory must pass first; missing/denied desired
members, duplicate/foreign/public/malformed records and unsupported assets refuse
cleanup. Fresh candidate identity/configuration and owned disabled roots are
rechecked before mutation. Error/cancellation checks cover each extra request,
including after DELETE; no polling restarts the deadline or submits another write.
`staleOriginsPending` cannot become verified absence until a later complete
collection read, and controller status remains unprogrammed/address-free.
The enabled lifecycle needs scoped origin DELETE permission; the SDK has no
If-Match DELETE option, and these fakes do not prove replacement coexistence,
external-writer exclusion or live traffic enforcement. No other child or
external assets are pruned.
Manager unit tests separately cover initialization of all seven watched informer
kinds, each unsynced/stopped cache, transition to readiness after complete initial
synchronization, shutdown, initialization/registration failures and standby
readiness without leadership. HTTP probe checks use controller-runtime's
readiness handler with the manager's prefix stripping. Liveness remains healthy
while caches are unsynced; disabled mode requests no cache and loads no Azure
configuration. These tests use fake informer state, not live informer/API-server
evidence, ongoing cache-freshness proof or Azure/dataplane readiness checks.
For accepted, fully resolved nonempty private backend intent within the supported
execution subset (one unrestricted HTTP/80 listener, root PathPrefix `/`, one
logical backend port, no filters/WAF), the enabled controller persists cleanup
ownership, stages and verifies disabled Premium/private resources, activates
endpoint then route and verifies complete matching enabled configuration.
Positive AFD approval/deployment projections do not gate configured programming.
It rechecks every 30 seconds plus up to 20% jitter; every lifecycle provider call
has one shared 30-second deadline and at most one write. Startup/client construction
is lazy, but enabled reconciliation is not read-only. See the chart guide for
scoped Azure lifecycle/list permissions and uncached Kubernetes identity access.
Pending/submitted/incomplete/error states remain address-free and unprogrammed;
only fresh complete configured inventory publishes the hostname and current
Gateway/listener programming. Member/export changes add and prune private origins
without disabling remaining eligible members. Confirmed empty, denied or
unprogrammable intent disables the endpoint and removes owned route/origins,
retaining Disabled roots for re-export; ambiguous reads authorize no mutation.
Private Link approval, propagation and health remain independently verified;
approval automation with the AFD/PLS teams remains an action item.
For a deleting Gateway already bearing `networking.fleet.azure.com/afd-cleanup`, it can
read and delete the owned AFD profile in the Gateway's bound resource group.
This requires Azure profile read/delete permissions and Kubernetes access to read the
`kube-system` Namespace UID and patch Gateway metadata. Cleanup verifies the full profile
ARM ID and hub/Gateway ownership tags and retains the finalizer until absence is observed.
The synthetic controller scenario has no ready private origin, so it does not
exercise these ARM operations. The separately opted-in private HTTP scenario
below prepares actual deployment/identity, approval, SDK, traffic and cleanup
assertions. Its live execution remains deferred.

#### Installed-controller private HTTPS proof (prepared, not live-verified)

AFD E2E runs select HTTPS by default, using the `afd-private-https-proof` label.
`ENABLE_AFD_PRIVATE_HTTPS_PROOF` defaults to `ENABLE_AZURE_FRONT_DOOR`.
Set it to `false` for HTTP-only proof, as shown below. The hub still supports
both protocols and requires the policy API. Non-AFD runs remain off.
See the [certificate fixture interface](https-origins-certificates.md#executable-fixture-interface)
for protected certificate-file inputs, member TLS Secret delivery, required
candidate images, CRD-first setup and
explicit live-scope approval. The policy CRD and TLS capability are hub-only;
members serve HTTPS with ordinary ServiceExports. The scenario checks both TLS
hops, real probes, both-member delivery, operator hub-policy deletion, sustained
withdrawal, no HTTP fallback and cleanup. HTTPS setup also creates two dedicated
run-owned Premium WAF policies in Enabled/Prevention mode, with no managed rules
and one custom rule blocking request URIs containing `/fleet-waf-block`.
The HTTPS Gateway references its derived `AFD_WAF_POLICY_ID`; no manual WAF
creation or policy-ID input is needed. The complete enabled-graph check verifies
the exact association on the default endpoint domain and `/*`.

After initial attachment, the test updates the attached policy's rule through
the test caller, without changing Gateway spec or annotations. The policy must
then block `/fleet-waf-updated` while the previously blocked `/fleet-waf-block`
reaches the private application. Next, the test switches the Gateway annotation
to the second policy (`${AFD_WAF_POLICY_ID}replacement`), whose original rule
remains unchanged. Independent ARM graph verification must observe that exact
policy reference, the original path must become blocked again, and the updated
path must reach the application. The original policy must be detached, and the
AFD hostname must remain unchanged across both phases. Each transition repeats
the one-minute allowed/blocked stability proof and records report entries.

The test requires ordinary HTTPS requests to reach both private members and
root-level/nested matching requests to return the exact custom HTTP 403 marker
with Azure edge evidence. Both checks must hold continuously for one minute;
generic 403s, origin responses, network failures and edge outages cannot prove
WAF enforcement. Controller-driven Gateway/profile cleanup must leave the
test WAF policies present and detached. Shared harness cleanup then verifies run
ownership, exact policy identity and absence of associations before deleting
only those two WAF policies, and waits for absence. A failed test uses the same guarded
harness cleanup; unrelated WAF policies and the shared resource group are
never deleted. HTTP-only setup/proof is unchanged.

Approve WAF creation, association, scoped RBAC and deletion as part of the live
E2E scope; WAF can incur charges. The setup caller needs WAF lifecycle and
role-assignment permissions. Setup grants hub
Network Contributor **on each of these two test WAF resources only**, in addition to the
existing AFD profile permissions. This test-only grant is removed during
shared cleanup. Setup applies the fixture directly to the deterministic run-scoped
policy IDs; repeated setup restores their test configuration. The helper relies on
the shared cleanup's existing run-ownership checks rather than duplicating them.
The controller still never creates, edits or deletes WAF policy
definitions. The new live-rule-update and policy-switch phases are validated
offline only until a separately authorized live run proves them; the prior
initial-attachment E2E result does not cover these phases.

#### Installed-controller private HTTP proof (prepared, not live-verified)

`gateway_private_http_test.go` adds one serial scenario labeled
`afd-private-http-proof`. It is prepared and unit-tested offline, **not evidence
of working Azure traffic**. The enabled manager now injects the complete provider;
live platform and installed-controller evidence remain deferred. Opt-in against
an old observation-only image must fail rather than report readiness.
The scenario does not install a controller, call the provisioning methods itself,
or edit generated ServiceImports. Only explicitly admitted E2E automation
approves its exact correlated Private Link requests.

For the **HTTP full-suite workflow**, explicitly opt out of HTTPS proof without
changing controller capability. For the default HTTPS workflow, use the
[certificate runbook](https-origins-certificates.md#executable-fixture-interface)
instead; approved hostname/certificate inputs and its secure wrapper are required.

```bash
export AZURE_SUBSCRIPTION_ID=<AUTHORIZED-SUBSCRIPTION-ID>
export AZURE_RESOURCE_GROUP=<AUTHORIZED-E2E-RESOURCE-GROUP>
export AZURE_NETWORK_SETTING=shared-vnet
export ENABLE_TRAFFIC_MANAGER=false
export ENABLE_AZURE_FRONT_DOOR=true
export ENABLE_AFD_PRIVATE_HTTPS_PROOF=false

make e2e-setup
make e2e-tests
make e2e-cleanup
```

Obtain live authorization before setup, not only before the test command.
Setup builds/publishes the candidate and app, configures member private discovery,
and installs the hub Gateway controller using the actual AKS kubelet identities.
It grants member identities Reader on their own node resource groups and the hub
identity CDN Profile Contributor on the test resource group. The public opt-in
also enables the existing Gateway scenarios and the private HTTP proof; ATM
remains independent. HTTP proof avoids HTTPS certificate fixtures, but the
installer still installs the standard hub policy CRD and the controller retains
its policy indexes, watches and readiness requirements. Only shared-vnet and the default hub/member cluster names
are supported by this proof.

Setup also verifies both member AKS identities and their node resource groups'
`managedBy` ownership, then grants and independently observes hub Reader on
**both verified member node resource groups**. This read-only E2E scope allows
newly created PLS resources to be read without additional grants inside the test.
The existing post-setup CI propagation window applies to these assignments.
The setup operator needs role-assignment write/read permission on those scopes.
The installer does not approve connections. **Approval remains asynchronous.**
The standard AFD opt-in defaults its test-only exact-request approval helper on;
setup grants the test caller Network Contributor on the verified member node
resource groups. Set `ENABLE_AFD_PRIVATE_LINK_AUTO_APPROVAL=false` for an authorized
PLS owner to perform manual approval at the correlated checkpoint below.
Production controller approval integration with the AFD/PLS teams remains an
action item.

For a focused, preinstalled proof outside the standard AFD opt-in, explicitly
export `ENABLE_AFD_PRIVATE_LINK_AUTO_APPROVAL=true` to select this E2E-only
behavior; that focused path still defaults off. The temporary helper is marked
`FIXME` for removal when AFD/PLS approval integration is available. After the
all-member PLS request checkpoint, the **test caller**, not a controller, approves only
uniquely correlated requests on the exact verified test PLS resources, then
independently reads their approval state. It refuses missing, foreign, ambiguous
or rejected requests and validates every target before writing. The caller needs
`Microsoft.Network/privateLinkServices/privateEndpointConnections/write` and PLS
read access on those exact scopes; arrange authorized access rather than
broadening controller RBAC. This flag does not authorize a live run or bypass
the normal observed graph, traffic, probe, withdrawal and cleanup checks.

For an explicitly authorized **retained diagnostic**, also export
`RETAIN_AFD_E2E_SETUP=true`. It defaults off and requires the public AFD opt-in.
Keep `ENABLE_AFD_PRIVATE_HTTPS_PROOF=false`; retaining HTTPS key fixtures remains
unsupported.
The runner focuses on the AFD diagnostic, retains its Gateway/HTTPRoute, member
workloads/PLS, suite namespaces and Azure environment on failure or interruption,
and omits destructive withdrawal/cleanup phases. After successful graph, traffic
and probe checks the spec is marked **Skipped**, with report entries recording
the verified diagnostic phases and the unproven withdrawal/cleanup phases.
It is not a passing complete E2E proof. Approval and readiness checks are unchanged.
Setup signal handlers do not delete retained resources, and `make e2e-cleanup`
refuses deletion while retention is enabled. Any external runner must likewise
omit automatic teardown. Agree a resource lifetime and manual cleanup owner before
launch; retained resources continue to incur costs. Only after explicit cleanup
authorization, clear the retention flag and use the ordinary cleanup workflow.

The request checkpoint uses each exact verified PLS's uniquely matching
owned-profile request, not AFD's nullable `sharedPrivateLinkResource.status`.
AFD origin identities and drift/failure states are still checked. Null AFD
status cannot establish approval or traffic readiness, but does not block
otherwise verified configured programming or **PLS request correlation**.
Already-approved requests are reported and not rewritten. Connection IDs are
pinned at the checkpoint: later reads or automatic approval must match those
same requests, not replacements with a matching description.

The proof automatically captures **all-member Unknown-state diagnostics** on
the first or changed Unknown/read-error observation and again on failure,
before fixture cleanup. Ginkgo report entries and test output compare selected
raw origin LIST and individual GET fields with SDK-decoded fields, preserving
omitted versus null status. They include exact PLS connection states, UTC/API
version/HTTP status/Azure request IDs, current Gateway conditions and sanitized
owned-controller error metadata. Capture is read-only, time/body/log bounded,
and explicitly reports incomplete evidence; it does not repeat on unchanged
polls or emit authorization headers and arbitrary error bodies.

AFD and PLS status are independent: a pending PLS connection does not establish
AFD origin readiness. LIST/GET disagreement suggests differing service
projections; raw/SDK disagreement warrants decoder investigation. Neither is
proof of the previous failure's cause. Missing/null/unrecognized AFD fields and
authorization failures remain readiness blockers, not substitutes for approval.

Setup and tests independently derive the installed candidate image and Deployment
settings. Keep the checkout and any exported image name/version or `TAG` overrides
unchanged between commands. The AFD full suite retains the ordinary scenarios,
disables test-result caching and allows Ginkgo 9h30m / Go 10h, including the normal
suite and slow AFD cleanup. Without AFD, the existing 50-minute Go deadline is
unchanged. These are maximum deadlines, not resource-lifetime authorization.
Always collect logs and run cleanup after a failed test.

Before its first Azure operation, AFD-enabled setup checks the required CLI tools
and runs the offline harness tests with `AFD_VALIDATE_LOCAL_TOOLS=true`.
These tests reject unknown/missing command arguments and incompatible
`az role assignment list --scope ... --all`, verify that command failures stop
subsequent work, render the actual installation values with Helm, and compare
emitted Azure options with installed CLI help. The compatibility check invokes
only `az ... --help`, never Azure operations. It does not prove permissions,
quota, role propagation or service convergence.

Before any live run, obtain explicit authorization for the subscription/resource
groups, resource budget, lifetime, cluster changes and cleanup. Arrange an authorized
PLS owner who can approve the actual AFD requests during the run. Use the existing
shared-VNet E2E environment with `hub-admin`, `member-1-admin` and `member-2-admin`
contexts, working member discovery and ServiceExport/ServiceImport transport.
Rebuild and publish the existing sample-app image from this checkout: the proof
requires its optional run identity, request/Host echo and structured probe logs.
Image publication, environment setup and controller installation are separate
authorized operations, not performed by the proof.

The selected hub Gateway chart Deployment must run the candidate controller image,
an explicit service account, and `--enable-afd=true`. The test sets
`networking.fleet.azure.com/afd-resource-group` on the Gateway to the authorized
`AZURE_RESOURCE_GROUP`. The controller's Azure identity must have the
documented AFD lifecycle permissions; the test runner needs read access to AFD
and member PLS/load-balancer frontend resources, Kubernetes namespace/workload/
Gateway write access, and controller-object/pod-log read access.
The hub controller identity separately needs
`Microsoft.Network/privateLinkServices/read` on the actual member PLS resources,
not only CDN permissions on the AFD resource group. Arrange an authorized
platform owner to grant this access (Reader scoped to each PLS is sufficient,
or to verified member node resource groups for disposable E2E fixtures).
The proof never grants Azure roles; the standard setup prepares the verified
node-group grants described above. Missing access returns `LinkedAuthorizationFailed` before AFD can create
an origin; it is not a pending approval or throttling result.
Do not run a competing local Gateway manager or other writers
against the owned profile. ARM observations are sequential, not transactional.
The scenario checks the Deployment rollout, ReplicaSet/Pod ownership and actual
running image IDs rather than assuming a local process proves installed behavior.

For a future authorized run with the updated controller installed, to establish
the still-unverified platform and installed-controller evidence:

```bash
export AZURE_SUBSCRIPTION_ID=<AUTHORIZED-SUBSCRIPTION-ID>
export AZURE_RESOURCE_GROUP=<AUTHORIZED-E2E-RESOURCE-GROUP>
export AZURE_NETWORK_SETTING=shared-vnet
export ENABLE_TRAFFIC_MANAGER=false
export ENABLE_AZURE_FRONT_DOOR=false
export ENABLE_GATEWAY_API=true
export ENABLE_AFD_PRIVATE_HTTP_PROOF=true
export AFD_PROOF_CONTROLLER_NAMESPACE=<INSTALLED-DEPLOYMENT-NAMESPACE>
export AFD_PROOF_CONTROLLER_DEPLOYMENT=<INSTALLED-DEPLOYMENT-NAME>
export AFD_PROOF_CONTROLLER_IMAGE=<EXACT-IMAGE-IN-DEPLOYMENT>
source test/scripts/e2e-config.sh
AFD_PROOF_REPORT="${TMPDIR:-/tmp}/afd-private-http-proof-$(date -u +%Y%m%dT%H%M%SZ).json"
go test -v -count=1 -tags=e2e -run '^TestE2E$' -timeout=10h ./test/e2e \
  -args -ginkgo.v -ginkgo.timeout=9h30m -ginkgo.label-filter=afd-private-http-proof \
  -ginkgo.json-report="${AFD_PROOF_REPORT}"
```

Wait for **"PLS approval checkpoint captured"** and its correlated profile/
PLS/connection targets before the PLS owner approves only those requests.
Approval is asynchronous and manual by default; only the separate explicit
E2E auto-approval opt-in automates it. Keep the Go runner's `-v` flag:
Ginkgo verbosity alone does not prevent `go test` from buffering test output,
which would hide the live manual-approval checkpoint.
PLS request discovery, PLS approval observation, enabled graph configuration,
route/origin withdrawal and edge withdrawal each allow 45 minutes.
The proof independently reads all exact PLS connections until every one is
Approved, then starts a **fresh 45-minute configured graph observation window**; time spent
waiting for manual approval cannot consume that propagation window. Early or
staggered manual approval is supported. UTC phase starts/deadlines, completion
times, elapsed durations and approval state changes are logged and reported.
These budgets allow slow control-plane observation without treating configuration
alone as successful traffic proof. ARM configuration is polled every 15 seconds; ordinary
discovery, traffic and per-member probe checks retain their 10-minute budgets and
five-second polling. The one-minute affirmative withdrawal stability check is
unchanged.

Owned-profile and namespace cleanup each allow 45 minutes, with a 46-minute
deadline for each deferred cloud-cleanup node. The spec allows up to six hours
for its sequential phases, including normal profile cleanup. The focused command
sets Ginkgo's independent suite deadline to nine hours and 30 minutes to cover
suite startup/teardown and all four potentially slow deferred cleanup nodes.
The ten-hour Go deadline adds 30 minutes of runner headroom. These are maximum
deadlines, not fixed sleeps:
successful checks proceed immediately. Increasing only the outer Go timeout
does not override Ginkgo's default one-hour suite deadline, individual waits or
the Ginkgo spec/cleanup deadlines.

Full proof still requires exact private targets and backend-side approvals,
current status, real HTTP/probe evidence, withdrawal and observed cleanup.
AFD deployment `Succeeded` is no longer a positive proof prerequisite.
The controller's short per-reconcile Azure operation budget is unchanged. An
endpoint repeatedly updated by the controller still requires investigation.
`NotStarted` alone does not establish failure: our retained fixture served both
members while deployment stayed `NotStarted` and origin approval stayed null.
Progress messages now identify the root/route/backend step and observed endpoint
values such as `provisioning=Succeeded; deployment=NotStarted; enabled=Disabled`.
Programmed means observed accepted configuration, not approval, propagation or
application health. The earlier live success used manual activation and does not
prove the updated automatic controller or a passing full E2E.

A successful run must observe all of the following, not just `Programmed=True`:

- Fresh namespaces, real workloads/member exports and Services created with internal
  load-balancer/PLS annotations from the outset; actual discovered Service UIDs,
  Azure PLS bindings and private subnet-bound frontends without public IP resources.
- An initially absent owned profile, all real member origins and exact correlated
  PLS requests observed, every PLS connection independently observed Approved,
  then current Gateway/listener/route status and the complete owned enabled
  Premium/private graph with the exact published hostname.
- Fresh HTTP 200 responses from both members, matching run ID, unique request nonce
  and incoming Host, with AFD edge evidence; actual member logs of root GET
  `Edge Health Probe` requests, recording the observed probe Host. Configuration
  separately requires the platform's HTTP GET `/`/30-second probe policy.
- Route removal followed by observed Disabled endpoint, absent owned route/origins and affirmative
  negative edge responses sustained for a minute. Transport failures/timeouts,
  redirects, throttling or missing edge evidence cannot count as withdrawal.
- Controller-mediated Gateway deletion, owned AFD profile absence and persisted
  Gateway removal. Cleanup never strips finalizers or directly deletes AFD.

Retain the JSON report, controller runtime-image evidence, approval checkpoint,
member response/probe evidence and any cleanup failures. Namespace cleanup waits
for removal while preserving Service/PLS finalizers. Failed cleanup needs operator
follow-up within the approved scope; a failed test does not establish cloud-resource
absence. The existing environment cleanup remains a separate authorized operation.

For **offline checks only**, do not invoke `TestE2E` or run a broad tagged E2E test:
its `BeforeSuite` contacts Kubernetes and Azure. These commands exclude that entry:

```bash
go test -count=1 ./pkg/providers/azure/frontdoor
go test -count=1 ./test/scripts
AFD_VALIDATE_LOCAL_TOOLS=true go test -count=1 ./test/scripts
go test -count=1 -tags=e2e -run '^TestPrivateHTTP' ./test/e2e
go test -tags=e2e -run '^$' ./test/e2e
go vet -tags=e2e ./pkg/providers/azure/frontdoor ./test/e2e/...
python -B -m unittest discover -v -s ./examples/getting-started/app -p test_main.py
```

The Python command needs the app's already-declared Flask dependency in the chosen
Python environment. Offline SDK tests use fake transports; helper tests exercise
evidence rejection without creating Azure credentials or cluster clients. They do
not complete platform, installed-controller or live traffic proof.
The script tests use mocked Azure/Helm/kubectl/Go executables and require Bash
and jq. On Windows run these tests using Go inside WSL.

#### Comparison with ATM live proof

The existing [ATM E2E](e2e/traffic_manager_test.go) is gated by
`ENABLE_TRAFFIC_MANAGER=true`. It creates real member workloads and hub
TrafficManagerProfile/Backend intent, waits for current-generation status/DNS/
resource IDs, and compares actual Azure SDK profile/endpoints. It also exercises
Azure drift/deletion recovery, backend/member/weight changes and Kubernetes plus
Azure resource absence during cleanup.

The [E2E pipeline](../.pipeline/e2e-tests.yaml) enables ATM for the shared-VNet
matrix entry, uses the existing setup/test targets, and attempts log collection and cleanup even
after a failure. These are implemented test/CI paths, not evidence that a particular live run passed.

The reviewed ATM scenario has no application HTTP request, observed health-probe
logs or statistical traffic-distribution assertion; its Azure comparison ignores
monitor-status fields. AFD reuses its intent/status/actual-ARM/cleanup pattern but
adds private-only frontend inspection, asynchronous PLS-owner approval, fresh
two-member application identity/Host responses, actual probe logs, observed
Disabled configuration/route-origin absence and sustained negative edge proof.
Do not reuse ATM's public-LB workload creation for AFD.

## Set up the E2E environment

After exporting the variables for one scenario, run:

```bash
make e2e-setup
```

The default cluster names are:

```bash
export HUB_CLUSTER=hub
export MEMBER_CLUSTER_1=member-1
export MEMBER_CLUSTER_2=member-2
```

Switch kubeconfig contexts with:

```bash
kubectl config use-context "${HUB_CLUSTER}-admin"
kubectl config use-context "${MEMBER_CLUSTER_1}-admin"
kubectl config use-context "${MEMBER_CLUSTER_2}-admin"
```

## Run the tests

Run the complete E2E suite:

```bash
make e2e-tests
```

The environment can be reused for repeated test runs. To run only the current Gateway API contract
scenario:

```bash
source test/scripts/e2e-config.sh
go test -timeout 50m -tags=e2e -v ./test/e2e \
  -args -ginkgo.v -ginkgo.focus='Gateway API contract'
```

## Collect logs

Collect controller and agent logs before cleanup when investigating a failure:

```bash
export LOG_DIR=agent-logs
make e2e-collect-logs
```

## Clean up

Delete only this run's verified resources; the shared resource group remains:

```bash
make e2e-cleanup
```

Cleanup requires the same `AZURE_RESOURCE_GROUP`, `E2E_RUN_ID`, `KUBECONFIG` and, for Traffic
Manager or AFD auto-approval, `E2E_TEST_PRINCIPAL_ID` used by setup.
