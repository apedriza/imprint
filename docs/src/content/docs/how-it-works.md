---
title: How it works
description: The parts of Imprint and what happens when a cluster is created or upgraded.
---

```text
Cluster API ──hooks──▶ Runtime extension ──creates──▶ MachineImage
     │                                                     │
     │ templates with the image                   Controller watches
     ▼                                                     ▼
   CAPK ──VM boots from──▶ OCI registry ◀──pushes── Build Job
```

Bootstrap, control plane and infrastructure providers are not modified.

- **`MachineImage`** asks for an image: Kubernetes version and distribution, architecture, OS and platform. The
  controller builds it in a Job, or reuses it if it is already in the registry, and reports it by digest.
  See [MachineImage](../machineimage/).
- **The runtime extension** connects it to clusters that use a ClusterClass. See
  [Cluster API integration](../cluster-api/).

| Hook | What Imprint does |
|---|---|
| `BeforeClusterCreate` | Creates the MachineImage if it is missing, and blocks until it is published. |
| `BeforeClusterUpgrade` | The same, for every version the upgrade goes through. |
| `GeneratePatches` | Sets the image in each `KubevirtMachineTemplate`, for the version of its own control plane or MachineDeployment. It never waits. |

The image has the operating system you choose, CentOS Stream 10 ([bootc](https://bootc-dev.github.io/bootc/)) by default, with
containerd, kubelet, kubeadm and kubectl, or with k0s. It is published as a KubeVirt containerDisk. See
[Operating systems](../operating-systems/). The recipes are in [images/](https://github.com/apedriza/imprint/blob/main/images).

## What happens in an upgrade

1. You change `spec.topology.version` of the Cluster.
2. CAPI calls `BeforeClusterUpgrade`. Imprint creates the MachineImage for the new version and asks CAPI to wait.
   The machines are not touched meanwhile, and they stay as they are if the build fails.
3. The controller builds the image in a Job and publishes it.
4. CAPI goes on: it asks for the patches, and Imprint sets the new image by digest.
5. CAPI replaces the control plane first and then the workers. Each new machine boots with its version of
   Kubernetes already installed.
