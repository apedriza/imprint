---
title: Quickstart
description: Install Imprint and create a cluster from an image it builds.
---

You need a management cluster with:

- [KubeVirt](https://kubevirt.io), and nodes of the architecture of the images with room for privileged builds.
- CAPI with the kubeadm providers and [CAPK](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt),
  installed with `EXP_RUNTIME_SDK=true`. This also installs cert-manager. For k0s, see
  [Kubernetes distributions](../distributions/).
- An OCI registry that both the build Jobs and the nodes can reach.

There are no published releases yet, so build and push both images. They must come from the same commit.

```bash
make docker-build docker-push IMG=<registry>/imprint:dev
```

```bash
make docker-build-builder docker-push-builder BUILDER_IMG=<registry>/imprint-builder:dev
```

```bash
make deploy IMG=<registry>/imprint:dev BUILDER_IMG=<registry>/imprint-builder:dev
```

Set your repository, architecture and credentials in
[config/samples/extensionconfig.yaml](https://github.com/apedriza/imprint/blob/main/config/samples/extensionconfig.yaml), then register the extension
and create the ClusterClass:

```bash
kubectl apply -f config/samples/extensionconfig.yaml
```

```bash
kubectl apply -k config/samples/clusterclass
```

Create a Cluster. The first one waits for its image, which takes a few minutes:

```bash
kubectl apply -f config/samples/cluster.yaml
```

```bash
kubectl get machineimages,machines -w
```

Nodes only become Ready after you install a network plugin in the new cluster. To upgrade, change the version:

```bash
kubectl patch cluster demo --type merge -p '{"spec":{"topology":{"version":"v1.36.8"}}}'
```
