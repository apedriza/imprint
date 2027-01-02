---
title: MachineImage
description: Build a node image, use it, and what each condition means.
---

A `MachineImage` asks Imprint for an OS image with Kubernetes preinstalled.
You can create it yourself, without Cluster API. With the [Cluster API integration](../cluster-api/), Imprint creates
the ones each Cluster needs.

## Build an image

If the registry needs credentials, create a Secret with push access in the namespace of the MachineImage:

```bash
kubectl create secret docker-registry registry-credentials --docker-server=<registry> --docker-username=<user> --docker-password=<password>
```

```yaml
apiVersion: imprint.dev/v1alpha1
kind: MachineImage
metadata:
  name: node-v1.36.8
spec:
  kubernetesVersion: v1.36.8
  distribution: upstream # or k0s, with a version such as v1.36.8+k0s.0
  architecture: amd64 # or arm64
  platform:
    kubevirt:
      repository: registry.example.com/images/node
      credentialsSecretRef: # only if the registry needs it
        name: registry-credentials
```

Without `os`, it has CentOS Stream 10. See [Operating systems](../operating-systems/) and
[Kubernetes distributions](../distributions/). Everything except the credentials is immutable: for another version,
create another MachineImage. All the fields are in the [API reference](../api-reference/).

```bash
kubectl wait machineimage node-v1.36.8 --for=condition=Ready --timeout=1h
```

## Use the image

`status.image` has the published image, by digest:

```bash
kubectl get machineimage node-v1.36.8 -o jsonpath='{.status.image}'
```

It is a KubeVirt containerDisk, so it can be the root disk of any VirtualMachine, also in another cluster. Kubernetes is
installed but not configured: create or join the cluster at boot, for example with cloud-init. These are the volumes of
a VirtualMachine that starts a new cluster with kubeadm:

```yaml
volumes:
- name: root
  containerDisk:
    image: <status.image>
    # imagePullSecret: <Secret>, for a private registry
- name: cloudinit
  cloudInitNoCloud:
    userData: |
      #cloud-config
      runcmd:
      - kubeadm init --kubernetes-version v1.36.8
```

Cluster API without a ClusterClass can also use it: set it in the `containerDisk` of your `KubevirtMachineTemplate`.

## How a build works

1. The controller hashes everything that defines the image: the recipe in `images/`, the digest of
   the operating system, the Kubernetes version and distribution, the architecture and the format. The tag is
   `<version>-<architecture>-<hash>`, with a `-` instead of the `+` of k0s versions.
2. If the tag is already in the registry, it is reused and nothing is built.
3. Otherwise a Job in the `imprint-builds` namespace builds it. Its first container, `disk`, installs Kubernetes in
   the operating system and writes a qcow2 disk; then `publish` pushes it. MachineImages asking for the
   same image in the same repository share that Job, and its credentials are the ones of the
   MachineImage that started it.
4. `status.image` gets the image by digest and `Ready` becomes `True`. From then on it never changes,
   not even when Imprint is upgraded with a new recipe.

## When it is not Ready

| Reason | Meaning |
|---|---|
| `Building` | The Job is running. |
| `BuildRetrying` | Some attempts failed; the Job is trying again. |
| `BuildFailed` | All attempts failed (3 by default, see `--max-build-attempts`), or the build took over an hour. Read the logs of the containers of the Job, and delete the Job to try again. |
| `ImageNotFound` | The Job finished, but the registry does not have the image. |
| `RegistryError` | The registry could not be queried. Checked again every 30 seconds. |
| `InvalidCredentials` | The Secret is missing, has the wrong type or has no entry for the registry. |
| `InvalidSpec` | The spec cannot be built, for example because `repository` includes a tag or the source of the `os` is not allowed. |

## Moving from earlier versions

The spec changed: `repository` and `credentialsSecretRef` are now in `platform.kubevirt`, `format` is gone, and `os`
replaces `baseOS`. Before upgrading Imprint, save your MachineImages and delete them; then create them again with the
same names and the new spec. With Cluster API, the settings of the `ExtensionConfig` do not change, except `baseOS`.

This version also has a new recipe, so those images are built again, and **the machines of existing Cluster API
Clusters are replaced**.

## Deleting

Deleting a MachineImage deletes its Job, the build pods and the copied credentials, unless another
MachineImage is waiting for the same Job. **The image stays in the registry**, because machines may
still use it. Remove it there yourself once nothing does. If it is rebuilt later, its digest will be
different.

## Security

- **Builds are privileged.** They need loop devices and mounts, so a build pod is effectively root on
  its node. They run in their own namespace with a ServiceAccount that has no permissions and no
  mounted token. That limits the exposure but does not remove it: consider dedicated build nodes.
- **The registry credentials are only mounted in the container that publishes**, which has no privileges and does
  not run code of the operating system. It is not a complete barrier: the other container is root on the same node.
- **Who can create MachineImages** can start those Jobs. Builds run code of the operating system it chooses, so
  only the [sources that the operator of Imprint allows](../operating-systems/#allowed-sources) are accepted. Allowing
  one that others can publish to gives them root on the build nodes.
- **Do not give users access to `imprint-builds`.** It holds copies of the registry credentials while
  builds run.
- **The controller can read any Secret by name**, because MachineImages can live in any namespace. It
  only reads the ones they reference, in their own namespace.
