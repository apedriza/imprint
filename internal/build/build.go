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

// Package build turns a MachineImage into a tag and the Job that builds it.
package build

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
)

const (
	// DefaultCentOSStream10Image must match the default in the Containerfiles of images/centos-bootc*.
	DefaultCentOSStream10Image = "quay.io/centos-bootc/centos-bootc@sha256:0df2ed8fd881b36b34f559c59eb5c4a51992f69b1ce05203307ce29ed1a76f87"

	// ServiceAccount runs the build pods. It has no API access.
	ServiceAccount = "imprint-builder"

	// OwnerAnnotation is the UID of the MachineImage that created a Job and provides its credentials.
	OwnerAnnotation = "imprint.dev/machineimage-uid"

	hashLength      = 16
	deadlineSeconds = 60 * 60
	authDir         = "/run/imprint/auth"
	authFile        = "config.json"
)

// Config is the part of a build that the operator of Imprint decides.
type Config struct {
	// Namespace the privileged build Jobs run in.
	Namespace string
	// BuilderImage is built from images/builder/Containerfile.
	BuilderImage string
	// RecipeHash is the recipe in BuilderImage.
	RecipeHash string
	// BaseImages maps each supported OS to its bootc image, by digest.
	BaseImages map[imprintv1.BaseOS]string
	// InsecureRegistries are contacted over plain HTTP.
	InsecureRegistries []string
	// MaxAttempts is how many times a build is tried.
	MaxAttempts int32
}

// Build is a unique combination of inputs and repository.
type Build struct {
	// Hash identifies the inputs. It does not depend on the MachineImage or the repository.
	Hash string
	// Name of the Job. MachineImages with the same inputs and repository share it.
	Name string
	// Tag the image is published as.
	Tag name.Tag

	spec      imprintv1.MachineImageSpec
	baseImage string
	insecure  bool
}

// For returns the build a spec asks for. Errors are permanent.
func (c *Config) For(spec imprintv1.MachineImageSpec) (*Build, error) {
	baseImage, ok := c.BaseImages[spec.BaseOS]
	if !ok {
		return nil, fmt.Errorf("unsupported base OS %q", spec.BaseOS)
	}
	if spec.Distribution == "" {
		spec.Distribution = imprintv1.DistributionUpstream
	}
	// Left out of the hash for upstream, which was the only one before the field existed.
	distribution := spec.Distribution
	if distribution == imprintv1.DistributionUpstream {
		distribution = ""
	}

	// Field order and names are part of the hash: changing them rebuilds every image.
	inputs, err := json.Marshal(struct {
		Recipe            string
		BaseImage         string
		KubernetesVersion string
		Architecture      imprintv1.Architecture
		Format            imprintv1.ImageFormat
		Distribution      imprintv1.Distribution `json:",omitempty"`
	}{c.RecipeHash, baseImage, spec.KubernetesVersion, spec.Architecture, spec.Format, distribution})
	if err != nil {
		return nil, err
	}
	hash := sum(string(inputs))

	repository, err := name.NewRepository(spec.Repository)
	if err != nil {
		return nil, fmt.Errorf("invalid repository: %w", err)
	}
	insecure := slices.Contains(c.InsecureRegistries, repository.RegistryStr())
	var opts []name.Option
	if insecure {
		opts = append(opts, name.Insecure)
	}
	// Tags cannot have the "+" of versions such as v1.36.8+k0s.0.
	tag, err := name.NewTag(fmt.Sprintf("%s:%s-%s-%s", repository.Name(),
		strings.ReplaceAll(spec.KubernetesVersion, "+", "-"), spec.Architecture, hash[:hashLength]), opts...)
	if err != nil {
		return nil, fmt.Errorf("invalid repository: %w", err)
	}

	return &Build{
		Hash:      hash,
		Name:      "imprint-" + sum(tag.Name())[:hashLength],
		Tag:       tag,
		spec:      spec,
		baseImage: baseImage,
		insecure:  insecure,
	}, nil
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Job returns the Job that builds and publishes the image on behalf of a MachineImage.
func (c *Config) Job(b *Build, owner *imprintv1.MachineImage) *batchv1.Job {
	labels := map[string]string{
		"app.kubernetes.io/name":      "imprint-build",
		"app.kubernetes.io/component": "build",
	}
	container := corev1.Container{
		Name:  "build",
		Image: c.BuilderImage,
		Env: []corev1.EnvVar{
			{Name: "IMAGE", Value: b.Tag.Name()},
			{Name: "DISTRIBUTION", Value: string(b.spec.Distribution)},
			{Name: "KUBERNETES_VERSION", Value: b.spec.KubernetesVersion},
			{Name: "BASE_IMAGE", Value: b.baseImage},
			{Name: "RECIPE_HASH", Value: c.RecipeHash},
		},
		Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("1"),
			corev1.ResourceMemory: resource.MustParse("2Gi"),
		}},
		// osbuild needs loop devices and mounts. This gives the build root on its node.
		SecurityContext: &corev1.SecurityContext{Privileged: new(true)},
		VolumeMounts: []corev1.VolumeMount{
			{Name: "containers", MountPath: "/var/lib/containers"},
			{Name: "work", MountPath: "/work"},
		},
	}
	if b.insecure {
		container.Env = append(container.Env, corev1.EnvVar{Name: "REGISTRY_INSECURE", Value: "true"})
	}
	emptyDir := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	volumes := []corev1.Volume{
		{Name: "containers", VolumeSource: emptyDir},
		{Name: "work", VolumeSource: emptyDir},
	}
	if owner.Spec.CredentialsSecretRef != nil {
		container.Env = append(container.Env,
			corev1.EnvVar{Name: "REGISTRY_AUTH_FILE", Value: authDir + "/" + authFile})
		container.VolumeMounts = append(container.VolumeMounts,
			corev1.VolumeMount{Name: "auth", MountPath: authDir, ReadOnly: true})
		volumes = append(volumes, corev1.Volume{Name: "auth", VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				// The copy made by Secret. The pod waits until it exists.
				SecretName: b.Name,
				Items:      []corev1.KeyToPath{{Key: corev1.DockerConfigJsonKey, Path: authFile}},
			},
		}})
	}

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      b.Name,
			Namespace: c.Namespace,
			Labels:    labels,
			Annotations: map[string]string{
				OwnerAnnotation:          string(owner.UID),
				"imprint.dev/created-by": owner.Namespace + "/" + owner.Name,
			},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          new(max(c.MaxAttempts, 1) - 1),
			ActiveDeadlineSeconds: ptr.To[int64](deadlineSeconds),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					// Never, so that the logs of failed attempts are kept.
					RestartPolicy:                corev1.RestartPolicyNever,
					ServiceAccountName:           ServiceAccount,
					AutomountServiceAccountToken: new(false),
					EnableServiceLinks:           new(false),
					NodeSelector:                 map[string]string{corev1.LabelArchStable: string(b.spec.Architecture)},
					Containers:                   []corev1.Container{container},
					Volumes:                      volumes,
				},
			},
		},
	}
}

// Secret returns the copy of the registry credentials for a Job. It is garbage collected with it.
func Secret(job *batchv1.Job, dockerConfig []byte) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      job.Name,
			Namespace: job.Namespace,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: batchv1.SchemeGroupVersion.String(),
				Kind:       "Job",
				Name:       job.Name,
				UID:        job.UID,
			}},
		},
		Type: corev1.SecretTypeDockerConfigJson,
		Data: map[string][]byte{corev1.DockerConfigJsonKey: dockerConfig},
	}
}

// ParseList splits a comma-separated flag.
func ParseList(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' })
}
