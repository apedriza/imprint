//go:build e2e

/*
Copyright 2026 The Imprint Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package e2e creates and upgrades real Clusters in the environment made by hack/e2e-up.sh.
package e2e

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	kindCluster   = cmp.Or(os.Getenv("KIND_CLUSTER"), "imprint-e2e")
	containerTool = cmp.Or(os.Getenv("CONTAINER_TOOL"), "docker")
	configDir     = cmp.Or(os.Getenv("E2E_CONFIG"), "config")
	architecture  = cmp.Or(os.Getenv("E2E_ARCHITECTURE"), runtime.GOARCH)
)

// distribution is what changes between the tests.
type distribution struct {
	class        string
	controlPlane string
	oldVersion   string
	// newVersion is empty to skip the upgrade.
	newVersion string
	// labels of the Cluster.
	labels string
	// settings of the extension, besides the repository and the architecture.
	settings string
	// osImage is part of the name of the operating system.
	osImage string
	// registry of the images baked into the disk.
	registry string
	// upgradePulls are the images that may be downloaded during an upgrade: both versions of them run on
	// all nodes for a while, and each disk only has the ones for its version.
	upgradePulls []string
}

func upstream() distribution {
	return distribution{
		class: "imprint", controlPlane: "kubeadmcontrolplanes",
		oldVersion: cmp.Or(os.Getenv("E2E_VERSION"), "v1.35.12"),
		newVersion: cmp.Or(os.Getenv("E2E_UPGRADE_VERSION"), "v1.36.8"),
		labels:     "cni: flannel", registry: "registry.k8s.io/",
		osImage:      "CentOS Stream",
		upgradePulls: []string{"registry.k8s.io/kube-proxy:", "registry.k8s.io/coredns/coredns:"},
	}
}

func TestUpstream(t *testing.T) { testCreateAndUpgrade(t, upstream()) }

// TestUbuntu is TestUpstream with a cloud image.
func TestUbuntu(t *testing.T) {
	d := upstream()
	d.settings, d.osImage = ubuntuSettings(t), "Ubuntu 24.04"
	testCreateAndUpgrade(t, d)
}

// ubuntuSettings returns the settings for the current release, because old ones are deleted.
func ubuntuSettings(t *testing.T) string {
	t.Helper()
	const release = "https://cloud-images.ubuntu.com/releases/noble/release/"
	file := "ubuntu-24.04-server-cloudimg-" + architecture + ".img"
	resp, err := http.Get(release + "SHA256SUMS")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	sums, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(sums)) {
		if checksum, name, _ := strings.Cut(strings.TrimSpace(line), " *"); name == file {
			return fmt.Sprintf("cloudImageURL: %s\n    cloudImageSHA256: %s", release+file, checksum)
		}
	}
	t.Fatalf("%s is not in the checksums (%s)", file, resp.Status)
	return ""
}

func TestK0s(t *testing.T) {
	testCreateAndUpgrade(t, distribution{
		class: "imprint-k0s", controlPlane: "k0scontrolplanes",
		oldVersion: cmp.Or(os.Getenv("E2E_K0S_VERSION"), "v1.35.12+k0s.0"),
		// Cluster API blocks this upgrade: https://github.com/kubernetes-sigs/cluster-api/issues/14086.
		newVersion: os.Getenv("E2E_K0S_UPGRADE_VERSION"),
		// k0s has its own network plugin.
		registry: "quay.io/k0sproject/", osImage: "CentOS Stream",
		upgradePulls: []string{"quay.io/k0sproject/kube-proxy:", "quay.io/k0sproject/kube-router:",
			"quay.io/k0sproject/cni-node:", "quay.io/k0sproject/coredns:", "quay.io/k0sproject/metrics-server:"},
	})
}

// kubeletVersion returns the version nodes report. k0s leaves out the last part of its versions.
func kubeletVersion(version string) string {
	if base, _, ok := strings.Cut(version, "+k0s."); ok {
		return base + "+k0s"
	}
	return version
}

const (
	buildTimeout   = 25 * time.Minute
	machineTimeout = 15 * time.Minute

	extensionConfig = `
apiVersion: runtime.cluster.x-k8s.io/v1beta2
kind: ExtensionConfig
metadata:
  name: imprint
  annotations:
    runtime.cluster.x-k8s.io/inject-ca-from-secret: imprint-system/imprint-extension-cert
spec:
  clientConfig:
    service: {name: imprint-extension, namespace: imprint-system, port: 443}
  settings:
    repository: %s-registry:5000/node
    architecture: %s
    %s
`
	cluster = `
apiVersion: cluster.x-k8s.io/v1beta2
kind: Cluster
metadata:
  name: e2e
  labels: {%s}
spec:
  clusterNetwork:
    pods: {cidrBlocks: [10.243.0.0/16]}
    services: {cidrBlocks: [10.95.0.0/16]}
  topology:
    classRef: {name: %s}
    version: %s
    controlPlane: {replicas: 1}
    workers:
      machineDeployments: [{class: default, name: workers, replicas: 1}]
`
)

// run returns the standard output of a command.
func run(stdin string, name string, args ...string) (string, error) {
	command := exec.Command(name, args...)
	command.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	command.Stderr = &stderr
	out, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(string(out)), nil
}

func kubectl(args ...string) (string, error) { return run("", "kubectl", args...) }

// workload runs kubectl against the workload cluster, whose API is only reachable from the kind node.
func workload(kubeconfig string, args ...string) (string, error) {
	script := `f=$(mktemp); trap 'rm -f "$f"' EXIT; cat > "$f"; kubectl --kubeconfig "$f" --request-timeout=20s "$@"`
	return run(kubeconfig, containerTool, append([]string{"exec", "-i", kindCluster + "-control-plane",
		"sh", "-c", script, "sh"}, args...)...)
}

func must(t *testing.T) func(string, error) string {
	return func(out string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
}

// eventually waits until check returns an empty string, which otherwise says what is missing.
func eventually(t *testing.T, timeout time.Duration, what string, check func() string) {
	t.Helper()
	start, last := time.Now(), ""
	for {
		missing := check()
		if missing == "" {
			t.Logf("%s after %s", what, time.Since(start).Round(time.Second))
			return
		}
		if missing != last {
			t.Logf("waiting: %s", missing)
			last = missing
		}
		if time.Since(start) > timeout {
			t.Fatalf("%s: timed out: %s", what, missing)
		}
		time.Sleep(5 * time.Second)
	}
}

// publishedImage waits for the image of a version while checking that the Cluster does not move on.
func publishedImage(t *testing.T, version string, blocked func() string) string {
	t.Helper()
	image, sawBlocked := "", false
	eventually(t, buildTimeout, "image for "+version+" published", func() string {
		// Read before the image, because the Cluster may move on right after it is published.
		moved := blocked()
		out, err := kubectl("get", "machineimages", "-o",
			`jsonpath={range .items[?(@.spec.kubernetesVersion=="`+version+`")]}{.metadata.name}|{.status.image}|{.status.conditions[?(@.type=="Ready")].reason}{end}`) //nolint:lll
		if err != nil || out == "" {
			return "no MachineImage for " + version
		}
		fields := strings.Split(out, "|")
		if image = fields[1]; image != "" {
			return ""
		}
		if moved != "" {
			t.Fatalf("the Cluster did not wait for the image: %s", moved)
		}
		if fields[2] == "BuildFailed" {
			t.Fatalf("the build of %s failed", fields[0])
		}
		sawBlocked = true
		return fields[0] + " is " + fields[2]
	})
	if !sawBlocked {
		t.Logf("the image for %s was already published, so blocking was not tested", version)
	}
	if !strings.Contains(image, "@sha256:") {
		t.Fatalf("%s is not a digest", image)
	}
	return image
}

// checkMachines waits until there are only a control plane and a worker, Ready and at a version, and
// checks that they boot the expected image without other downloads. It returns the UIDs of the Machines.
func checkMachines(t *testing.T, version, image string, d distribution, allowedPulls ...string) []string {
	t.Helper()
	kubeconfig := ""
	eventually(t, machineTimeout, "two Ready nodes at "+version, func() string {
		out, err := kubectl("get", "secret", "e2e-kubeconfig", "-o", "go-template={{.data.value|base64decode}}")
		if err != nil {
			return "no kubeconfig"
		}
		kubeconfig = out
		nodes, err := workload(kubeconfig, "get", "nodes", "-o",
			`jsonpath={range .items[*]}{.status.nodeInfo.kubeletVersion} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}`) //nolint:lll
		if err != nil {
			return "the workload API is not available"
		}
		if want := kubeletVersion(version) + " True"; nodes != want+"\n"+want {
			return "nodes are " + strings.ReplaceAll(nodes, "\n", ", ")
		}
		return ""
	})
	eventually(t, machineTimeout, "only two Machines at "+version, func() string {
		out, err := kubectl("get", "machines", "-o", `jsonpath={range .items[*]}{.spec.version}{"\n"}{end}`)
		if err != nil || out != version+"\n"+version {
			return "Machines are " + strings.ReplaceAll(out, "\n", ", ")
		}
		return ""
	})

	images := must(t)(kubectl("get", "kubevirtmachines", "-o",
		`jsonpath={range .items[*]}{.spec.virtualMachineTemplate.spec.template.spec.volumes[*].containerDisk.image}{"\n"}{end}`)) //nolint:lll
	if images != image+"\n"+image {
		t.Errorf("the machines use %q, want %s", images, image)
	}
	systems := must(t)(workload(kubeconfig, "get", "nodes", "-o",
		`jsonpath={range .items[*]}{.status.nodeInfo.osImage}{"\n"}{end}`))
	if len(slices.DeleteFunc(strings.Split(systems, "\n"), func(system string) bool {
		return strings.Contains(system, d.osImage)
	})) != 0 {
		t.Errorf("the nodes run %q, want %s", systems, d.osImage)
	}
	checkNoPulls(t, kubeconfig, d.registry, allowedPulls...)
	return strings.Fields(must(t)(kubectl("get", "machines", "-o", "jsonpath={.items[*].metadata.uid}")))
}

// checkNoPulls checks that every Kubernetes container started from an image baked into the disk, except for
// the allowed ones.
func checkNoPulls(t *testing.T, kubeconfig, registry string, allowed ...string) {
	t.Helper()
	events := must(t)(workload(kubeconfig, "get", "events", "-A", "--field-selector", "reason=Pulled", "-o",
		`jsonpath={range .items[*]}{.message}{"\n"}{end}`))
	baked := 0
	for line := range strings.Lines(events) {
		if !strings.Contains(line, registry) {
			continue
		}
		if strings.Contains(line, "already present on machine") {
			baked++
		} else if !slices.ContainsFunc(allowed, func(image string) bool { return strings.Contains(line, image) }) {
			t.Errorf("an image was downloaded at boot: %s", line)
		}
	}
	if baked == 0 {
		t.Error("no events about Kubernetes images")
	}
}

func testCreateAndUpgrade(t *testing.T, d distribution) {
	if settings := os.Getenv("E2E_SETTINGS"); settings != "" {
		d.settings, d.osImage = strings.ReplaceAll(settings, "\n", "\n    "), os.Getenv("E2E_OS_IMAGE")
	}
	must(t)(run(fmt.Sprintf(extensionConfig, kindCluster, architecture, d.settings), "kubectl", "apply", "-f", "-"))
	must(t)(kubectl("wait", "extensionconfig/imprint", "--for=condition=Discovered", "--timeout=2m"))
	must(t)(kubectl("apply", "-k", configDir))
	eventually(t, 2*time.Minute, "ClusterClass ready", func() string {
		out, err := kubectl("get", "clusterclass", d.class, "-o",
			`jsonpath={.status.conditions[?(@.type=="VariablesReady")].status}`)
		if err != nil || out != "True" {
			return "the ClusterClass is not ready"
		}
		return ""
	})

	must(t)(run(fmt.Sprintf(cluster, d.labels, d.class, d.oldVersion), "kubectl", "apply", "-f", "-"))
	if os.Getenv("E2E_KEEP") == "" {
		t.Cleanup(func() {
			if _, err := kubectl("delete", "cluster", "e2e", "--timeout=5m"); err != nil {
				t.Error(err)
			}
			// The tests look for images by version, so the next one must not find these.
			if _, err := kubectl("delete", "machineimages", "--all", "--timeout=2m"); err != nil {
				t.Error(err)
			}
		})
	}
	oldImage := publishedImage(t, d.oldVersion, func() string {
		out, err := kubectl("get", d.controlPlane+",machinedeployments,machines", "-o", "name")
		return cmp.Or(out, errorText(err))
	})
	oldMachines := checkMachines(t, d.oldVersion, oldImage, d)
	if d.newVersion == "" {
		t.Log("the upgrade is not tested")
		return
	}

	must(t)(kubectl("patch", "cluster", "e2e", "--type=merge", "-p",
		`{"spec":{"topology":{"version":"`+d.newVersion+`"}}}`))
	newImage := publishedImage(t, d.newVersion, func() string {
		out, err := kubectl("get", d.controlPlane+",machinedeployments", "-o",
			`jsonpath={range .items[*]}{.spec.version}{.spec.template.spec.version}{"\n"}{end}`)
		if err == nil && out == d.oldVersion+"\n"+d.oldVersion {
			return ""
		}
		return cmp.Or(out, errorText(err))
	})
	if newImage == oldImage {
		t.Fatal("both versions have the same image")
	}
	newMachines := checkMachines(t, d.newVersion, newImage, d, d.upgradePulls...)
	for _, uid := range newMachines {
		if slices.Contains(oldMachines, uid) {
			t.Errorf("Machine %s was not replaced", uid)
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
