#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Builds one node image and pushes it as a containerDisk. Runs in a privileged build Job.
#
# Inputs (environment):
#   IMAGE               repository:tag to push
#   DISTRIBUTION        upstream or k0s
#   KUBERNETES_VERSION  for example v1.36.8, or v1.36.8+k0s.0 for k0s
#   BASE_IMAGE          bootc image of the operating system, by digest
#   CLOUD_IMAGE_URL     disk image of the operating system, instead of BASE_IMAGE
#   CLOUD_IMAGE_SHA256  its checksum
#   RECIPE_HASH         recipe the controller computed the tag from
#   REGISTRY_INSECURE   "true" to push over plain HTTP
#   REGISTRY_AUTH_FILE  optional registry credentials; only used to push
#
# Never enable "set -x" here: the logs must not carry credentials.
set -euo pipefail

recipe=/usr/share/imprint/recipe
work=/work
auth_file="${REGISTRY_AUTH_FILE:-}"
# Do not let podman pick up the credentials while it runs the recipe.
unset REGISTRY_AUTH_FILE

# The tag promises a specific recipe, so refuse to build it with another one.
actual="$(cd "${recipe}" && find . -type f | LC_ALL=C sort | xargs sha256sum | sha256sum | cut -d' ' -f1)"
if [[ "${actual}" != "${RECIPE_HASH}" ]]; then
  echo "builder image has recipe ${actual}, but the controller expects ${RECIPE_HASH}; deploy matching versions" >&2
  exit 1
fi

mkdir "${work}/disk"
if [[ -n "${CLOUD_IMAGE_URL:-}" ]]; then
  bash "${recipe}/cloud-image/build.sh" "${work}/disk/disk.qcow2"
else
  case "${DISTRIBUTION}" in
    upstream) context=bootc ;;
    k0s) context=bootc-k0s ;;
    *) echo "unknown distribution ${DISTRIBUTION}" >&2; exit 1 ;;
  esac

  echo "==> Building the bootc image for Kubernetes ${KUBERNETES_VERSION} (${DISTRIBUTION})"
  podman build --network host \
    --build-arg "BASE_IMAGE=${BASE_IMAGE}" \
    --build-arg "KUBERNETES_VERSION=${KUBERNETES_VERSION#v}" \
    --tag localhost/imprint-node "${recipe}/${context}"

  echo "==> Converting it to qcow2"
  # Some systems, such as Fedora, leave the choice of the root filesystem to the installer.
  options=()
  root_fs="$(podman run --rm --network none localhost/imprint-node bootc install print-configuration |
    python3 -c 'import json, sys; print(((json.load(sys.stdin).get("filesystem") or {}).get("root") or {}).get("type") or "")')"
  if [[ -z "${root_fs}" ]]; then options+=(--bootc-default-fs ext4); fi
  # image-builder only sets up SELinux and /dev for containers when it finds the marker file of podman or
  # Docker. Kubernetes does not create one, and without it labelling fails on nodes with SELinux.
  touch /run/.containerenv
  image-builder build --progress verbose --cache "${work}/store" --output-dir "${work}/output" \
    "${options[@]}" --bootc-ref localhost/imprint-node qcow2
  find "${work}/output" -name '*.qcow2' -exec mv {} "${work}/disk/disk.qcow2" \;
fi

echo "==> Publishing ${IMAGE}"
# KubeVirt reads the disk as UID 107 (qemu).
printf 'FROM scratch\nADD --chown=107:107 --chmod=0440 disk.qcow2 /disk/\n' > "${work}/disk/Containerfile"
podman build --tag "${IMAGE}" "${work}/disk"
push=(podman push)
if [[ "${REGISTRY_INSECURE:-}" == "true" ]]; then push+=(--tls-verify=false); fi
if [[ -n "${auth_file}" ]]; then push+=(--authfile "${auth_file}"); fi
"${push[@]}" "${IMAGE}"
