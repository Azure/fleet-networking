# Require derived Service ownership

The approved PR is limited to member-side controller checks. The MCS's derived-service label identifies a candidate Service; both Service owner labels must match the MCS namespace and name. Admission changes and cleanup of previously associated EndpointSlices are out of scope.

1. [x] Add regression coverage for missing, partial, and mismatching owner labels, preserving valid ownership and creation.
2. [x] Enforce ownership on MCS updates and deletion and on EndpointSlice association. Keep the existing retry path for an invalid association.
3. [x] Run the two affected controller suites with envtest and review the PR diff.

The controllers share the label keys and ownership check in `pkg/common/objectmeta`. The MCS reconciler now treats absent owner labels like a name collision, rechecks the fetched Service before updating, and uses a resource-version precondition on deletion. The EndpointSliceImport reconciler carries the identity of the MCS that supplied the label and uses its existing retry path if the Service does not belong to that MCS.

The MCS Helm chart README documents the ownership requirement. The MCS and EndpointSliceImport controller suites and the object metadata tests passed with Go 1.26.10 and Kubernetes 1.35.0 envtest assets.
