---
title: Cluster API integration
description: Set up the runtime extension and use it with a ClusterClass.
---

This integration is optional: to only build images, create a [MachineImage](../machineimage/) yourself.

Imprint includes a CAPI [runtime extension](https://cluster-api.sigs.k8s.io/tasks/experimental-features/runtime-sdk/),
a webhook server that creates the MachineImages each Cluster needs and sets the images in its machines. It needs CAPI 1.15 with the `RuntimeSDK` feature gate, and only works for Clusters with a ClusterClass.

The manager serves it when `--extension-cert-dir` is set, as in the manifests of `make deploy`. CAPI does not call it until
you register it.

## Setup

1. Register the extension with an `ExtensionConfig` whose name starts with `imprint`
   ([sample](https://github.com/apedriza/imprint/blob/main/config/samples/extensionconfig.yaml)).
2. Add the patch to the ClusterClass ([sample](https://github.com/apedriza/imprint/blob/main/config/samples/clusterclass/clusterclass.yaml)):

   ```yaml
   patches:
   - name: imprint
     external:
       generatePatchesExtension: generate-patches.imprint # generate-patches.<name of the ExtensionConfig>
   ```

Each `KubevirtMachineTemplate` needs exactly one `containerDisk` volume. Imprint replaces its image.
Clusters whose ClusterClass does not have the patch are ignored.

With the kubeadm control plane, also set `spec.controlPlane.deletion.nodeDeletionTimeoutSeconds: 120` as in the sample.
With the default of 10 seconds, upgrades can leave the Node of the old control plane in the cluster, `NotReady`.

## Settings

They go in the `ExtensionConfig`. The `settings` of the patch in a ClusterClass take precedence.

| Setting | Default | |
|---|---|---|
| `repository` | Required | Where images are published, without tag. |
| `distribution` | `upstream` | `upstream` or `k0s`. See [Kubernetes distributions](../distributions/). |
| `architecture` | `amd64` | `amd64` or `arm64`. |
| `bootcImage` | CentOS Stream 10 | Operating system, as a bootc image by digest. See [Operating systems](../operating-systems/). |
| `cloudImageURL`, `cloudImageSHA256` | None | Operating system, as a disk image and its checksum, instead of `bootcImage`. |
| `credentialsSecret` | None | Secret with push access, in the namespace of each Cluster. Only used when a MachineImage is created; to change it later, edit the MachineImage. |

**Changing the repository, architecture, distribution or OS of existing Clusters** makes them look for other
MachineImages. Create those first, as explained below, and expect the machines to be replaced.

## MachineImages

Each namespace has one MachineImage per version and settings, shared by its Clusters. Its name is
`<version>-<hash of the settings>`, with a `-` instead of the `+` of k0s versions.

They are not deleted with the Clusters. **Do not delete one that a Cluster still uses**: CAPI stops
reconciling the topology of that Cluster, and its `TopologyReconciled` condition says which MachineImage is
missing. Create it again with the same name and spec. If Imprint or the registry changed in the meantime,
the image gets a new digest and the machines are replaced.

**To add the patch to a ClusterClass that already has Clusters**, create their MachineImages first: the
hook that creates them is only called for new Clusters and for upgrades. Adding it replaces the machines.

## When a Cluster does not move on

```bash
kubectl get cluster <name> -o jsonpath='{.status.conditions[?(@.type=="TopologyReconciled")].message}'
```

If it is waiting for a MachineImage, see [when it is not Ready](../machineimage/#when-it-is-not-ready). CAPI
asks again every 30 seconds.

## Security

By default CAPI does not authenticate itself to extensions, so anything that reaches the port of the
extension can start builds. `config/extension` includes a NetworkPolicy that only lets the `capi-system`
namespace in. It has no effect if the network plugin of the management cluster does not enforce
NetworkPolicies.
