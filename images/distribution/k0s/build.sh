#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# k0s, which includes containerd and the kubelet. k0smotron installs and starts its service with cloud-init.
# See ../../builder/build.sh for what a distribution has to do.
#
# Usage: build.sh <root>
set -euo pipefail

root="$1"
. "$(dirname "$0")/../download.sh"
work="$(mktemp -d /work/k0s.XXXXXX)"
mkdir -p "${root}/usr/bin" "${root}/usr/share/imprint" "${root}/opt"

echo "==> Downloading k0s ${KUBERNETES_VERSION}"
release="https://github.com/k0sproject/k0s/releases/download/${KUBERNETES_VERSION/+/%2B}"
binary="k0s-${KUBERNETES_VERSION}-${arch}"
download "${release}/${binary/+/%2B}" "${work}/k0s" "${binary}" "${release}/sha256sums.txt"
install -m 0755 "${work}/k0s" "${root}/usr/bin/k0s"
[[ "$("${root}/usr/bin/k0s" version)" == "${KUBERNETES_VERSION}" ]]
# All the images k0s needs, so nodes start without pulling them from a registry. Its name depends on the
# version: k0s-airgap-bundle-<version>-<arch> up to 1.35, and -linux-<arch>.tar since 1.36.
bundle="$(curl -fsSL --retry 5 "${release}/sha256sums.txt" | awk '{print $2}' | tr -d '*' |
  grep -E "^k0s-airgap-bundle-.*-${arch}(\.tar)?\$" | grep -v windows)"
download "${release}/${bundle/+/%2B}" "${work}/bundle" "${bundle}" "${release}/sha256sums.txt"
install -m 0644 "${work}/bundle" "${root}/usr/share/imprint/images.tar"

# k0s installs the CNI plugins in /opt/cni/bin, and /opt can be read-only.
ln -s /var/opt/cni "${root}/opt/cni"
# Mounted by the controller manager and the kubelet, which expect to create it.
mkdir -p "${root}/usr/libexec/k0s/kubelet-plugins/volume/exec"
rm -rf "${work}"
