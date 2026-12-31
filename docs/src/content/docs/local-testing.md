---
title: Local testing
description: Run the e2e tests on your machine.
---

There are three e2e tests: `TestUpstream`, with CentOS Stream; `TestUbuntu`, with a cloud image; and `TestK0s`. Each
one creates a Cluster with one control plane and one worker, and checks that no Kubernetes image is downloaded at
boot. The first two also upgrade it, but
[Cluster API blocks upgrades with k0s](../distributions/#upgrades-are-blocked). They need Linux with KVM, kind, kubectl and
clusterctl, about 20 GB of memory and 30 GB of disk, and take about 20 minutes each.

```bash
make docker-build IMG=imprint:e2e
```

```bash
make docker-build-builder BUILDER_IMG=imprint-builder:e2e
```

```bash
IMG=imprint:e2e BUILDER_IMG=imprint-builder:e2e hack/e2e-up.sh
```

```bash
make test-e2e
```

```bash
hack/e2e-down.sh
```

In CI, the [E2E workflow](https://github.com/apedriza/imprint/blob/main/.github/workflows/e2e.yml) does the same on amd64 for every push to `main`, once a
week and when started by hand.

| Variable | |
|---|---|
| `CONTAINER_TOOL`, `KIND_EXPERIMENTAL_PROVIDER` | Set both to `podman` to use it instead of Docker. |
| `E2E_RUN` | `TestUpstream`, `TestUbuntu` or `TestK0s`, to run only one with `make test-e2e`. |
| `E2E_VERSION`, `E2E_UPGRADE_VERSION` | Kubernetes versions for `TestUpstream` and `TestUbuntu`. |
| `E2E_K0S_VERSION`, `E2E_K0S_UPGRADE_VERSION` | k0s versions for `TestK0s`. Without the second one, which is the default, it does not upgrade. |
| `E2E_KEEP=1` | Keeps the Cluster after the test. Use it with `E2E_RUN`, because all tests use the same name. |
| `E2E_SETTINGS`, `E2E_OS_IMAGE` | Another [operating system](../operating-systems/): its settings, one per line, and part of the name that nodes report, such as `Fedora`. |
| `E2E_CONFIG=config-apple-silicon` | Workarounds for Apple silicon, see below. |

With Go 1.27 installed, run the linter as `GOTOOLCHAIN=go1.26.5 make lint`.

## Clusters on KubeVirt in kind

- **CAPK never sees the VMs as bootstrapped.** The network plugin of kind does not answer ARP between a
  bridged VM and pods on the same node. `hack/e2e-up.sh` sets `net.ipv4.conf.all.proxy_arp=1` in the kind
  node. Set it again if the node restarts.
- **Do not use `masquerade`.** Every VM gets the same internal IP, which breaks the network plugin of the
  workload cluster.

## Apple silicon

Verified on an M3 Pro (macOS 15) with arm64 images, in a Lima VM with Fedora 44 and kernel 7.3.11
(`--vm-type=vz --nested-virt`), using podman.

- **Guests hang early in boot.** Nested KVM loses MSIs delivered through the GIC ITS (seen on kernels 6.19
  and 7.3). [its-off-hook.sh](https://github.com/apedriza/imprint/blob/main/test/e2e/config-apple-silicon/its-off-hook.sh) turns the ITS off. It needs
  `disableHotplug` and `placePCIDevicesOnRootComplex`, because PCIe root ports require MSI-X, and the
  `Sidecar` feature gate of KubeVirt.
- **etcd loses its leader when a second control plane joins.** `fdatasync` takes over 300 ms at times inside
  the guests, and etcd expects heartbeats every 100 ms. The configuration for Apple silicon relaxes its
  timeouts and skips fsync, which is only acceptable in a test.
- **Guests become very slow and `kubeadm init` times out.** It happened after several builds: hashing 200 MB
  took 11 seconds in a guest and under 0.3 in the VM hosting it. Restarting the Lima VM fixed it. Fragmented
  memory is the likely cause, but this was not confirmed.
