# Azure Fleet Hub Net Controller Manager Helm Chart

## Install CRD in hub cluster

```bash
# Go to root folder of fleet-networking repo
cd <REPO_DIRECTORY>/fleet-networking
kubectl apply -f config/crd/*
```

## Install Chart in hub cluster

```bash
# Helm install under root directory of fleet-networking repo
helm install hub-net-controller-manager ./charts/hub-net-controller-manager/
```

_See [helm install](https://helm.sh/docs/helm/helm_install/) for command documentation._

This chart requires Kubernetes 1.30 or later. It installs a cluster-wide
ValidatingAdmissionPolicy and binding for `EndpointSliceImport`, tied to this
release's service account. Other identities cannot create or delete imports,
change their spec, source annotations, or owner references; metadata-only member
updates remain allowed. A second policy reserves `InternalServiceExport` status and
its hub cleanup finalizer for the same service account, while members can still
create, update and delete their exports. The `system:serviceaccount:kube-system:namespace-controller`
identity alone can delete imports so namespace cleanup can proceed. Configure the
namespace controller to use this dedicated service-account identity; shared
`system:kube-controller-manager` credentials are not exempt and can leave
namespaces terminating. Install only one hub networking release per hub.
See the [ownership guide](../../docs/toubleshooting/EndpointSliceImportOwnership.md)
for policy and legacy import migration requirements.

### Optionally bootstrap the AFD GatewayClass

The [hub gateway chart](../hub-gateway-controller-manager/README.md) does not
create a GatewayClass. To create `azure-fleet-afd`, install the [required Gateway API CRDs](../hub-gateway-controller-manager/README.md#enabled-installation-prerequisites)
on the hub first. Set `crdInstaller.enabled=true` and
`crdInstaller.installGatewayClasses=true` on this chart, with
`crdInstaller.image.tag` pointing to an installer image that supports
`--install-gateway-classes`. The only class currently installed by this option
is `azure-fleet-afd`.

The init container checks that the GatewayClass CRD exists and serves `v1`,
and waits up to one minute for it to become established and usable. If the
prerequisite is not met or the class conflicts, the init container fails and
the hub networking pod cannot start. The installer does not install the Gateway
API CRDs, modify a compatible existing class, or delete the class on uninstall.
Creating the class does not enable the AFD controller or provision Azure
resources.

## Upgrade Chart in hub cluster

```bash
# Helm upgrade under root directory of fleet-networking repo
helm upgrade hub-net-controller-manager ./charts/hub-net-controller-manager/
```

## Parameters

| Parameter | Description | Default |
|:-|:-|:-|
| replicaCount | The number of hub-net-controller-manager replicas to deploy | `1` |
| image.repository | Image repository | `ghcr.io/azure/fleet-networking/hub-net-controller-manager` |
| image.pullPolicy | Image pullPolicy | `IfNotPresent` |
| image.tag | The image tag to use | `v0.1.0` |
| crdInstaller.enabled | Run the Fleet networking CRD installer as an init container. | `false` |
| crdInstaller.installGatewayClasses | Also create Fleet GatewayClasses (currently only `azure-fleet-afd`) when the installer is enabled; ignored otherwise. Requires preinstalled Gateway API CRDs. | `false` |
| logVerbosity | Log level. Uses V logs (klog) | `2` |
| leaderElectionNamespace | The namespace in which the leader election resource will be created. | `fleet-system` |
| fleetSystemNamespace | The namespace that this Helm chart is installed on and reserved by fleet. | `fleet-system` |
| enableTrafficManagerFeature | Set to true to enable the Azure Traffic Manager feature. | `false` |
| resources | The resource request/limits for the container image | limits: 500m CPU, 1Gi, requests: 100m CPU, 128Mi |
| podAnnotations | Pod Annotations | `{}` |
| affinity | The node affinity to use for pod scheduling | `{}` |
| tolerations | The toleration to use for pod scheduling | `[]` |
| azureCloudConfig | The Azure cloud provider configuration | **required if AzureTrafficManager feature is enabled (enableTrafficManagerFeature == true)** |

## Override Azure cloud config

**If AzureTrafficManager feature is enabled, then an Azure cloud configuration is required.** Azure cloud configuration provides resource metadata and credentials for `fleet-hub-net-controller-manager` and `fleet-member-net-controller-manager` to manipulate Azure resources. It's embedded into a Kubernetes secret and mounted to the pods. The values can be modified under `config.azureCloudConfig` section in values.yaml or can be provided as a separate file.

| configuration value                                   | description | Remark                                                                               |
|-------------------------------------------------------| --- |--------------------------------------------------------------------------------------|
| `cloud`                       | The cloud where Azure resources belong. Choose from `AzurePublicCloud`, `AzureChinaCloud`, and `AzureGovernmentCloud`. | Required, helm chart defaults to `AzurePublicCloud`                                  |
| `tenantId`                    | The AAD Tenant ID for the subscription where the Azure resources are deployed. |                                                                                      |
| `subscriptionId`              | The ID of the subscription where Azure resources are deployed. |                                                                                      |
| `useManagedIdentityExtension` | Boolean indicating whether or not to use a managed identity. | `true` or `false`                                                                    |
| `userAssignedIdentityID`      | ClientID of the user-assigned managed identity with RBAC access to Azure resources. | Required for UserAssignedIdentity and ommited for SystemAssignedIdentity. |
| `aadClientId`                 | The ClientID for an AAD application with RBAC access to Azure resources. | Required if `useManagedIdentityExtension` is set to `false`.                         |
| `aadClientSecret`             | The ClientSecret for an AAD application with RBAC access to Azure resources. | Required if `useManagedIdentityExtension` is set to `false`.                         |
| `resourceGroup`               | The name of the resource group where cluster resources are deployed. |                                                                                      |
| `userAgent`                   | The userAgent provided to Azure when accessing Azure resources. | |
| `location`                    | The azure region where resource group and its resources is deployed. |  |

You can create a file `azure.yaml` with the following content, and pass it to `helm install` command: `helm install <release-name> <chart-name> --set enableTrafficManagerFeature=true -f azure.yaml`

```yaml
azureCloudConfig:
  cloud: "AzurePublicCloud"
  tenantId: "00000000-0000-0000-0000-000000000000"
  subscriptionId: "00000000-0000-0000-0000-000000000000"
  useManagedIdentityExtension: false
  userAssignedIdentityID: "00000000-0000-0000-0000-000000000000"
  aadClientId: "00000000-0000-0000-0000-000000000000"
  aadClientSecret: "<your secret>"
  userAgent: "fleet-hub-net-controller"
  resourceGroup: "<resource group name>"
  location: "<resource group location>"
```

## Contributing Changes
