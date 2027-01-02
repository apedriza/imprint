#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Builds the disk of one node image. Runs in the privileged container of a build Job. The next container of
# the Job publishes the disk with platform/<platform>/publish.sh, and is the only one with its credentials.
#
# Inputs (environment):
#   SYSTEM              directory in system/: bootc or cloud-image
#   DISTRIBUTION        directory in distribution/: upstream or k0s
#   PLATFORM            directory in platform/: kubevirt
#   KUBERNETES_VERSION  for example v1.36.8, or v1.36.8+k0s.0 for k0s
#   RECIPE_HASH         recipe the controller computed the hash of the image from
#   BASE_IMAGE          for bootc: image of the operating system, by digest
#   CLOUD_IMAGE_URL     for cloud-image: disk image of the operating system
#   CLOUD_IMAGE_SHA256  its checksum
#
# The parts do not know each other. This script collects what to install in the payload:
#   root/               files to copy to the root of the system
#   dependencies        packages to install, one per line, with their names in Debian
#   services            systemd units to enable, one per line
# Distributions and platforms have the same files: rootfs/, dependencies and services, all optional. A
# distribution also has "build.sh <root>", which downloads the rest. It runs here and not in the system, so it
# must work for any of them, also if /usr and /opt are read-only in the nodes.
# A system has "build.sh <payload> <disk>", which installs the payload in the system and writes a qcow2 disk.
set -euo pipefail

recipe=/usr/share/imprint/recipe
payload=/work/payload
disk=/work/disk/disk.qcow2

# The hash promises a specific recipe, so refuse to build it with another one.
actual="$(cd "${recipe}" && find . -type f | LC_ALL=C sort | xargs sha256sum | sha256sum | cut -d' ' -f1)"
if [[ "${actual}" != "${RECIPE_HASH}" ]]; then
  echo "builder image has recipe ${actual}, but the controller expects ${RECIPE_HASH}; deploy matching versions" >&2
  exit 1
fi
for part in "system/${SYSTEM}" "distribution/${DISTRIBUTION}" "platform/${PLATFORM}"; do
  if [[ ! -d "${recipe}/${part}" ]]; then echo "unknown ${part}" >&2; exit 1; fi
done

mkdir -p "${payload}/root" "$(dirname "${disk}")"
touch "${payload}/dependencies" "${payload}/services"
for part in distribution "distribution/${DISTRIBUTION}" "platform/${PLATFORM}"; do
  if [[ -d "${recipe}/${part}/rootfs" ]]; then cp -R "${recipe}/${part}/rootfs/." "${payload}/root/"; fi
  for list in dependencies services; do
    if [[ -f "${recipe}/${part}/${list}" ]]; then cat "${recipe}/${part}/${list}" >> "${payload}/${list}"; fi
  done
done
bash "${recipe}/distribution/${DISTRIBUTION}/build.sh" "${payload}/root"
bash "${recipe}/system/${SYSTEM}/build.sh" "${payload}" "${disk}"
rm -rf "${payload}"
