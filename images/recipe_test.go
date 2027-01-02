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

package images

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
	"github.com/apedriza/imprint/internal/build"
)

// The builder image checks the hash with this pipeline.
func TestRecipeHashMatchesBuildScript(t *testing.T) {
	const pipeline = `find . -type f | LC_ALL=C sort | xargs sha256sum | sha256sum | cut -d' ' -f1`
	script, err := os.ReadFile("builder/build.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), pipeline) {
		t.Fatal("build.sh no longer uses the pipeline tested here")
	}
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("sha256sum is not installed")
	}

	dir := t.TempDir()
	for _, d := range []string{"builder", "distribution", "platform", "system"} {
		if err := os.CopyFS(dir+"/"+d, os.DirFS(d)); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-c", pipeline)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got, err := RecipeHash()
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(out)); got != want {
		t.Errorf("RecipeHash() = %s, build.sh computes %s", got, want)
	}
}

func TestDefaultBaseImageMatchesContainerfile(t *testing.T) {
	content, err := os.ReadFile("system/bootc/Containerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "ARG BASE_IMAGE="+build.DefaultBootcImage+"\n") {
		t.Error("the Containerfile and build.DefaultBootcImage use different base images")
	}
}

// The API and the recipe must have the same distributions.
func TestDistributions(t *testing.T) {
	for _, d := range []imprintv1.Distribution{imprintv1.DistributionUpstream, imprintv1.DistributionK0s} {
		if _, err := os.Stat("distribution/" + string(d) + "/build.sh"); err != nil {
			t.Error(err)
		}
	}
}
