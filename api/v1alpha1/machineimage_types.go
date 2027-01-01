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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	// ReadyCondition is True once the image is published and status.image can be used.
	ReadyCondition = "Ready"

	// ReadyReasonImageAvailable means the image is in the registry.
	ReadyReasonImageAvailable = "ImageAvailable"
	// ReadyReasonBuilding means a build is running or about to run.
	ReadyReasonBuilding = "Building"
	// ReadyReasonBuildRetrying means at least one attempt failed and the build is being retried.
	ReadyReasonBuildRetrying = "BuildRetrying"
	// ReadyReasonBuildFailed means every attempt failed. The build is not retried again until its Job
	// is deleted or the MachineImage is recreated.
	ReadyReasonBuildFailed = "BuildFailed"
	// ReadyReasonImageNotFound means the build finished but the image is not in the registry.
	ReadyReasonImageNotFound = "ImageNotFound"
	// ReadyReasonRegistryError means the registry could not be queried.
	ReadyReasonRegistryError = "RegistryError"
	// ReadyReasonInvalidCredentials means the credentials Secret is missing or malformed.
	ReadyReasonInvalidCredentials = "InvalidCredentials"
	// ReadyReasonInvalidSpec means the spec cannot be built.
	ReadyReasonInvalidSpec = "InvalidSpec"
)

// Distribution is a Kubernetes distribution Imprint knows how to install.
// +kubebuilder:validation:Enum=upstream;k0s
type Distribution string

const (
	// DistributionUpstream has the packages of the Kubernetes project, for the kubeadm providers of
	// Cluster API.
	DistributionUpstream Distribution = "upstream"
	// DistributionK0s is k0s, for the k0smotron providers of Cluster API.
	DistributionK0s Distribution = "k0s"
)

// Architecture is a CPU architecture, as named by Go and OCI.
// +kubebuilder:validation:Enum=amd64;arm64
type Architecture string

// MachineImageSpec defines the image to build. Everything except the credentials is immutable.
// +kubebuilder:validation:XValidation:rule="(self.distribution == 'k0s') == self.kubernetesVersion.contains('+k0s.')",message="kubernetesVersion must have a +k0s.N suffix with the k0s distribution, and only with it"
// +kubebuilder:validation:XValidation:rule="has(self.os) == has(oldSelf.os) && (!has(self.os) || self.os == oldSelf.os)",message="os is immutable"
type MachineImageSpec struct {
	// kubernetesVersion is the Kubernetes version to install, for example v1.36.8, or v1.36.8+k0s.0 with
	// the k0s distribution.
	// +required
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern=`^v1\.[0-9]+\.[0-9]+(\+k0s\.[0-9]+)?$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="kubernetesVersion is immutable"
	KubernetesVersion string `json:"kubernetesVersion"`

	// distribution is the Kubernetes distribution to install. With Cluster API, it must be the one that the
	// bootstrap and control plane providers of the machines use.
	// +optional
	// +kubebuilder:default=upstream
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="distribution is immutable"
	Distribution Distribution `json:"distribution,omitempty"`

	// architecture is the CPU architecture of the image. Builds run on a node of that architecture.
	// +optional
	// +kubebuilder:default=amd64
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="architecture is immutable"
	Architecture Architecture `json:"architecture,omitempty"`

	// os is the operating system Kubernetes is installed on. Defaults to the bootc image that the operator
	// of Imprint chose, which is CentOS Stream 10 unless changed.
	// +optional
	OS *OperatingSystem `json:"os,omitempty"`

	// platform is where the machines run. It decides the format of the image and where it is published.
	// +required
	Platform Platform `json:"platform"`
}

// OperatingSystem is the system Kubernetes is installed on. The operator of Imprint decides which sources
// are allowed, because builds run its code with privileges.
// +kubebuilder:validation:ExactlyOneOf=bootc;cloudImage
type OperatingSystem struct {
	// bootc is a system published as a bootable container image. Only the Fedora family is supported:
	// Fedora, CentOS Stream, RHEL and the like.
	// +optional
	Bootc *BootcImage `json:"bootc,omitempty"`

	// cloudImage is a system published as a disk image for clouds. It needs cloud-init, apt and an ext4
	// root filesystem, like the ones of Ubuntu and Debian.
	// +optional
	CloudImage *CloudImage `json:"cloudImage,omitempty"`
}

// BootcImage is a bootable container image.
type BootcImage struct {
	// image by digest, for example quay.io/centos-bootc/centos-bootc@sha256:<digest>. Builds pull it
	// without credentials.
	// +required
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^[a-zA-Z0-9][a-zA-Z0-9._:/-]*@sha256:[a-f0-9]{64}$`
	Image string `json:"image"`
}

// CloudImage is a disk image with an installed operating system.
type CloudImage struct {
	// url of the image, in any format that qemu-img reads, such as qcow2 or raw. It must be for the
	// architecture of the MachineImage.
	// +required
	// +kubebuilder:validation:MaxLength=1024
	// +kubebuilder:validation:Pattern=`^https?://[^\s]+$`
	URL string `json:"url"`

	// sha256 is the checksum of the file, in hexadecimal.
	// +required
	// +kubebuilder:validation:Pattern=`^[a-f0-9]{64}$`
	SHA256 string `json:"sha256"`
}

// Platform is where the machines run. Each one has its own image format.
// +kubebuilder:validation:ExactlyOneOf=kubevirt
type Platform struct {
	// kubevirt publishes a containerDisk: a container image with a qcow2 disk.
	// +optional
	KubeVirt *KubeVirtPlatform `json:"kubevirt,omitempty"`
}

// KubeVirtPlatform says where to publish a containerDisk.
type KubeVirtPlatform struct {
	// repository is the OCI repository the image is pushed to, without tag or digest,
	// for example registry.example.com/images/node.
	// Images are never deleted from it, not even when the MachineImage is.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="repository is immutable"
	Repository string `json:"repository"`

	// credentialsSecretRef references a Secret of type kubernetes.io/dockerconfigjson, in the same
	// namespace, with push access to the repository.
	// +optional
	CredentialsSecretRef *SecretReference `json:"credentialsSecretRef,omitempty"`
}

// SecretReference references a Secret in the namespace of the MachineImage.
type SecretReference struct {
	// name of the Secret.
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// MachineImageStatus defines the observed state of MachineImage.
type MachineImageStatus struct {
	// observedGeneration is the generation last processed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// image is the published image by digest. Once set it never changes, so upgrading Imprint does
	// not replace the machines that use it.
	// +optional
	Image string `json:"image,omitempty"`

	// hash identifies the combination of inputs the image is built from.
	// +optional
	Hash string `json:"hash,omitempty"`

	// buildJob is the name of the build Job, in the build namespace.
	// +optional
	BuildJob string `json:"buildJob,omitempty"`

	// conditions of the MachineImage. Known types: Ready.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Kubernetes",type=string,JSONPath=`.spec.kubernetesVersion`
// +kubebuilder:printcolumn:name="Arch",type=string,JSONPath=`.spec.architecture`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:printcolumn:name="Image",type=string,priority=1,JSONPath=`.status.image`

// MachineImage is an OS image with Kubernetes preinstalled. Deleting it stops its build but keeps the
// published image in the registry.
type MachineImage struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +required
	Spec MachineImageSpec `json:"spec"`

	// +optional
	Status MachineImageStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// MachineImageList contains a list of MachineImage.
type MachineImageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MachineImage `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &MachineImage{}, &MachineImageList{})
		return nil
	})
}
