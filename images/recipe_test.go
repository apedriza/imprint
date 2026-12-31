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
	"regexp"
	"strings"
	"testing"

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
	for _, d := range []string{"bootc", "bootc-k0s", "cloud-image", "builder"} {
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
	for _, path := range []string{"bootc/Containerfile", "bootc-k0s/Containerfile"} {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(content), "ARG BASE_IMAGE="+build.DefaultBootcImage+"\n") {
			t.Errorf("%s and build.DefaultBootcImage use different base images", path)
		}
	}
}

func TestRecipesInstallTheSameContainerd(t *testing.T) {
	const version = `CONTAINERD_VERSION=([0-9.]+)`
	found := map[string]string{}
	for _, path := range []string{"bootc/Containerfile", "cloud-image/build.sh"} {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		match := regexp.MustCompile(version).FindSubmatch(content)
		if match == nil {
			t.Fatalf("%s does not set CONTAINERD_VERSION", path)
		}
		found[string(match[1])] = path
	}
	if len(found) != 1 {
		t.Errorf("the recipes install different versions of containerd: %v", found)
	}
}
