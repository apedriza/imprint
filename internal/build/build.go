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

// Package build turns a MachineImage into a destination and the Job that builds it.
package build

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
	"github.com/apedriza/imprint/internal/platform"
	"github.com/apedriza/imprint/internal/platform/kubevirt"
)

const (
	// DefaultBootcImage is CentOS Stream 10. It must match the default in images/system/bootc/Containerfile.
	DefaultBootcImage = "quay.io/centos-bootc/centos-bootc@sha256:0df2ed8fd881b36b34f559c59eb5c4a51992f69b1ce05203307ce29ed1a76f87"

	// ServiceAccount runs the build pods. It has no API access.
	ServiceAccount = "imprint-builder"

	// OwnerAnnotation is the UID of the MachineImage that created a Job and provides its credentials.
	OwnerAnnotation = "imprint.dev/machineimage-uid"

	// DefaultOSSources are the repositories where the default system and the ones used in the tests are
	// published by their own projects.
	DefaultOSSources = "quay.io/centos-bootc/,quay.io/fedora/,https://cloud-images.ubuntu.com/"

	// AnyOSSource allows every source.
	AnyOSSource = "*"

	// The names of the containers of a build, in order.
	diskContainer    = "disk"
	publishContainer = "publish"

	recipeDir = "/usr/share/imprint/recipe"

	hashLength      = 16
	deadlineSeconds = 60 * 60
)

// Config is the part of a build that the operator of Imprint decides.
type Config struct {
	// Namespace the privileged build Jobs run in.
	Namespace string
	// BuilderImage is built from images/builder/Containerfile.
	BuilderImage string
	// RecipeHash is the recipe in BuilderImage.
	RecipeHash string
	// DefaultBootcImage is the operating system of the MachineImages that do not choose one, by digest.
	DefaultBootcImage string
	// OSSources are the prefixes of the images and URLs that a MachineImage may choose, or AnyOSSource.
	// Builds run code of the operating system with privileges.
	OSSources []string
	// InsecureRegistries are contacted over plain HTTP.
	InsecureRegistries []string
	// MaxAttempts is how many times a build is tried.
	MaxAttempts int32
}

// Build is a unique combination of inputs and destination.
type Build struct {
	// Hash identifies the inputs. It does not depend on the MachineImage or the destination.
	Hash string
	// Name of the Job. MachineImages with the same inputs and destination share it.
	Name string
	// Destination the image is published to.
	Destination platform.Destination

	spec       imprintv1.MachineImageSpec
	platform   string
	bootcImage string
	cloudImage imprintv1.CloudImage
}

// For returns the build a spec asks for. Errors are permanent.
func (c *Config) For(spec imprintv1.MachineImageSpec) (*Build, error) {
	target, err := c.platform(spec.Platform)
	if err != nil {
		return nil, err
	}
	bootcImage, cloudImage, err := c.operatingSystem(spec.OS)
	if err != nil {
		return nil, err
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
		Format            string
		Distribution      imprintv1.Distribution `json:",omitempty"`
		// The checksum is enough: the same file can have several URLs.
		CloudImage string `json:",omitempty"`
	}{c.RecipeHash, bootcImage, spec.KubernetesVersion, spec.Architecture, target.Format(), distribution,
		cloudImage.SHA256})
	if err != nil {
		return nil, err
	}
	hash := sum(string(inputs))

	destination, err := target.Destination(platform.Image{
		Hash:              hash,
		KubernetesVersion: spec.KubernetesVersion,
		Architecture:      string(spec.Architecture),
	})
	if err != nil {
		return nil, err
	}

	return &Build{
		Hash:        hash,
		Name:        "imprint-" + sum(destination.Name())[:hashLength],
		Destination: destination,
		spec:        spec,
		platform:    target.Recipe(),
		bootcImage:  bootcImage,
		cloudImage:  cloudImage,
	}, nil
}

// platform returns the platform that a MachineImage chose. New ones are added here.
func (c *Config) platform(spec imprintv1.Platform) (platform.Platform, error) {
	switch {
	case spec.KubeVirt != nil:
		return &kubevirt.Platform{Spec: *spec.KubeVirt, InsecureRegistries: c.InsecureRegistries}, nil
	default:
		return nil, errors.New("the platform is required")
	}
}

