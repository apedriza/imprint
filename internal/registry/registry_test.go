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

package registry

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestDigest(t *testing.T) {
	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, _ := r.BasicAuth(); user != "user" || pass != "pass" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()

	tag, err := name.NewTag(strings.TrimPrefix(server.URL, "http://") + "/node:v1")
	if err != nil {
		t.Fatal(err)
	}
	auth, err := Authenticator([]byte(`{"auths":{"`+tag.RegistryStr()+`":{"auth":"dXNlcjpwYXNz"}}}`), tag.Registry)
	if err != nil {
		t.Fatal(err)
	}

	if digest, err := Digest(context.Background(), tag, auth); err != nil || digest != "" {
		t.Errorf("missing tag: got %q, %v; want no digest and no error", digest, err)
	}
	image, err := random.Image(16, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(tag, image, remote.WithAuth(auth)); err != nil {
		t.Fatal(err)
	}
	want, _ := image.Digest()
	if digest, err := Digest(context.Background(), tag, auth); err != nil || digest != want.String() {
		t.Errorf("got %q, %v; want %s", digest, err, want)
	}
	if _, err := Digest(context.Background(), tag, authn.Anonymous); err == nil {
		t.Error("a rejected request must not look like a missing image")
	}
}

func TestAuthenticator(t *testing.T) {
	host, _ := name.NewRegistry("registry.example.com")
	hub, _ := name.NewRegistry("docker.io")
	const s3cret = "s3cret"
	for _, tc := range []struct {
		name, config string
		registry     name.Registry
		wantUser     string
	}{
		{"username and password", `{"auths":{"registry.example.com":{"username":"u","password":"s3cret"}}}`, host, "u"},
		{"Docker Hub", `{"auths":{"https://index.docker.io/v1/":{"auth":"dTpzM2NyZXQ="}}}`, hub, "u"},
		{"other registry", `{"auths":{"other.example.com":{"username":"u","password":"s3cret"}}}`, host, ""},
		{"credential helper", `{"credHelpers":{"registry.example.com":"evil"},"credsStore":"evil"}`, host, ""},
		{"malformed", `{"auths":{"registry.example.com":"s3cret`, host, ""},
		{"malformed auth", `{"auths":{"registry.example.com":{"auth":"s3cret"}}}`, host, ""},
		{"empty", ``, host, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth, err := Authenticator([]byte(tc.config), tc.registry)
			if tc.wantUser == "" {
				if err == nil {
					t.Fatal("expected an error")
				}
				if strings.Contains(err.Error(), s3cret) {
					t.Errorf("the error leaks the credentials: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := auth.Authorization()
			if err != nil || cfg.Username != tc.wantUser || cfg.Password != s3cret {
				t.Errorf("unexpected credentials for user %q, error %v", cfg.Username, err)
			}
		})
	}
}
