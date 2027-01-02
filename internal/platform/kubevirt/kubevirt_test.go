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

package kubevirt

import (
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	corev1 "k8s.io/api/core/v1"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
	"github.com/apedriza/imprint/internal/platform"
)

var testImage = platform.Image{
	Hash: "0123456789abcdef0123", KubernetesVersion: "v1.36.8+k0s.0", Architecture: "amd64",
}

func mustDestination(t *testing.T, p *Platform) platform.Destination {
	t.Helper()
	d, err := p.Destination(testImage)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestName(t *testing.T) {
	p := &Platform{Spec: imprintv1.KubeVirtPlatform{Repository: "registry.example.com/node"}}
	want := "registry.example.com/node:v1.36.8-k0s.0-amd64-0123456789abcdef"
	if got := mustDestination(t, p).Name(); got != want {
		t.Errorf("name = %s, want %s", got, want)
	}
}

func TestFind(t *testing.T) {
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	d := mustDestination(t, &Platform{
		Spec:               imprintv1.KubeVirtPlatform{Repository: host + "/node"},
		InsecureRegistries: []string{host},
	})

	if got, err := d.Find(t.Context(), nil); got != "" || err != nil {
		t.Errorf("got %q and %v for an image that is not published", got, err)
	}

	image, err := random.Image(16, 1)
	if err != nil {
		t.Fatal(err)
	}
	tag, err := name.NewTag(d.Name(), name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(tag, image); err != nil {
		t.Fatal(err)
	}
	digest, _ := image.Digest()
	if got, err := d.Find(t.Context(), nil); got != host+"/node@"+digest.String() || err != nil {
		t.Errorf("got %q and %v, want the image by digest", got, err)
	}

	server.Close()
	if _, err := d.Find(t.Context(), nil); err == nil {
		t.Error("an unreachable registry must not look like a missing image")
	}
}

func TestCredentials(t *testing.T) {
	d := mustDestination(t, &Platform{Spec: imprintv1.KubeVirtPlatform{
		Repository:           "registry.example.com/node",
		CredentialsSecretRef: &imprintv1.SecretReference{Name: "creds"},
	}})
	if got := d.CredentialsSecret(); got != "creds" {
		t.Errorf("unexpected Secret %q", got)
	}
	const valid = `{"auths":{"registry.example.com":{"username":"u","password":"s3cret"}}}`
	secret := func(kind corev1.SecretType, config string) *corev1.Secret {
		return &corev1.Secret{Type: kind, Data: map[string][]byte{
			corev1.DockerConfigJsonKey: []byte(config), "other": []byte("private"),
		}}
	}

	got, err := d.Credentials(secret(corev1.SecretTypeDockerConfigJson, valid))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Data) != 1 || string(got.Data[corev1.DockerConfigJsonKey]) != valid {
		t.Error("the build must get the Docker config and nothing else")
	}

	for what, invalid := range map[string]*corev1.Secret{
		"other type":     secret(corev1.SecretTypeOpaque, valid),
		"other registry": secret(corev1.SecretTypeDockerConfigJson, strings.ReplaceAll(valid, "registry.", "other.")),
		"malformed":      secret(corev1.SecretTypeDockerConfigJson, valid[:60]),
	} {
		_, err := d.Credentials(invalid)
		if err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: got %v, want an error that does not quote the Secret", what, err)
		}
	}
}
