---
title: How it works
description: The parts of Imprint, on its own and with Cluster API.
---

Imprint is a controller that builds images, and an optional extension that connects it to Cluster API:

```text
You ───────────────────creates──────────────────▶ MachineImage
                                                    ▲      ▲
Cluster API ──hooks──▶ Runtime extension ──creates──┘      │ watches
(optional)             (optional)                          │
                                                       Controller ──creates──▶ Build Job ──pushes──▶ OCI registry
```

- **`MachineImage`** asks for an image: Kubernetes version and distribution, architecture, OS and platform. The
  controller builds it in a Job, or reuses it if it is already in the registry, and reports it by digest. It does
  not need Cluster API. See [MachineImage](../machineimage/).
- **The runtime extension** is a webhook server in the same manager. It creates the MachineImages for clusters that
  use a ClusterClass. See [Cluster API integration](../cluster-api/).

The image has the operating system you choose, CentOS Stream 10 ([bootc](https://bootc-dev.github.io/bootc/)) by default, with
containerd, kubelet, kubeadm and kubectl, or with k0s. It is published as a KubeVirt containerDisk. See
[Operating systems](../operating-systems/). The recipes are in [images/](https://github.com/apedriza/imprint/blob/main/images).

## Standalone

1. You create a MachineImage.
2. The controller builds the image in a Job and publishes it.
3. `status.image` has the image by digest, and you [use it in your machines](../machineimage/#use-the-image).

To change the version of Kubernetes, create another MachineImage and replace the machines yourself.

## With Cluster API

CAPI calls these hooks of the extension. Bootstrap, control plane and infrastructure providers are not modified.

| Hook | What Imprint does |
|---|---|
| `BeforeClusterCreate` | Creates the MachineImage if it is missing, and blocks until it is published. |
| `BeforeClusterUpgrade` | The same, for every version the upgrade goes through. |
| `GeneratePatches` | Sets the image in each `KubevirtMachineTemplate`, for the version of its own control plane or MachineDeployment. It never waits. |

In an upgrade:

1. You change `spec.topology.version` of the Cluster.
2. CAPI calls `BeforeClusterUpgrade`. Imprint creates the MachineImage for the new version and asks CAPI to wait.
   The machines are not touched meanwhile, and they stay as they are if the build fails.
3. The controller builds the image in a Job and publishes it.
4. CAPI goes on: it asks for the patches, and Imprint sets the new image by digest.
5. CAPI replaces the control plane first and then the workers. Each new machine boots with its version of
   Kubernetes already installed.
