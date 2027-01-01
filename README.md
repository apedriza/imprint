# Imprint

<img src="docs/src/assets/logo.webp" alt="Imprint logo" width="180" align="right">

Imprint builds OS images with Kubernetes preinstalled. Machines boot with everything installed, including the
Kubernetes container images, so at boot they only need what is specific to each one: join token, certificates and
node configuration.

There are two ways to use it:

- **Standalone.** Create a `MachineImage`, and Imprint builds the image, publishes it in your registry and gives you
  its digest. What you do with it is up to you. Cluster API is not needed.
- **With [Cluster API](https://cluster-api.sigs.k8s.io) (CAPI).** Imprint also includes a runtime extension, a webhook
  server that CAPI calls. Change the version of a Cluster, and Imprint builds the new image before CAPI replaces the
  machines.

Documentation: <https://apedriza.github.io/imprint/>

> Imprint is an experimental project. Read the [limitations](#limitations) first.

## Architecture

```mermaid
flowchart LR
  user[You] -- create --> mi
  capi[Cluster API<br/>optional] -- hooks --> ext
  subgraph imprint [Imprint manager]
    ext[Runtime extension<br/>optional] -- creates and reads --> mi[(MachineImage)]
    ctrl[Controller] -- watches --> mi
  end
  ctrl -- creates --> job[Build Job<br/>privileged]
  job -- pushes --> reg[(OCI registry)]
  reg -- image by digest --> vm[KubeVirt VMs]
```

- **`MachineImage`** asks for an image: Kubernetes version and distribution, architecture, OS and platform. The
  controller builds it in a Job, or reuses it if it is already in the registry, and reports it by digest. This is
  all that standalone use needs. See [MachineImage](docs/src/content/docs/machineimage.md).
- **The runtime extension** creates the MachineImages for you in CAPI clusters that use a ClusterClass, and sets the
  images in their machines. The CAPI providers are not modified. See
  [Cluster API integration](docs/src/content/docs/cluster-api.md).

| Hook | What Imprint does |
|---|---|
| `BeforeClusterCreate` | Creates the MachineImage if it is missing, and blocks until it is published. |
| `BeforeClusterUpgrade` | The same, for every version the upgrade goes through. |
| `GeneratePatches` | Sets the image in each `KubevirtMachineTemplate`, for the version of its own control plane or MachineDeployment. It never waits. |

The image has the operating system you choose, CentOS Stream 10 ([bootc](https://bootc-dev.github.io/bootc/)) by default, with
containerd, kubelet, kubeadm and kubectl, or with k0s. It is published as a KubeVirt containerDisk. See
[Operating systems](docs/src/content/docs/operating-systems.md). The recipes are in [images/](images).

## Quickstart

You need a Kubernetes cluster with:

- Nodes of the architecture of the images, with room for privileged builds.
- [cert-manager](https://cert-manager.io). The manifests always include the Cluster API extension, which needs a
  certificate, even if you do not use it.
- An OCI registry that both the build Jobs and the nodes that run the machines can reach.

### Install Imprint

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

### Standalone: build an image

Set your repository, architecture and credentials in
[config/samples/v1alpha1_machineimage.yaml](config/samples/v1alpha1_machineimage.yaml), then create it and wait for the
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

The last command prints the image by digest. See [how to use it](docs/src/content/docs/machineimage.md#use-the-image).

### With Cluster API: create a cluster

The cluster where Imprint runs must be a management cluster that also has:

- [KubeVirt](https://kubevirt.io).
- CAPI with the kubeadm providers and [CAPK](https://github.com/kubernetes-sigs/cluster-api-provider-kubevirt),
  installed with `EXP_RUNTIME_SDK=true`. `clusterctl` also installs cert-manager. For k0s, see
  [Kubernetes distributions](docs/src/content/docs/distributions.md).

You do not need to create MachineImages: Imprint does it for each Cluster. Set your repository, architecture and
credentials in [config/samples/extensionconfig.yaml](config/samples/extensionconfig.yaml), then register the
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

## Limitations

- One platform (KubeVirt) and two distributions (upstream and k0s).
- Two kinds of [operating systems](docs/src/content/docs/operating-systems.md): bootc images of the Fedora family, and cloud images with apt and an
  ext4 root. Only CentOS Stream 10 and Ubuntu 24.04 are tested in CI.
- What Imprint installs cannot be changed without rebuilding it. The operating system can be your own image.
- **Builds are privileged.** Read the [security notes](docs/src/content/docs/machineimage.md#security) before installing it.
- Neither images in the registry nor MachineImages are deleted when nothing uses them.
- Images are not signed.
- The manifests need cert-manager, even to use Imprint without Cluster API.
- The e2e tests only boot the images in machines created by Cluster API, in clusters of one control plane and one
  worker, on virtual machines: amd64 in CI, and arm64 on Apple silicon.

With Cluster API:

- Only clusters with a ClusterClass are automated, with CAPK as the infrastructure provider. Others can use
  `status.image` of a MachineImage by hand.
- **Clusters with k0s cannot be upgraded with a ClusterClass** in Cluster API 1.14 and later, because of
  [an open issue](https://github.com/kubernetes-sigs/cluster-api/issues/14086). Creating them works.
- CAPI cannot reconcile these clusters while Imprint is down. Running machines are not affected.
- RuntimeSDK is an alpha feature of CAPI.
- Nodes still download `kube-proxy` and CoreDNS while a cluster is being upgraded: each image only has the ones
  for its own version, and CAPI keeps the previous version of CoreDNS by default. Creating a cluster downloads
  no Kubernetes images.

## Development

```bash
make test lint
```

`make tilt-up` runs the manager in a kind cluster and updates it when the code changes. Add `DEBUG=true` to attach a
debugger. See [development environment](docs/src/content/docs/development.md).

`make test-e2e` creates real clusters, and upgrades the ones without k0s, in the environment made by
[hack/e2e-up.sh](hack/e2e-up.sh), which needs Linux with KVM. See [local testing](docs/src/content/docs/local-testing.md).

## License

[Apache 2.0](LICENSE)