// operatingSystem returns either a bootc image or a cloud image.
func (c *Config) operatingSystem(os *imprintv1.OperatingSystem) (string, imprintv1.CloudImage, error) {
	var bootc string
	var cloud imprintv1.CloudImage
	switch {
	case os == nil:
		return c.DefaultBootcImage, cloud, nil
	case os.Bootc != nil:
		bootc = os.Bootc.Image
	case os.CloudImage != nil:
		cloud = *os.CloudImage
	default:
		return "", cloud, errors.New("the os is empty")
	}
	source := bootc + cloud.URL
	if source != c.DefaultBootcImage && !slices.ContainsFunc(c.OSSources, func(allowed string) bool {
		return allowed == AnyOSSource || strings.HasPrefix(source, allowed)
	}) {
		return "", cloud, fmt.Errorf("the operator of Imprint does not allow operating systems from %s; "+
			"see --allowed-os-sources", source)
	}
	return bootc, cloud, nil
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Job returns the Job that builds and publishes the image on behalf of a MachineImage. A privileged container
// builds the disk, and then another one without privileges publishes it.
func (c *Config) Job(b *Build, owner *imprintv1.MachineImage) *batchv1.Job {
	labels := map[string]string{
		"app.kubernetes.io/name":      "imprint-build",
		"app.kubernetes.io/component": "build",
	}
	system := "bootc"
	if b.cloudImage.URL != "" {
		system = "cloud-image"
	}
	// Where the first container leaves the disk for the second one.
	work := corev1.VolumeMount{Name: "work", MountPath: "/work"}
	disk := corev1.Container{
		Name:  diskContainer,
		Image: c.BuilderImage,
		Env: []corev1.EnvVar{
			{Name: "SYSTEM", Value: system},
			{Name: "DISTRIBUTION", Value: string(b.spec.Distribution)},
			{Name: "PLATFORM", Value: b.platform},
			{Name: "KUBERNETES_VERSION", Value: b.spec.KubernetesVersion},
			{Name: "BASE_IMAGE", Value: b.bootcImage},
			{Name: "CLOUD_IMAGE_URL", Value: b.cloudImage.URL},
			{Name: "CLOUD_IMAGE_SHA256", Value: b.cloudImage.SHA256},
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
			work,
		},
	}

	credentialsSecret := ""
	if b.Destination.CredentialsSecret() != "" {
		// The copy made by Secret. The pod waits until it exists.
		credentialsSecret = b.Name
	}
	publish := b.Destination.Publish(credentialsSecret)
	publisher := corev1.Container{
		Name:    publishContainer,
		Image:   c.BuilderImage,
		Command: []string{"/bin/bash", recipeDir + "/platform/" + b.platform + "/publish.sh"},
		Env:     publish.Env,
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: new(false),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		VolumeMounts: append([]corev1.VolumeMount{work}, publish.VolumeMounts...),
	}
	emptyDir := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	volumes := append([]corev1.Volume{
		{Name: "containers", VolumeSource: emptyDir},
		{Name: work.Name, VolumeSource: emptyDir},
	}, publish.Volumes...)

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
				ObjectMeta: metav1.ObjectMeta{
					Labels: labels,
					// Most failures are in this one, so show its logs by default.
					Annotations: map[string]string{"kubectl.kubernetes.io/default-container": diskContainer},
				},
				Spec: corev1.PodSpec{
					// Never, so that the logs of failed attempts are kept.
					RestartPolicy:                corev1.RestartPolicyNever,
					ServiceAccountName:           ServiceAccount,
					AutomountServiceAccountToken: new(false),
					EnableServiceLinks:           new(false),
					NodeSelector:                 map[string]string{corev1.LabelArchStable: string(b.spec.Architecture)},
					InitContainers:               []corev1.Container{disk},
					Containers:                   []corev1.Container{publisher},
					Volumes:                      volumes,
				},
			},
		},
	}
}

// Secret returns the copy of the credentials of the platform for a Job. It is garbage collected with it.
func Secret(job *batchv1.Job, credentials *corev1.Secret) *corev1.Secret {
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
		Type: credentials.Type,
		Data: credentials.Data,
	}
}

// ParseList splits a comma-separated flag.
func ParseList(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' })
}
