#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Installs Kubernetes in the disk image that a distribution publishes for clouds, without booting it.
# ../builder/build.sh runs it with the same environment and publishes the result.
#
# Usage: build.sh <output.qcow2>
#
# Nothing machine-specific or secret may be added to the disk. Never enable "set -x" here.
set -euo pipefail

# Keep in sync with ../bootc/Containerfile.
CONTAINERD_VERSION=2.4.3
RUNC_VERSION=1.6.1
CNI_PLUGINS_VERSION=1.10.0
CRICTL_VERSION=1.38.0
# Cloud images are only a few GB. cloud-init grows the root again if the disk of the machine is larger.
DISK_SIZE=10G

output="$1"
recipe="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d /work/cloud-image.XXXXXX)"
root="${work}/root"
mkdir "${root}"
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "unsupported architecture" >&2; exit 1 ;;
esac

fail() { echo "error: $*" >&2; exit 1; }
cleanup() { if mountpoint -q "${root}"; then umount -R -l "${root}"; fi; }
trap cleanup EXIT

# download <url> <file> [name in the checksum file] [checksum url]: checks it against the published checksum.
download() {
  curl -fsSL --retry 5 -o "$2" "$1"
  local sums
  sums="$(curl -fsSL --retry 5 "${4:-$1.sha256}")"
  # The file has either only the checksum or lines with names.
  awk -v name="${3:-}" -v file="$2" \
    '{n = $2; sub(/^\*/, "", n)} NF == 1 || n == name {print $1 "  " file; exit}' <<<"${sums}" |
    sha256sum --check --strict --quiet -
}

echo "==> Downloading ${CLOUD_IMAGE_URL}"
curl -fsSL --retry 5 -o "${work}/os.img" "${CLOUD_IMAGE_URL}"
echo "${CLOUD_IMAGE_SHA256}  ${work}/os.img" | sha256sum --check --strict --quiet -
info="$(qemu-img info --output json "${work}/os.img")"
format="$(python3 -c 'import json, sys; print(json.load(sys.stdin)["format"])' <<<"${info}")"
# It could read other files of the build pod.
if grep -q '"backing-filename"' <<<"${info}"; then fail "the image refers to another file"; fi
qemu-img convert -f "${format}" -O raw "${work}/os.img" "${work}/disk.raw"
rm "${work}/os.img"

# Give the last partition of the disk, which is the root, the rest of the space.
truncate -s ">${DISK_SIZE}" "${work}/disk.raw"
partitions() { sfdisk --json "${work}/disk.raw"; }
if ! partitions >/dev/null 2>&1; then fail "the image is not a disk with partitions"; fi
if grep -q '"label": *"gpt"' <<<"$(partitions)"; then
  sfdisk --quiet --relocate gpt-bak-std "${work}/disk.raw"
fi
largest='
import json, sys
table = json.load(sys.stdin)["partitiontable"]
root = max(table["partitions"], key=lambda p: p["size"])
print(root["node"].removeprefix(sys.argv[1]).lstrip("p"), root["start"], root["size"])'
read -r number _ _ <<<"$(partitions | python3 -c "${largest}" "${work}/disk.raw")"
echo ", +" | sfdisk --quiet --no-reread -N "${number}" "${work}/disk.raw"
read -r number start size <<<"$(partitions | python3 -c "${largest}" "${work}/disk.raw")"

# Partitions have no device in a container, so use their offset. Other builds on the node may take the same
# free device, or one that did not exist when this container started.
loop=""
for _ in $(seq 20); do
  # It adds "(lost)" to the devices that this container does not have.
  candidate="$(losetup --find)"
  candidate="${candidate%% *}"
  if [[ ! -e "${candidate}" ]]; then mknod "${candidate}" b 7 "${candidate#/dev/loop}" || true; fi
  if losetup --offset $((start * 512)) --sizelimit $((size * 512)) "${candidate}" "${work}/disk.raw"; then
    loop="${candidate}"
    break
  fi
  sleep 1
done
[[ -n "${loop}" ]] || fail "no loop device is available"
filesystem="$(blkid -p -s TYPE -o value "${loop}" || true)"
if [[ "${filesystem}" != ext4 ]]; then
  losetup --detach "${loop}"
  fail "the root filesystem is ${filesystem:-unknown}, and only ext4 is supported"
fi
e2fsck -fp "${loop}" || [[ $? -eq 1 ]]
resize2fs "${loop}"
mount "${loop}" "${root}"
# The kernel detaches it when it is unmounted, even if this container is killed.
losetup --detach "${loop}"

[[ -x "${root}/usr/bin/apt-get" ]] || fail "only distributions with apt are supported"
[[ -x "${root}/usr/bin/cloud-init" ]] || fail "the image has no cloud-init"
grep '^PRETTY_NAME=' "${root}/etc/os-release"

