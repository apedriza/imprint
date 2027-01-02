#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# A bootc system of the Fedora family. See ../../builder/build.sh for what a system has to do.
#
# Usage: build.sh <payload> <disk>
set -euo pipefail

payload="$1"
disk="$2"

# The names of the packages in Fedora.
packages="$(sed 's/^conntrack$/conntrack-tools/' "${payload}/dependencies" | xargs)"

echo "==> Installing Kubernetes in ${BASE_IMAGE}"
podman build --network host \
  --build-arg "BASE_IMAGE=${BASE_IMAGE}" \
  --build-arg "PACKAGES=${packages}" \
  --build-arg "SERVICES=$(xargs < "${payload}/services")" \
  --tag localhost/imprint-node --file "$(dirname "$0")/Containerfile" "${payload}"
# Free the space for the next step.
rm -rf "${payload:?}/root"

echo "==> Converting it to qcow2"
# Some systems, such as Fedora, leave the choice of the root filesystem to the installer.
options=()
root_fs="$(podman run --rm --network none localhost/imprint-node bootc install print-configuration |
  python3 -c 'import json, sys; print(((json.load(sys.stdin).get("filesystem") or {}).get("root") or {}).get("type") or "")')"
if [[ -z "${root_fs}" ]]; then options+=(--bootc-default-fs ext4); fi
# image-builder only sets up SELinux and /dev for containers when it finds the marker file of podman or
# Docker. Kubernetes does not create one, and without it labelling fails on nodes with SELinux.
touch /run/.containerenv
image-builder build --progress verbose --cache /work/store --output-dir /work/output \
  "${options[@]}" --bootc-ref localhost/imprint-node qcow2
find /work/output -name '*.qcow2' -exec mv {} "${disk}" \;
