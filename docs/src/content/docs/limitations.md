---
title: Limitations
description: What Imprint does not do yet.
---

Imprint is an experimental project.

- One infrastructure provider (CAPK), one OS (CentOS Stream 10) and two distributions (upstream and k0s).
- **Clusters with k0s cannot be upgraded with a ClusterClass** in Cluster API 1.14 and later, because of
  [an open issue](https://github.com/kubernetes-sigs/cluster-api/issues/14086). Creating them works.
- Only clusters with a ClusterClass are automated. Others can use `status.image` of a MachineImage by hand.
- Images cannot be customized without changing the recipe and rebuilding Imprint.
- **Builds are privileged.** Read the [security notes](../machineimage/#security) before installing it.
- Neither images in the registry nor MachineImages are deleted when nothing uses them.
- CAPI cannot reconcile these clusters while Imprint is down. Running machines are not affected.
- Images are not signed.
- RuntimeSDK is an alpha feature of CAPI.
- Nodes still download `kube-proxy` and CoreDNS while a cluster is being upgraded: each image only has the ones
  for its own version, and CAPI keeps the previous version of CoreDNS by default. Creating a cluster downloads
  no Kubernetes images.
- Only tested with clusters of one control plane and one worker, on virtual machines: amd64 in CI, and arm64 on
  Apple silicon.
