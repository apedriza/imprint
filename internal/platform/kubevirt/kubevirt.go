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

// Package kubevirt publishes images as containerDisks in an OCI registry.
package kubevirt

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	corev1 "k8s.io/api/core/v1"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
	"github.com/apedriza/imprint/internal/platform"
	"github.com/apedriza/imprint/internal/registry"
)

const (
	tagHashLength = 16
	authDir       = "/run/imprint/auth"
	authFile      = "config.json"
)

// Platform publishes to the repository of a MachineImage.
type Platform struct {
	// Spec is the configuration in the MachineImage.
	Spec imprintv1.KubeVirtPlatform
	// InsecureRegistries are contacted over plain HTTP.
	InsecureRegistries []string
}

var _ platform.Platform = &Platform{}

// Recipe implements platform.Platform.
func (p *Platform) Recipe() string { return "kubevirt" }

// Format implements platform.Platform.
func (p *Platform) Format() string { return "containerDisk" }

// Destination implements platform.Platform.
func (p *Platform) Destination(image platform.Image) (platform.Destination, error) {
	repository, err := name.NewRepository(p.Spec.Repository)
	if err != nil {
		return nil, fmt.Errorf("invalid repository: %w", err)
	}
	insecure := slices.Contains(p.InsecureRegistries, repository.RegistryStr())
	var opts []name.Option
	if insecure {
		opts = append(opts, name.Insecure)
	}
	// Tags cannot have the "+" of versions such as v1.36.8+k0s.0.
	tag, err := name.NewTag(fmt.Sprintf("%s:%s-%s-%s", repository.Name(),
		strings.ReplaceAll(image.KubernetesVersion, "+", "-"), image.Architecture, image.Hash[:tagHashLength]), opts...)
	if err != nil {
		return nil, fmt.Errorf("invalid repository: %w", err)
	}
	d := &destination{tag: tag, insecure: insecure}
	if ref := p.Spec.CredentialsSecretRef; ref != nil {
		d.credentialsSecret = ref.Name
	}
	return d, nil
}

// destination is a tag in a registry.
type destination struct {
	tag               name.Tag
	insecure          bool
	credentialsSecret string
}

func (d *destination) Name() string { return d.tag.Name() }

func (d *destination) CredentialsSecret() string { return d.credentialsSecret }

func (d *destination) Credentials(secret *corev1.Secret) (*corev1.Secret, error) {
	if secret.Type != corev1.SecretTypeDockerConfigJson {
		return nil, fmt.Errorf("not of type %s", corev1.SecretTypeDockerConfigJson)
	}
	dockerConfig := secret.Data[corev1.DockerConfigJsonKey]
	if _, err := registry.Authenticator(dockerConfig, d.tag.Registry); err != nil {
		return nil, err
	}
	return &corev1.Secret{
		Type: secret.Type,
		Data: map[string][]byte{corev1.DockerConfigJsonKey: dockerConfig},
	}, nil
}

func (d *destination) Find(ctx context.Context, credentials *corev1.Secret) (string, error) {
	auth := authn.Anonymous
	if credentials != nil {
		var err error
		if auth, err = registry.Authenticator(credentials.Data[corev1.DockerConfigJsonKey], d.tag.Registry); err != nil {
			return "", err
		}
	}
	digest, err := registry.Digest(ctx, d.tag, auth)
	if err != nil || digest == "" {
		return "", err
	}
	return d.tag.Digest(digest).Name(), nil
}

// Publish returns the inputs of images/platform/kubevirt/publish.sh.
func (d *destination) Publish(credentialsSecret string) platform.Publish {
	publish := platform.Publish{Env: []corev1.EnvVar{{Name: "IMAGE", Value: d.tag.Name()}}}
	if d.insecure {
		publish.Env = append(publish.Env, corev1.EnvVar{Name: "REGISTRY_INSECURE", Value: "true"})
	}
	if credentialsSecret != "" {
		publish.Env = append(publish.Env, corev1.EnvVar{Name: "REGISTRY_AUTH_FILE", Value: authDir + "/" + authFile})
		publish.VolumeMounts = []corev1.VolumeMount{{Name: "auth", MountPath: authDir, ReadOnly: true}}
		publish.Volumes = []corev1.Volume{{Name: "auth", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: credentialsSecret,
				Items:      []corev1.KeyToPath{{Key: corev1.DockerConfigJsonKey, Path: authFile}},
			},
		}}}
	}
	return publish
}
