#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# A system that is published as a disk image for clouds. It installs the payload without booting it.
# See ../../builder/build.sh for what a system has to do.
#
# Usage: build.sh <payload> <disk>
#
# Nothing machine-specific or secret may be added to the disk.
set -euo pipefail

# Cloud images are only a few GB. cloud-init grows the root again if the disk of the machine is larger.
DISK_SIZE=10G

payload="$1"
output="$2"
work="$(mktemp -d /work/cloud-image.XXXXXX)"
root="${work}/root"
mkdir "${root}"

fail() { echo "error: $*" >&2; exit 1; }
cleanup() { if mountpoint -q "${root}"; then umount -R -l "${root}"; fi; }
trap cleanup EXIT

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

echo "==> Installing Kubernetes"
chroot "${root}" /bin/bash -euo pipefail -s $(cat "${payload}/dependencies") <<'CHROOT'
export DEBIAN_FRONTEND=noninteractive
apt-get -q update
apt-get -qy install --no-install-recommends ca-certificates "$@"
apt-get clean
rm -rf /var/lib/apt/lists/* /var/log/apt/* /var/log/dpkg.log
# Nodes are replaced, never updated in place.
systemctl mask apt-daily.timer apt-daily-upgrade.timer unattended-upgrades.service \
  snapd.service snapd.socket snapd.seeded.service snapd.snap-repair.timer
CHROOT
cp -R "${payload}/root/." "${root}/"
while read -r service; do chroot "${root}" systemctl enable "${service}" </dev/null; done < "${payload}/services"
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
