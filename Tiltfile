# -*- mode: Python -*-
# Development environment for the manager. Start it with "make tilt-up", or "make tilt-up DEBUG=true".

config.define_bool('debug')
debug = config.parse().get('debug', False)

CERT_MANAGER_VERSION = 'v1.21.3'
DEBUG_PORT = 30000
REGISTRY = 'registry.default.svc:5000'

# The extension needs cert-manager. Leave it alone if it is already there, for example from clusterctl.
kubectl = 'kubectl --context ' + k8s_context()
local_resource(
    'cert-manager',
    cmd='''set -e
{kubectl} -n cert-manager get deployment cert-manager-webhook >/dev/null 2>&1 ||
  {kubectl} apply -f https://github.com/cert-manager/cert-manager/releases/download/{version}/cert-manager.yaml
{kubectl} -n cert-manager wait deployment --all --for=condition=Available --timeout=5m
'''.format(kubectl=kubectl, version=CERT_MANAGER_VERSION),
    labels=['setup'],
)

# Where builds publish their images. Port 5001 is only to look at it from the host.
k8s_yaml('hack/tilt-registry.yaml')
k8s_resource('registry', port_forwards=['5001:5000'], labels=['setup'])

# The manager is compiled here instead of in the image, to use the local build cache. Without optimizations
# in debug mode, so that the debugger can show every variable and line. The CRD, the RBAC rules and the
# deepcopy code are updated in the same step, so that each change is deployed only once.
local_resource(
    'binary',
    cmd='make manifests generate && CGO_ENABLED=0 GOOS=linux go build {flags} -o .tiltbuild/manager ./cmd'.format(
        flags='-gcflags "all=-N -l"' if debug else ''),
    # The manager embeds images.
    deps=['api', 'cmd', 'images', 'internal', 'go.mod', 'go.sum'],
    ignore=['**/*_test.go', '**/zz_generated.*'],
    labels=['build'],
)

dockerfile = '''
FROM gcr.io/distroless/static:nonroot
COPY manager /manager
ENTRYPOINT ["/manager"]
'''
if debug:
    # Delve must support the Go version that compiles the manager.
    dockerfile = '''
FROM golang:1.26 AS delve
RUN CGO_ENABLED=0 go install github.com/go-delve/delve/cmd/dlv@v1.27.2
''' + dockerfile + '''
COPY --from=delve /go/bin/dlv /dlv
'''
docker_build('controller', '.tiltbuild', dockerfile_contents=dockerfile, only=['manager'])

# Builds refuse to run if this image and the manager have different recipes, so both follow changes in images.
# Tilt does not replace images inside arguments: the manager gets this one through a variable.
docker_build('imprint-builder', 'images', dockerfile='images/builder/Containerfile', match_in_env_vars=True)

objects = decode_yaml_stream(kustomize('config/deploy'))
for o in objects:
    if o['kind'] != 'Deployment':
        continue
    # One manager at a time, without leader election: a new one does not wait for the lease, and a paused one
    # does not lose it.
    o['spec']['strategy'] = {'type': 'Recreate'}
    manager = o['spec']['template']['spec']['containers'][0]
    manager['env'] = [{'name': 'BUILDER_IMAGE', 'value': 'imprint-builder'}]
    args = [a for a in manager['args'] if a != '--leader-elect' and not a.startswith('--builder-image=')]
    manager['args'] = args + ['--builder-image=$(BUILDER_IMAGE)', '--insecure-registries=' + REGISTRY]
    if debug:
        manager['command'] = [
            '/dlv', 'exec', '/manager', '--headless', '--listen=:%d' % DEBUG_PORT, '--api-version=2',
            '--accept-multiclient', '--continue', '--',
        ]
        # A paused manager does not answer probes, and Delve needs more memory.
        manager.pop('livenessProbe')
        manager.pop('readinessProbe')
        manager['resources'].pop('limits')
k8s_yaml(encode_yaml_stream(objects))

k8s_resource(
    'imprint-controller-manager',
    new_name='manager',
    objects=['imprint-extension:issuer', 'imprint-extension:certificate'],
    port_forwards=[port_forward(DEBUG_PORT, DEBUG_PORT, name='delve')] if debug else [],
    resource_deps=['cert-manager', 'binary'],
    labels=['imprint'],
)
