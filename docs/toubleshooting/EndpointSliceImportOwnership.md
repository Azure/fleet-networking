# EndpointSliceImport Ownership Troubleshooting Guide

The hub `EndpointSliceExport` controller records which `EndpointSliceExport` each `EndpointSliceImport` was
distributed from, using these annotations on the `EndpointSliceImport`:

| Annotation | Value |
|------------|-------|
| `networking.fleet.azure.com/source-endpointsliceexport-namespace` | Hub namespace of the source `EndpointSliceExport` (the exporting member's reserved namespace) |
| `networking.fleet.azure.com/source-endpointsliceexport-name` | Name of the source `EndpointSliceExport` |
| `networking.fleet.azure.com/source-endpointsliceexport-uid` | UID of the source `EndpointSliceExport` |

The values come from the `EndpointSliceExport` object metadata, never from its (member-controlled) spec.
Once ownership is recorded, only the recorded source can update or withdraw the import:

- If an `EndpointSliceImport` records the same namespace and name but a different UID (the export was deleted and
  recreated by the same member cluster), the current export takes it over in place and updates the recorded UID,
  or withdraws it when it is no longer needed.
- If an `EndpointSliceImport` with the same name records a different source, it is left untouched.

## Protect ownership metadata on the hub

The hub networking Helm chart installs a denial policy and binding that reserve import creation,
deletion, spec changes, and source-annotation changes for the hub networking service account.
Member updates that leave the spec and source annotations unchanged, including finalizer and metrics
updates, still work. The only namespace-cleanup exception is DELETE by
`system:serviceaccount:kube-system:namespace-controller`; configure the namespace controller to use
that dedicated identity. The policy does not exempt `system:kube-controller-manager`, so deployments
that share controller-manager credentials may leave namespaces terminating when import deletion is
denied.

A second chart policy reserves `InternalServiceExport` status and its hub cleanup finalizer for the same
service account, because the hub only distributes imports from exports it has processed. Members can still
create, update, and delete their exports.

For deployments that do not use the chart, install equivalent admission protection for the actual hub
writer before rolling out the ownership-aware controller. Keep the policy, its binding, and the hub writer
identity outside member control. Admission does not verify annotations already stored before enforcement;
audit preexisting source records if they were written while members could change them.

## Migrate legacy imports

`EndpointSliceImport`s created by an earlier version of the hub controller have no source annotations. As a
temporary rollout rule, the controller adopts a legacy import in place if the `ServiceImport` still requests
it, the export's member is accepted by the `ServiceImport`, and a live hub read finds exactly one export with
the same name. The update refreshes the endpoints and records ownership without changing the import's UID.

A unique name does not prove historical ownership, and the uniqueness check is not atomic with the update.
If the sole matching export is not the original source, or a same-name export appears during adoption, the
controller can record the wrong owner. Removing the rule later does not undo an adoption. This migration
assumes there is no active exploitation and no malicious same-name export. If exploitation is suspected,
investigate and remove unauthorized exports first, then verify or clean up the affected imports.

Imports with partial source annotations, imports without a unique matching export, and legacy imports no
longer requested are not adopted or withdrawn automatically. They retain their last-distributed endpoints.
When a reconciling export encounters an ownership conflict, it logs the conflict and retries every minute.

List imports with missing or empty source annotations:

```sh
kubectl get endpointsliceimports -A -o json | jq -r '.items[]
  | select(.metadata.annotations | (
      (.["networking.fleet.azure.com/source-endpointsliceexport-namespace"] // "") == "" or
      (.["networking.fleet.azure.com/source-endpointsliceexport-name"] // "") == "" or
      (.["networking.fleet.azure.com/source-endpointsliceexport-uid"] // "") == ""))
  | "\(.metadata.namespace)/\(.metadata.name)"'
```

For an import that was not adopted automatically, verify the original source independently (for example, from trusted historical
hub audit records). A single same-name export does not establish provenance. Verify that the source's
current export is the intended export and that its member is accepted by the corresponding
`ServiceImport`. Then have an authorized operator use the policy's hub writer identity to update all
three annotations together, using the import's observed resource version to avoid racing a concurrent
change. The next reconciliation refreshes the endpoints without changing the import's UID.

If the source cannot be verified, do not backfill. A hub operator can instead remove the blocking import
after verifying and resolving any competing exports. The controller recreates it if still requested;
this can briefly interrupt traffic.
