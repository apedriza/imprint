#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Kubernetes as published by its project, for kubeadm: containerd, kubelet, kubeadm and kubectl.
# See ../../builder/build.sh for what a distribution has to do.
#
# Usage: build.sh <root>
set -euo pipefail

CONTAINERD_VERSION=2.4.3
RUNC_VERSION=1.6.1
CNI_PLUGINS_VERSION=1.10.0
CRICTL_VERSION=1.38.0

root="$1"
. "$(dirname "$0")/../download.sh"
work="$(mktemp -d /work/upstream.XXXXXX)"
github=https://github.com
mkdir -p "${root}/usr/bin" "${root}/usr/share/imprint/cni-bin" "${root}/etc/containerd" \
  "${root}/etc/kubernetes/manifests" "${root}/opt"

echo "==> Downloading containerd ${CONTAINERD_VERSION} and Kubernetes ${KUBERNETES_VERSION}"
file="containerd-${CONTAINERD_VERSION}-linux-${arch}.tar.gz"
url="${github}/containerd/containerd/releases/download/v${CONTAINERD_VERSION}/${file}"
download "${url}" "${work}/${file}" "${file}" "${url}.sha256sum"
tar -C "${root}/usr" --no-same-owner -xzf "${work}/${file}"
url="${github}/opencontainers/runc/releases/download/v${RUNC_VERSION}"
download "${url}/runc.${arch}" "${work}/runc" "runc.${arch}" "${url}/runc.sha256sum"
install -m 0755 "${work}/runc" "${root}/usr/bin/runc"
file="cni-plugins-linux-${arch}-v${CNI_PLUGINS_VERSION}.tgz"
download "${github}/containernetworking/plugins/releases/download/v${CNI_PLUGINS_VERSION}/${file}" \
  "${work}/${file}" "${file}"
tar -C "${root}/usr/share/imprint/cni-bin" --no-same-owner -xzf "${work}/${file}"
file="crictl-v${CRICTL_VERSION}-linux-${arch}.tar.gz"
download "${github}/kubernetes-sigs/cri-tools/releases/download/v${CRICTL_VERSION}/${file}" \
  "${work}/${file}" "${file}"
tar -C "${root}/usr/bin" --no-same-owner -xzf "${work}/${file}"
for file in kubelet kubeadm kubectl; do
  download "https://dl.k8s.io/release/${KUBERNETES_VERSION}/bin/linux/${arch}/${file}" "${work}/${file}" "${file}"
  install -m 0755 "${work}/${file}" "${root}/usr/bin/${file}"
done

# CNI DaemonSets install plugins in /opt/cni/bin, and /opt can be read-only. imprint.conf in tmpfiles.d seeds
# the writable copy at boot.
ln -s /var/opt/cni "${root}/opt/cni"
# Kubernetes up to 1.35 mounts this from the controller manager and expects to create it, but /usr can be
# read-only.
mkdir -p "${root}/usr/libexec/kubernetes/kubelet-plugins/volume/exec"

# Bake the images kubeadm needs, so nodes start without pulling Kubernetes from a registry.
# They share one OCI layout; imprint-images.service imports it into containerd at first boot.
echo "==> Downloading the container images of Kubernetes"
layout="${work}/layout"
images="${root}/usr/share/imprint/images"
"${root}/usr/bin/kubeadm" config images list --kubernetes-version "${KUBERNETES_VERSION}" > "${images}.txt"
while read -r image; do
  skopeo copy --quiet --retry-times 3 "docker://${image}" "oci:${layout}:${image}"
done < "${images}.txt"
# containerd takes the image name from its own annotation, not from the OCI one.
python3 - "${layout}/index.json" <<'PYTHON'
import json, sys
with open(sys.argv[1]) as f:
    index = json.load(f)
for manifest in index["manifests"]:
    annotations = manifest["annotations"]
    annotations["io.containerd.image.name"] = annotations["org.opencontainers.image.ref.name"]
with open(sys.argv[1], "w") as f:
    json.dump(index, f)
PYTHON
tar -C "${layout}" -cf "${images}.tar" .

# Use the baked pause image for sandboxes as well.
pause="$(grep '/pause:' "${images}.txt")"
config="${root}/etc/containerd/config.toml"
"${root}/usr/bin/containerd" config default |
  sed -e 's/SystemdCgroup = false/SystemdCgroup = true/' -e "s#^\( *sandbox = \).*#\1'${pause}'#" > "${config}"
grep -q 'SystemdCgroup = true' "${config}"
grep -q "sandbox = '${pause}'" "${config}"
rm -rf "${work}"
