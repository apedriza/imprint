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

package build

import (
	"os"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
)

const (
	testRecipe     = "recipe"
	testRepository = "registry.example.com/node"
	ubuntu         = "https://cloud-images.ubuntu.com/ubuntu.img"
)

func testConfig() Config {
	return Config{
		Namespace:    "builds",
		BuilderImage: "builder:test",
		RecipeHash:   testRecipe,
		MaxAttempts:  3,

		DefaultBootcImage: "base@sha256:1",
		OSSources:         ParseList(DefaultOSSources),
	}
}

func testSpec() imprintv1.MachineImageSpec {
	return imprintv1.MachineImageSpec{
		KubernetesVersion: "v1.36.8",
		Architecture:      "amd64",
		Platform:          imprintv1.Platform{KubeVirt: &imprintv1.KubeVirtPlatform{Repository: testRepository}},
	}
}

func bootc(image string) *imprintv1.OperatingSystem {
	return &imprintv1.OperatingSystem{Bootc: &imprintv1.BootcImage{Image: image}}
}

func cloudImage(url, checksum string) *imprintv1.OperatingSystem {
	return &imprintv1.OperatingSystem{CloudImage: &imprintv1.CloudImage{URL: url, SHA256: checksum}}
}

func mustFor(t *testing.T, c Config, spec imprintv1.MachineImageSpec) *Build {
	t.Helper()
	b, err := c.For(spec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A different value here means that upgrading Imprint rebuilds every image that is not published yet
// and stops finding the ones that are.
func TestHashIsStable(t *testing.T) {
	const want = "6186d0ea0852ae901284bf373a3a696a5b38d70c04f9341341d17127d8863469"
	if got := mustFor(t, testConfig(), testSpec()).Hash; got != want {
		t.Errorf("hash = %s, want %s", got, want)
	}
}

func TestHashCoversEveryInput(t *testing.T) {
	base := mustFor(t, testConfig(), testSpec())
	for name, change := range map[string]func(*Config, *imprintv1.MachineImageSpec){
		"recipe":       func(c *Config, _ *imprintv1.MachineImageSpec) { c.RecipeHash = "changed" },
		"default OS":   func(c *Config, _ *imprintv1.MachineImageSpec) { c.DefaultBootcImage = "x" },
		"bootc image":  func(_ *Config, s *imprintv1.MachineImageSpec) { s.OS = bootc("quay.io/fedora/fedora-bootc@sha256:2") },
		"cloud image":  func(_ *Config, s *imprintv1.MachineImageSpec) { s.OS = cloudImage(ubuntu, "3") },
		"version":      func(_ *Config, s *imprintv1.MachineImageSpec) { s.KubernetesVersion = "v1.36.9" },
		"arch":         func(_ *Config, s *imprintv1.MachineImageSpec) { s.Architecture = "arm64" },
		"distribution": func(_ *Config, s *imprintv1.MachineImageSpec) { s.Distribution = imprintv1.DistributionK0s },
	} {
		c, s := testConfig(), testSpec()
		change(&c, &s)
		if got := mustFor(t, c, s); got.Hash == base.Hash || got.Name == base.Name || got.Destination.Name() == base.Destination.Name() {
			t.Errorf("changing the %s does not change the build", name)
		}
	}

	// Neither where the image goes nor who pushes it changes its content.
	s := testSpec()
	s.Platform.KubeVirt.Repository = "registry.example.com/other"
	s.Platform.KubeVirt.CredentialsSecretRef = &imprintv1.SecretReference{Name: "x"}
	other := mustFor(t, testConfig(), s)
	if other.Hash != base.Hash {
		t.Error("the repository or the credentials change the hash")
	}
	if other.Name == base.Name {
		t.Error("builds for different repositories share a Job")
	}
}

func TestOperatingSystem(t *testing.T) {
	c, s := testConfig(), testSpec()
	implicit := mustFor(t, c, s)
	s.OS = bootc(c.DefaultBootcImage)
	if explicit := mustFor(t, c, s); explicit.Hash != implicit.Hash {
		t.Error("asking for the default system builds another image")
	}

	s.OS = cloudImage(ubuntu, "3")
	first := mustFor(t, c, s)
	env := map[string]string{}
	for _, e := range c.Job(first, &imprintv1.MachineImage{Spec: s}).Spec.Template.Spec.InitContainers[0].Env {
		env[e.Name] = e.Value
	}
	if env["SYSTEM"] != "cloud-image" || env["CLOUD_IMAGE_URL"] != ubuntu || env["CLOUD_IMAGE_SHA256"] != "3" || env["BASE_IMAGE"] != "" {
		t.Errorf("unexpected environment %v", env)
	}
	s.OS = cloudImage(ubuntu+"2", "3")
	if second := mustFor(t, c, s); second.Hash != first.Hash {
		t.Error("the URL of a cloud image changes the hash")
	}
}

func TestOSSources(t *testing.T) {
	for name, tc := range map[string]struct {
		os      *imprintv1.OperatingSystem
		sources []string
		allowed bool
	}{
		"default prefix":       {bootc("quay.io/fedora/fedora-bootc@sha256:1"), ParseList(DefaultOSSources), true},
		"other repository":     {bootc("quay.io/someone/os@sha256:1"), ParseList(DefaultOSSources), false},
		"default URL":          {cloudImage(ubuntu, "1"), ParseList(DefaultOSSources), true},
		"other URL":            {cloudImage("https://example.com/os.img", "1"), ParseList(DefaultOSSources), false},
		"host as user":         {cloudImage("https://cloud-images.ubuntu.com@example.com/os.img", "1"), ParseList(DefaultOSSources), false},
		"any":                  {cloudImage("https://example.com/os.img", "1"), []string{AnyOSSource}, true},
		"none":                 {bootc("quay.io/fedora/fedora-bootc@sha256:1"), nil, false},
		"the default, no list": {bootc("base@sha256:1"), nil, true},
		"empty":                {&imprintv1.OperatingSystem{}, []string{AnyOSSource}, false},
	} {
		c, s := testConfig(), testSpec()
		c.OSSources, s.OS = tc.sources, tc.os
		if _, err := c.For(s); (err == nil) != tc.allowed {
			t.Errorf("%s: got %v, want allowed = %t", name, err, tc.allowed)
		}
	}
}

func TestDistribution(t *testing.T) {
	c := testConfig()
	distribution := func(b *Build) string {
		for _, e := range c.Job(b, &imprintv1.MachineImage{Spec: testSpec()}).Spec.Template.Spec.InitContainers[0].Env {
			if e.Name == "DISTRIBUTION" {
				return e.Value
			}
		}
		return ""
	}

	unset, upstream := testSpec(), testSpec()
	upstream.Distribution = imprintv1.DistributionUpstream
	if a, b := mustFor(t, c, unset), mustFor(t, c, upstream); a.Name != b.Name || distribution(a) != "upstream" {
		t.Error("upstream must be the default")
	}

	k0s := testSpec()
	k0s.Distribution, k0s.KubernetesVersion = imprintv1.DistributionK0s, "v1.36.8+k0s.0"
	b := mustFor(t, c, k0s)
	if !strings.HasPrefix(b.Destination.Name(), testRepository+":v1.36.8-k0s.0-amd64-") || distribution(b) != "k0s" {
		t.Errorf("unexpected destination %s for distribution %q", b.Destination.Name(), distribution(b))
	}
}

func TestForRejects(t *testing.T) {
	for name, change := range map[string]func(*imprintv1.MachineImageSpec){
		"no platform":            func(s *imprintv1.MachineImageSpec) { s.Platform.KubeVirt = nil },
		"repository with tag":    func(s *imprintv1.MachineImageSpec) { s.Platform.KubeVirt.Repository += ":v1" },
		"repository with digest": func(s *imprintv1.MachineImageSpec) { s.Platform.KubeVirt.Repository += "@sha256:1" },
		"repository with spaces": func(s *imprintv1.MachineImageSpec) { s.Platform.KubeVirt.Repository += " b" },
	} {
		s := testSpec()
		change(&s)
		c := testConfig()
		if _, err := c.For(s); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestInsecureRegistry(t *testing.T) {
	c := testConfig()
	insecure := func() bool {
		job := c.Job(mustFor(t, c, testSpec()), &imprintv1.MachineImage{Spec: testSpec()})
		return slices.ContainsFunc(job.Spec.Template.Spec.Containers[0].Env, func(e corev1.EnvVar) bool {
			return e.Name == "REGISTRY_INSECURE" && e.Value == "true"
		})
	}
	if insecure() {
		t.Error("registries must use HTTPS by default")
	}
	c.InsecureRegistries = []string{"registry.example.com"}
	if !insecure() {
		t.Error("the flag for insecure registries does not reach the build")
	}
}

func TestJob(t *testing.T) {
	c := testConfig()
	mi := &imprintv1.MachineImage{Spec: testSpec()}
	mi.UID = "uid"
	b := mustFor(t, c, mi.Spec)

	job := c.Job(b, mi)
	pod := job.Spec.Template.Spec
	if job.Namespace != "builds" || job.Name != b.Name || *job.Spec.BackoffLimit != 2 {
		t.Errorf("unexpected Job %s/%s with backoffLimit %d", job.Namespace, job.Name, *job.Spec.BackoffLimit)
	}
	if pod.ServiceAccountName != ServiceAccount || *pod.AutomountServiceAccountToken {
		t.Error("the build must use its own ServiceAccount, without a token")
	}
	if pod.NodeSelector["kubernetes.io/arch"] != "amd64" {
		t.Errorf("unexpected node selector %v", pod.NodeSelector)
	}
	env := map[string]string{}
	for _, e := range pod.InitContainers[0].Env {
		env[e.Name] = e.Value
	}
	if env["SYSTEM"] != "bootc" || env["PLATFORM"] != "kubevirt" || env["RECIPE_HASH"] != testRecipe ||
		env["BASE_IMAGE"] != "base@sha256:1" || env["KUBERNETES_VERSION"] != "v1.36.8" {
		t.Errorf("unexpected environment %v", env)
	}
	publisher := pod.Containers[0]
	if len(publisher.Env) != 1 || !strings.HasPrefix(publisher.Env[0].Value, "registry.example.com/node:v1.36.8-amd64-") {
		t.Errorf("unexpected environment to publish %v", publisher.Env)
	}
	if script := strings.TrimPrefix(publisher.Command[1], recipeDir); !fileExists("../../images" + script) {
		t.Errorf("the recipe does not have %s", script)
	}
	if publisher.SecurityContext.Privileged != nil || *publisher.SecurityContext.AllowPrivilegeEscalation {
		t.Error("publishing must not have privileges")
	}
	if len(pod.Volumes) != 2 {
		t.Error("a build without credentials must not mount any")
	}

	mi.Spec.Platform.KubeVirt.CredentialsSecretRef = &imprintv1.SecretReference{Name: "creds"}
	pod = c.Job(mustFor(t, c, mi.Spec), mi).Spec.Template.Spec
	if len(pod.Volumes) != 3 || pod.Volumes[2].Secret.SecretName != b.Name {
		t.Error("the credentials must come from the copy in the build namespace")
	}
	mounts := func(container corev1.Container) bool {
		return slices.ContainsFunc(container.VolumeMounts, func(m corev1.VolumeMount) bool {
			return m.Name == pod.Volumes[2].Name
		})
	}
	if mounts(pod.InitContainers[0]) || !mounts(pod.Containers[0]) {
		t.Error("only the container that publishes may have the credentials")
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
