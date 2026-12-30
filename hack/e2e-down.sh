#!/usr/bin/env bash
# Copyright 2026 The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Deletes what hack/e2e-up.sh created. Use the same variables.
set -euo pipefail

KIND_CLUSTER=${KIND_CLUSTER:-imprint-e2e}
kind delete cluster --name "$KIND_CLUSTER"
"${CONTAINER_TOOL:-docker}" rm -f -v "$KIND_CLUSTER-registry"
