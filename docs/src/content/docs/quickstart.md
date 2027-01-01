---
title: Quickstart
description: Install Imprint, and build an image on its own or create a cluster with Cluster API.
---

Imprint can be used [standalone](#standalone-build-an-image), to build images, or
[with Cluster API](#with-cluster-api-create-a-cluster), which then uses them in its clusters. Both start with the same
installation.

You need a Kubernetes cluster with:

- Nodes of the architecture of the images, with room for privileged builds.
- [cert-manager](https://cert-manager.io). The manifests always include the Cluster API extension, which needs a
  certificate, even if you do not use it.
- An OCI registry that both the build Jobs and the nodes that run the machines can reach.

## Install Imprint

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

## Standalone: build an image

Set your repository, architecture and credentials in
[config/samples/v1alpha1_machineimage.yaml](https://github.com/apedriza/imprint/blob/main/config/samples/v1alpha1_machineimage.yaml), then create it and wait for the
build, which takes a few minutes:

```bash
kubectl apply -f config/samples/v1alpha1_machineimage.yaml
```

```bash
kubectl wait machineimage machineimage-sample --for=condition=Ready --timeout=1h
```

```bash
kubectl get machineimage machineimage-sample -o jsonpath='{.status.image}'
```

The last command prints the image by digest. See [how to use it](../machineimage/#use-the-image).

## With Cluster API: create a cluster

The cluster where Imprint runs must be a management cluster that also has:

- [KubeVirt](https://kubevirt.io).
- CAPI with the kubeadm providers and [CAPK](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt),
  installed with `EXP_RUNTIME_SDK=true`. `clusterctl` also installs cert-manager. For k0s, see
  [Kubernetes distributions](../distributions/).

You do not need to create MachineImages: Imprint does it for each Cluster. Set your repository, architecture and
credentials in [config/samples/extensionconfig.yaml](https://github.com/apedriza/imprint/blob/main/config/samples/extensionconfig.yaml), then register the
extension and create the ClusterClass:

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
