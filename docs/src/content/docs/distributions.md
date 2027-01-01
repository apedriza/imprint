---
title: Kubernetes distributions
description: Use images with upstream Kubernetes or with k0s.
---

Choose what the image has installed. With Cluster API, it must be what the bootstrap and control plane providers of the
machines expect.

| `distribution` | In the image | Cluster API providers | Versions |
|---|---|---|---|
| `upstream` (default) | containerd, kubelet, kubeadm and kubectl from the Kubernetes project | [kubeadm](https://cluster-api.sigs.k8s.io/reference/providers) | `v1.36.8` |
| `k0s` | The k0s binary, which includes the rest | [k0smotron](https://docs.k0smotron.io) | `v1.36.8+k0s.0` |

Both include the container images that Kubernetes needs. Choose one in the
spec of a [MachineImage](../machineimage/#build-an-image) or, with Cluster API, in the
[settings](../cluster-api/#settings) of the ClusterClass patch.

## k0s with Cluster API

:::caution[Upgrades are blocked]
Creating clusters works, but with a ClusterClass Cluster API 1.14 and later does not upgrade them. See
[below](#upgrades-are-blocked).
:::

Install the k0smotron providers next to CAPK:

```bash
clusterctl init --bootstrap k0sproject-k0smotron --control-plane k0sproject-k0smotron
```

Create the ClusterClass, called `imprint-k0s`:

```bash
kubectl apply -k config/samples/clusterclass-k0s
```

Then use it in a Cluster, with a k0s version:

```yaml
topology:
  classRef:
    name: imprint-k0s
  version: v1.36.8+k0s.0
```

k0s installs its own network plugin, so nodes become Ready without installing another.

### What the ClusterClass needs

If you write your own instead of using
[the sample](https://github.com/apedriza/imprint/blob/main/config/samples/clusterclass-k0s/clusterclass.yaml), keep these:

- **`updateStrategy: Recreate`** in the `K0sControlPlaneTemplate`. The default, `InPlace`, updates k0s inside
  the running machines, so they would no longer match their image.
- **`preInstalledK0s: true` and `k0sInstallDir: /usr/bin`**, for the control plane and the workers. Otherwise
  k0smotron downloads k0s at boot.
- **The command that writes `success`** in `/run/cluster-api/bootstrap-success.complete`. CAPK waits for that
  content, and k0smotron leaves the file empty.
- **`anonymous-auth: "true"`** in the API server, which the readiness probe of the control plane needs. k0s
  turns it off by default. RBAC still limits what anonymous requests can read.
- **`--disable-components=konnectivity-server`**. The Service that CAPK creates for the control plane only has
  the port of the API server, so nodes cannot reach konnectivity. Without it, the control plane must reach the
  nodes directly.

### Upgrades are blocked

Cluster API considers that workers are still upgrading until their kubelet reports exactly the version of the
Machine. The kubelet of k0s reports `v1.36.8+k0s` for `v1.36.8+k0s.0`, so they never finish, and changing the
version of the Cluster is rejected with `there are still MachineDeployments completing a previous upgrade`.
Sometimes the change is accepted and the machines are never replaced.

This is [an open issue](https://github.com/kubernetes-sigs/cluster-api/issues/14086) in Cluster API, not
something Imprint can work around. The `unsafe.topology.cluster.x-k8s.io/disable-update-version-check`
annotation is not enough: it only skips the first of the two checks.

Without a ClusterClass, replacing the machines with images of the new version works, but it is a manual process:
create the MachineImage, and use its `status.image` in new machine templates.
