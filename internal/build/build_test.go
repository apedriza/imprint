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
	"strings"
	"testing"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
)

const testRecipe = "recipe"

func testConfig() Config {
	return Config{
		Namespace:    "builds",
		BuilderImage: "builder:test",
		RecipeHash:   testRecipe,
		BaseImages:   map[imprintv1.BaseOS]string{imprintv1.BaseOSCentOSStream10: "base@sha256:1"},
		MaxAttempts:  3,
	}
}

func testSpec() imprintv1.MachineImageSpec {
	return imprintv1.MachineImageSpec{
		KubernetesVersion: "v1.36.8",
		BaseOS:            imprintv1.BaseOSCentOSStream10,
		Architecture:      "amd64",
		Format:            imprintv1.ImageFormatContainerDisk,
		Repository:        "registry.example.com/node",
	}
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
		"base image":   func(c *Config, _ *imprintv1.MachineImageSpec) { c.BaseImages[imprintv1.BaseOSCentOSStream10] = "x" },
		"version":      func(_ *Config, s *imprintv1.MachineImageSpec) { s.KubernetesVersion = "v1.36.9" },
		"arch":         func(_ *Config, s *imprintv1.MachineImageSpec) { s.Architecture = "arm64" },
		"format":       func(_ *Config, s *imprintv1.MachineImageSpec) { s.Format = "other" },
		"distribution": func(_ *Config, s *imprintv1.MachineImageSpec) { s.Distribution = imprintv1.DistributionK0s },
	} {
		c, s := testConfig(), testSpec()
		change(&c, &s)
		if got := mustFor(t, c, s); got.Hash == base.Hash || got.Name == base.Name || got.Tag == base.Tag {
			t.Errorf("changing the %s does not change the build", name)
		}
	}

	// Neither where the image goes nor who pushes it changes its content.
	s := testSpec()
	s.Repository = "registry.example.com/other"
	s.CredentialsSecretRef = &imprintv1.SecretReference{Name: "x"}
	other := mustFor(t, testConfig(), s)
	if other.Hash != base.Hash {
		t.Error("the repository or the credentials change the hash")
	}
	if other.Name == base.Name {
		t.Error("builds for different repositories share a Job")
	}
}

func TestDistribution(t *testing.T) {
	c := testConfig()
	distribution := func(b *Build) string {
		for _, e := range c.Job(b, &imprintv1.MachineImage{Spec: testSpec()}).Spec.Template.Spec.Containers[0].Env {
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
	if !strings.HasPrefix(b.Tag.TagStr(), "v1.36.8-k0s.0-amd64-") || distribution(b) != "k0s" {
		t.Errorf("unexpected tag %s for distribution %q", b.Tag.TagStr(), distribution(b))
	}
}

func TestForRejects(t *testing.T) {
	for name, change := range map[string]func(*imprintv1.MachineImageSpec){
		"unknown OS":             func(s *imprintv1.MachineImageSpec) { s.BaseOS = "other" },
		"repository with tag":    func(s *imprintv1.MachineImageSpec) { s.Repository = "registry.example.com/node:v1" },
		"repository with digest": func(s *imprintv1.MachineImageSpec) { s.Repository = "registry.example.com/node@sha256:1" },
		"repository with spaces": func(s *imprintv1.MachineImageSpec) { s.Repository = "registry.example.com/a b" },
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
	if got := mustFor(t, c, testSpec()).Tag.Scheme(); got != "https" {
		t.Errorf("scheme = %s, want https", got)
	}
	c.InsecureRegistries = []string{"registry.example.com"}
	if got := mustFor(t, c, testSpec()).Tag.Scheme(); got != "http" {
		t.Errorf("scheme = %s, want http", got)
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
	for _, e := range pod.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if !strings.HasPrefix(env["IMAGE"], "registry.example.com/node:v1.36.8-amd64-") || env["RECIPE_HASH"] != testRecipe ||
		env["BASE_IMAGE"] != "base@sha256:1" || env["KUBERNETES_VERSION"] != "v1.36.8" {
		t.Errorf("unexpected environment %v", env)
	}
	if _, ok := env["REGISTRY_AUTH_FILE"]; ok || len(pod.Volumes) != 2 {
		t.Error("a build without credentials must not mount any")
	}

	mi.Spec.CredentialsSecretRef = &imprintv1.SecretReference{Name: "creds"}
	pod = c.Job(b, mi).Spec.Template.Spec
	if len(pod.Volumes) != 3 || pod.Volumes[2].Secret.SecretName != b.Name {
		t.Error("the credentials must come from the copy in the build namespace")
	}
}
