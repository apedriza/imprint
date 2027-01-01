---
title: Limitations
description: What Imprint does not do yet.
---

Imprint is an experimental project.

- One platform (KubeVirt) and two distributions (upstream and k0s).
- Two kinds of [operating systems](../operating-systems/): bootc images of the Fedora family, and cloud images with apt and an
  ext4 root. Only CentOS Stream 10 and Ubuntu 24.04 are tested in CI.
- What Imprint installs cannot be changed without rebuilding it. The operating system can be your own image.
- **Builds are privileged.** Read the [security notes](../machineimage/#security) before installing it.
- Neither images in the registry nor MachineImages are deleted when nothing uses them.
- Images are not signed.
- The manifests need cert-manager, even to use Imprint without Cluster API.
- The e2e tests only boot the images in machines created by Cluster API, in clusters of one control plane and one
  worker, on virtual machines: amd64 in CI, and arm64 on Apple silicon.

## With Cluster API

- Only clusters with a ClusterClass are automated, with CAPK as the infrastructure provider. Others can use
  `status.image` of a MachineImage by hand.
- **Clusters with k0s cannot be upgraded with a ClusterClass** in Cluster API 1.14 and later, because of
  [an open issue](https://github.com/kubernetes-sigs/cluster-api/issues/14086). Creating them works.
- CAPI cannot reconcile these clusters while Imprint is down. Running machines are not affected.
- RuntimeSDK is an alpha feature of CAPI.
- Nodes still download `kube-proxy` and CoreDNS while a cluster is being upgraded: each image only has the ones
  for its own version, and CAPI keeps the previous version of CoreDNS by default. Creating a cluster downloads
  no Kubernetes images.
