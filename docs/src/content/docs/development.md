---
title: Development environment
description: Run the manager in kind with Tilt, and debug it.
---

[Tilt](https://tilt.dev) runs the manager in a kind cluster, and updates it when the code changes. You need Go, Docker,
kind, kubectl and Tilt.

```bash
make tilt-up
```

It creates the kind cluster `imprint-dev` if it does not exist, and deploys cert-manager, a registry and Imprint there. Set
`TILT_CLUSTER` to use another name. Like any new kind cluster, it becomes the current context of kubectl.

Changes in the API types and RBAC markers also update the generated files in the repository, except the
[API reference](../api-reference/). After changing the API types, update it with `make api-docs`.

The cluster does not have Cluster API or KubeVirt, so the environment is for standalone use, with MachineImages. To create real
Clusters, see [Local testing](../local-testing/).

## Building an image

Publish to the registry of the environment, `registry.default.svc:5000`. The architecture must be the one of your
machine:

```bash
kubectl --context kind-imprint-dev apply -f - <<EOF
apiVersion: imprint.dev/v1alpha1
kind: MachineImage
metadata:
  name: debug
  namespace: default
spec:
  kubernetesVersion: v1.36.8
  distribution: upstream
  architecture: arm64
  platform:
    kubevirt:
      repository: registry.default.svc:5000/node
EOF
```

To reconcile it again without changing it, set an annotation:

```bash
kubectl --context kind-imprint-dev annotate machineimage debug debug="$(date +%s)" --overwrite
```

From your machine, the registry is at `localhost:5001`:

```bash
curl localhost:5001/v2/node/tags/list
```

An image that is already in the registry is not built again. To empty it, restart the registry:

```bash
kubectl --context kind-imprint-dev rollout restart deployment registry
```

## Debugging

```bash
make tilt-up DEBUG=true
```

The manager runs under [Delve](https://github.com/go-delve/delve), which listens on `localhost:30000`. It starts without
waiting for a debugger. In VS Code, attach with this configuration in `.vscode/launch.json`:

```json
{
  "version": "0.2.0",
  "configurations": [
    {
      "name": "Attach to Imprint",
      "type": "go",
      "request": "attach",
      "mode": "remote",
      "host": "127.0.0.1",
      "port": 30000
    }
  ]
}
```

Or from a terminal:

```bash
dlv connect localhost:30000
```

Each change in the code restarts the manager, so attach again after it.

## Cleaning up

Stop Tilt with Ctrl+C, and delete the cluster:

```bash
kind delete cluster --name imprint-dev
```
