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

// Package registry queries OCI registries.
package registry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/docker/cli/cli/config"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// Digest returns the digest a tag points to, or "" if the tag does not exist.
func Digest(ctx context.Context, tag name.Tag, auth authn.Authenticator) (string, error) {
	desc, err := remote.Head(tag, remote.WithContext(ctx), remote.WithAuth(auth))
	if err != nil {
		var terr *transport.Error
		if errors.As(err, &terr) && terr.StatusCode == http.StatusNotFound {
			return "", nil
		}
		return "", err
	}
	return desc.Digest.String(), nil
}

// Authenticator returns the credentials for a registry in a .dockerconfigjson document.
func Authenticator(dockerConfig []byte, registry name.Registry) (authn.Authenticator, error) {
	cfg, err := config.LoadFromReader(bytes.NewReader(dockerConfig))
	if err != nil {
		// The parser's error can quote the document.
		return nil, errors.New("not a valid Docker config")
	}
	// The document comes from a user: never run the credential helpers it names.
	cfg.CredentialsStore = ""
	cfg.CredentialHelpers = nil

	key := registry.RegistryStr()
	if key == name.DefaultRegistry {
		key = authn.DefaultAuthKey
	}
	entry, err := cfg.GetAuthConfig(key)
	if err != nil {
		return nil, fmt.Errorf("no usable credentials for %s", key)
	}
	auth := authn.AuthConfig{
		Username:      entry.Username,
		Password:      entry.Password,
		Auth:          entry.Auth,
		IdentityToken: entry.IdentityToken,
		RegistryToken: entry.RegistryToken,
	}
	if auth == (authn.AuthConfig{}) {
		return nil, fmt.Errorf("no credentials for %s", key)
	}
	return authn.FromConfig(auth), nil
}
