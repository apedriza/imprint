---
title: Operating systems
description: Choose the system of the nodes, from a bootc image or a cloud image.
---

Without choosing one, nodes run CentOS Stream 10 (bootc). To use another, say where its image is. There are two
kinds:

| | `bootc` | `cloudImage` |
|---|---|---|
| What it is | A system published as a container image | A disk with the system installed, published for clouds |
| Systems | Fedora family: Fedora, CentOS Stream, RHEL | With apt: Ubuntu, Debian |
| Needs | `dnf`, and the packages of its version in the containerd repository of Docker | cloud-init and an ext4 root filesystem |
| `/usr` in the nodes | Read-only | Writable, as in any other machine with that system |
| Tested in CI | CentOS Stream 10 | Ubuntu 24.04 |
| Tested by hand | Fedora 44, on arm64 | Ubuntu 24.04 with k0s, on arm64 |

Imprint installs Kubernetes in both without booting them, and in both cases nodes are replaced, never updated in
place. That is why the automatic updates of apt and snap are turned off in cloud images.

Being in a supported family does not mean that a system was tested. Try it in a test cluster first.

## In a MachineImage

```yaml
spec:
  kubernetesVersion: v1.36.8
  os:
    cloudImage:
      url: https://cloud-images.ubuntu.com/releases/noble/release-20261213/ubuntu-24.04-server-cloudimg-amd64.img
      sha256: ce8aacfc51dca2628edf87901336f21d0443bb9961d8523e727f33d76c2c77e2
  platform:
    kubevirt:
      repository: registry.example.com/images/node
```

- **The digest or the checksum is required**, so that the same MachineImage always gives the same system.
- **Use a URL whose content does not change.** Ubuntu replaces the files in `release/` and deletes old dated
  releases after some months. Keep a copy of the ones you use on your own server: the checksum, not the URL, is
  what identifies the system.
- **Cloud images are for one architecture**, which must be the one of the MachineImage.

## With Cluster API

Use the [settings](../cluster-api/#settings) of the extension or of the patch, with the same rules. For Ubuntu:

```yaml
settings:
  repository: registry.example.com/images/node
  architecture: amd64
  cloudImageURL: https://cloud-images.ubuntu.com/releases/noble/release-20261213/ubuntu-24.04-server-cloudimg-amd64.img
  cloudImageSHA256: ce8aacfc51dca2628edf87901336f21d0443bb9961d8523e727f33d76c2c77e2
```

For a bootc image, by digest:

```yaml
settings:
  repository: registry.example.com/images/node
  bootcImage: quay.io/fedora/fedora-bootc@sha256:<digest>
```

Changing the system of existing Clusters replaces their machines. Create the new MachineImages first, as explained in
[Settings](../cluster-api/#settings).

## Allowed sources

Builds run code of the chosen system with privileges, so only these sources are allowed by default:

- `quay.io/centos-bootc/`
- `quay.io/fedora/`
- `https://cloud-images.ubuntu.com/`

To change them, set `--allowed-os-sources` in the manager to a comma-separated list of prefixes. End each one with
a slash. `*` allows any, which **gives root on the build nodes to whoever can create MachineImages**. A MachineImage
with another source gets the `InvalidSpec` reason.

## Your own image

For agents, certificates or settings of your organization, build your own bootc image from one of the supported
ones, push it to a registry that the builds can read without credentials, and allow that repository.
