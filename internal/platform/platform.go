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

// Package platform defines what Imprint needs from the platforms that images are published to.
package platform

import (
	"context"

	corev1 "k8s.io/api/core/v1"
)

// Image identifies an image to publish.
type Image struct {
	// Hash of everything that decides the content of the image.
	Hash              string
	KubernetesVersion string
	Architecture      string
}

// Platform is where machines run, as configured in a MachineImage.
type Platform interface {
	// Recipe is the directory in images/platform with what the disk needs to run in the platform, and with
	// publish.sh, which publishes it.
	Recipe() string
	// Format of the published image. It is part of the hash.
	Format() string
	// Destination returns where an image is published. Errors are permanent.
	Destination(image Image) (Destination, error)
}

// Destination is the place of one image in a platform. Images are found by it, so the same image must always
// have the same destination.
type Destination interface {
	// Name is unique among all the platforms. MachineImages with the same one share the build.
	Name() string
	// CredentialsSecret is the name of the Secret with the credentials, in the namespace of the MachineImage,
	// or "" to use none.
	CredentialsSecret() string
	// Credentials checks that Secret and returns its type and the data that the build needs. Errors are
	// shown to the user, so they must not quote the content.
	Credentials(secret *corev1.Secret) (*corev1.Secret, error)
	// Find returns the reference that machines use to boot the image, or "" if it is not published. The
	// credentials are what Credentials returned, or nil.
	Find(ctx context.Context, credentials *corev1.Secret) (string, error)
	// Publish returns what publish.sh needs to publish the image. credentialsSecret is the Secret with the
	// credentials in the build namespace, or "".
	Publish(credentialsSecret string) Publish
}

// Publish is added to the container that publishes the disk. The one that builds it runs code of the operating
// system with privileges, so it does not get any of this.
type Publish struct {
	Env          []corev1.EnvVar
	VolumeMounts []corev1.VolumeMount
	Volumes      []corev1.Volume
}
