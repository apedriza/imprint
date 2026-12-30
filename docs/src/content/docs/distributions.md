---
title: Kubernetes distributions
description: Use images with upstream Kubernetes or with k0s.
---

The distribution of an image must be the one that the bootstrap and control plane providers of the machines
expect.

| `distribution` | In the image | Providers | Versions |
|---|---|---|---|
| `upstream` (default) | containerd, kubelet, kubeadm and kubectl from the Kubernetes project | [kubeadm](https://cluster-api.sigs.k8s.io/reference/providers) | `v1.36.8` |
| `k0s` | The k0s binary, which includes the rest | [k0smotron](https://docs.k0smotron.io) | `v1.36.8+k0s.0` |

Both include the container images that Kubernetes needs. Choose one in the
[settings](../cluster-api/#settings) of the ClusterClass patch, or in the spec of a MachineImage.

## k0s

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
