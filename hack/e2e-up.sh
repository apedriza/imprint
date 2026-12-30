#!/usr/bin/env bash
# Copyright 2026 The Imprint Authors.
# SPDX-License-Identifier: Apache-2.0
#
# Creates the management cluster for the e2e tests: kind, a local registry, KubeVirt, Cluster API with
# CAPK and k0smotron, and Imprint. Needs KVM, kind, kubectl and clusterctl.
#
# IMG and BUILDER_IMG are the local images to deploy. With podman, also set CONTAINER_TOOL=podman and
# KIND_EXPERIMENTAL_PROVIDER=podman.
set -euo pipefail

: "${IMG:?}" "${BUILDER_IMG:?}"
CONTAINER_TOOL=${CONTAINER_TOOL:-docker}
KIND_CLUSTER=${KIND_CLUSTER:-imprint-e2e}
KIND_NODE_IMAGE=${KIND_NODE_IMAGE:-kindest/node:v1.36.4@sha256:099e049362a1526b2db71494e1947aae99bd16290d7c895f2b7ea312e3cbfaed}
KUBEVIRT_VERSION=${KUBEVIRT_VERSION:-v1.9.1}
CAPI_VERSION=${CAPI_VERSION:-v1.15.1}
CAPK_VERSION=${CAPK_VERSION:-v0.11.2}
K0SMOTRON_VERSION=${K0SMOTRON_VERSION:-v2.3.5}
FLANNEL_VERSION=${FLANNEL_VERSION:-v0.29.0}
REGISTRY=$KIND_CLUSTER-registry
REGISTRY_PORT=${REGISTRY_PORT:-5001}

cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "==> Registry and kind cluster"
kind create cluster --name "$KIND_CLUSTER" --image "$KIND_NODE_IMAGE" --wait 2m
"$CONTAINER_TOOL" run -d --name "$REGISTRY" --network kind -p "127.0.0.1:$REGISTRY_PORT:5000" docker.io/library/registry:3
node=$KIND_CLUSTER-control-plane
"$CONTAINER_TOOL" exec -i "$node" sh -c "mkdir -p /etc/containerd/certs.d/$REGISTRY:5000 &&
  cat > /etc/containerd/certs.d/$REGISTRY:5000/hosts.toml" <<EOF
[host."http://$REGISTRY:5000"]
  capabilities = ["pull", "resolve"]
EOF
# The CNI of kind does not answer ARP requests from VMs bridged to the pod network.
"$CONTAINER_TOOL" exec "$node" sysctl -qw net.ipv4.conf.all.proxy_arp=1 net.ipv4.conf.default.proxy_arp=1

push() {
  local target=localhost:$REGISTRY_PORT/$2
  "$CONTAINER_TOOL" tag "$1" "$target"
  if [ "$(basename "$CONTAINER_TOOL")" = podman ]; then
    "$CONTAINER_TOOL" push -q --tls-verify=false "$target"
  else
    "$CONTAINER_TOOL" push -q "$target"
  fi
}
push "$IMG" imprint:e2e
push "$BUILDER_IMG" imprint-builder:e2e

echo "==> KubeVirt and Cluster API"
release=https://github.com/kubevirt/kubevirt/releases/download/$KUBEVIRT_VERSION
kubectl apply -f "$release/kubevirt-operator.yaml" >/dev/null
kubectl apply -f "$release/kubevirt-cr.yaml" >/dev/null
# Only the Apple silicon workaround uses the Sidecar feature gate.
kubectl -n kubevirt patch kubevirt kubevirt --type merge \
  -p '{"spec":{"configuration":{"developerConfiguration":{"featureGates":["Sidecar"]}}}}'
EXP_RUNTIME_SDK=true clusterctl init --core "cluster-api:$CAPI_VERSION" --infrastructure "kubevirt:$CAPK_VERSION" \
  --bootstrap "kubeadm:$CAPI_VERSION,k0sproject-k0smotron:$K0SMOTRON_VERSION" \
  --control-plane "kubeadm:$CAPI_VERSION,k0sproject-k0smotron:$K0SMOTRON_VERSION" --wait-providers

echo "==> Imprint"
kubectl kustomize config/deploy |
  sed -e "s#image: controller:latest#image: $REGISTRY:5000/imprint:e2e#" \
      -e "s#--builder-image=.*#--builder-image=$REGISTRY:5000/imprint-builder:e2e#" \
      -e "s#^\( *\)- --leader-elect#&\n\1- --insecure-registries=$REGISTRY:5000#" |
  kubectl apply -f - >/dev/null

echo "==> Network plugin for the workload clusters"
curl -fsSL "https://github.com/flannel-io/flannel/releases/download/$FLANNEL_VERSION/kube-flannel.yml" |
  sed 's#10.244.0.0/16#10.243.0.0/16#' > "$work/flannel.yaml"
kubectl create configmap flannel --from-file=flannel.yaml="$work/flannel.yaml"

kubectl -n kubevirt wait kubevirt kubevirt --for=condition=Available --timeout=10m
kubectl -n imprint-system rollout status deployment/imprint-controller-manager --timeout=5m
echo "==> Ready. Repository for the tests: $REGISTRY:5000/node"