mount -t proc proc "${root}/proc"
mount -t sysfs -o ro sysfs "${root}/sys"
mount --rbind /dev "${root}/dev"
mount --make-rslave "${root}/dev"
mount -t tmpfs tmpfs "${root}/run"
mount -t tmpfs tmpfs "${root}/tmp"
# Usually a link to a file that systemd-resolved creates in /run.
resolv="$(chroot "${root}" realpath -m /etc/resolv.conf)"
if [[ "${resolv}" == /run/* ]]; then
  mkdir -p "$(dirname "${root}${resolv}")"
  cp /etc/resolv.conf "${root}${resolv}"
elif [[ -f "${root}${resolv}" ]]; then
  mount --bind /etc/resolv.conf "${root}${resolv}"
fi

echo "==> Installing the packages Kubernetes needs"
chroot "${root}" /bin/bash -euo pipefail <<'CHROOT'
export DEBIAN_FRONTEND=noninteractive
apt-get -q update
apt-get -qy install --no-install-recommends ca-certificates conntrack iptables qemu-guest-agent
apt-get clean
rm -rf /var/lib/apt/lists/* /var/log/apt/* /var/log/dpkg.log
# Nodes are replaced, never updated in place.
systemctl mask apt-daily.timer apt-daily-upgrade.timer unattended-upgrades.service \
  snapd.service snapd.socket snapd.seeded.service snapd.snap-repair.timer
CHROOT

mkdir -p "${root}/usr/share/imprint" "${root}/opt/cni/bin"
github=https://github.com

install_upstream() {
  local file url image layout pause
  echo "==> Installing containerd ${CONTAINERD_VERSION} and Kubernetes ${KUBERNETES_VERSION}"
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
  tar -C "${root}/opt/cni/bin" --no-same-owner -xzf "${work}/${file}"
  file="crictl-v${CRICTL_VERSION}-linux-${arch}.tar.gz"
  download "${github}/kubernetes-sigs/cri-tools/releases/download/v${CRICTL_VERSION}/${file}" \
    "${work}/${file}" "${file}"
  tar -C "${root}/usr/bin" --no-same-owner -xzf "${work}/${file}"
  for file in kubelet kubeadm kubectl; do
    download "https://dl.k8s.io/release/${KUBERNETES_VERSION}/bin/linux/${arch}/${file}" "${work}/${file}" "${file}"
    install -m 0755 "${work}/${file}" "${root}/usr/bin/${file}"
  done

  # Same as in ../bootc/Containerfile.
  chroot "${root}" kubeadm config images list --kubernetes-version "${KUBERNETES_VERSION}" \
    > "${root}/usr/share/imprint/images.txt"
  layout="${work}/layout"
  while read -r image; do
    skopeo copy --quiet --retry-times 3 "docker://${image}" "oci:${layout}:${image}"
  done < "${root}/usr/share/imprint/images.txt"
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
  tar -C "${layout}" -cf "${root}/usr/share/imprint/images.tar" .

  pause="$(grep '/pause:' "${root}/usr/share/imprint/images.txt")"
  mkdir -p "${root}/etc/containerd" "${root}/etc/kubernetes/manifests"
  chroot "${root}" containerd config default |
    sed -e 's/SystemdCgroup = false/SystemdCgroup = true/' -e "s#^\( *sandbox = \).*#\1'${pause}'#" \
      > "${root}/etc/containerd/config.toml"
  grep -q 'SystemdCgroup = true' "${root}/etc/containerd/config.toml"
  grep -q "sandbox = '${pause}'" "${root}/etc/containerd/config.toml"

  cp -R "${recipe}/bootc/rootfs/." "${recipe}/cloud-image/rootfs/." "${root}/"
  # Only for a read-only /opt.
  rm "${root}/usr/lib/tmpfiles.d/imprint.conf"
  chroot "${root}" systemctl enable containerd.service imprint-images.service kubelet.service
}

install_k0s() {
  local release binary bundle
  echo "==> Installing k0s ${KUBERNETES_VERSION}"
  release="${github}/k0sproject/k0s/releases/download/${KUBERNETES_VERSION/+/%2B}"
  binary="k0s-${KUBERNETES_VERSION}-${arch}"
  # Same as in ../bootc-k0s/Containerfile.
  bundle="$(curl -fsSL --retry 5 "${release}/sha256sums.txt" | awk '{print $2}' | tr -d '*' |
    grep -E "^k0s-airgap-bundle-.*-${arch}(\.tar)?\$" | grep -v windows)"
  download "${release}/${binary/+/%2B}" "${work}/k0s" "${binary}" "${release}/sha256sums.txt"
  install -m 0755 "${work}/k0s" "${root}/usr/bin/k0s"
  download "${release}/${bundle/+/%2B}" "${work}/bundle" "${bundle}" "${release}/sha256sums.txt"
  install -m 0644 "${work}/bundle" "${root}/usr/share/imprint/images.tar"
  [[ "$(chroot "${root}" k0s version)" == "${KUBERNETES_VERSION}" ]]
  cp -R "${recipe}/bootc-k0s/rootfs/." "${root}/"
}

case "${DISTRIBUTION}" in
  upstream) install_upstream ;;
  k0s) install_k0s ;;
  *) fail "unknown distribution ${DISTRIBUTION}" ;;
esac
# Every machine must get its own.
: > "${root}/etc/machine-id"
rm -f "${root}"/etc/ssh/ssh_host_*

echo "==> Converting it to qcow2"
for mount in run tmp dev sys proc; do umount -R "${root}/${mount}"; done
if [[ "${resolv}" != /run/* ]] && mountpoint -q "${root}${resolv}"; then umount "${root}${resolv}"; fi
fstrim "${root}" || true
umount "${root}"
qemu-img convert -f raw -O qcow2 "${work}/disk.raw" "${output}"
rm -rf "${work}"
