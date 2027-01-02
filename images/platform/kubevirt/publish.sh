#!/bin/bash
# Copyright The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Publishes the disk as a containerDisk: a container image with the disk in /disk. It needs no privileges.
#
# Inputs (environment):
#   IMAGE               repository:tag to push
#   REGISTRY_INSECURE   "true" to push over plain HTTP
#   REGISTRY_AUTH_FILE  optional registry credentials
#
# Never enable "set -x" here: the logs must not carry credentials.
set -euo pipefail

layout="$(mktemp -d /work/publish.XXXXXX)"
python3 - /work/disk/disk.qcow2 "${layout}" <<'PYTHON'
import hashlib, json, os, platform, sys, tarfile

disk, layout = sys.argv[1:]
blobs = os.path.join(layout, "blobs", "sha256")
os.makedirs(blobs)

def add(path, media_type):
    with open(path, "rb") as f:
        digest = hashlib.file_digest(f, "sha256").hexdigest()
    size = os.path.getsize(path)
    os.rename(path, os.path.join(blobs, digest))
    return {"mediaType": media_type, "digest": "sha256:" + digest, "size": size}

def add_json(content, media_type):
    path = os.path.join(layout, "new.json")
    with open(path, "w") as f:
        json.dump(content, f)
    return add(path, media_type)

def owner(mode):
    def change(entry):
        # KubeVirt reads the disk as UID 107 (qemu).
        entry.uid = entry.gid = 107
        entry.uname = entry.gname = ""
        entry.mode = mode
        return entry
    return change

tar = os.path.join(layout, "layer.tar")
with tarfile.open(tar, "w") as layer:
    layer.add(os.path.dirname(disk), "disk", recursive=False, filter=owner(0o555))
    layer.add(disk, "disk/disk.qcow2", filter=owner(0o440))

oci = "application/vnd.oci.image."
layer = add(tar, oci + "layer.v1.tar")
config = add_json({
    "architecture": {"x86_64": "amd64", "aarch64": "arm64"}[platform.machine()],
    "os": "linux",
    "config": {},
    "rootfs": {"type": "layers", "diff_ids": [layer["digest"]]},
}, oci + "config.v1+json")
manifest = add_json({
    "schemaVersion": 2, "mediaType": oci + "manifest.v1+json", "config": config, "layers": [layer],
}, oci + "manifest.v1+json")
with open(os.path.join(layout, "index.json"), "w") as f:
    json.dump({"schemaVersion": 2, "manifests": [manifest]}, f)
with open(os.path.join(layout, "oci-layout"), "w") as f:
    json.dump({"imageLayoutVersion": "1.0.0"}, f)
PYTHON

echo "==> Publishing ${IMAGE}"
push=(skopeo copy --retry-times 3)
if [[ "${REGISTRY_INSECURE:-}" == "true" ]]; then push+=(--dest-tls-verify=false); fi
if [[ -n "${REGISTRY_AUTH_FILE:-}" ]]; then push+=(--dest-authfile "${REGISTRY_AUTH_FILE}"); fi
"${push[@]}" "oci:${layout}" "docker://${IMAGE}"
