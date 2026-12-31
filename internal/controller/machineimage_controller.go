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

// Package controller contains the Imprint controllers.
package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
	"github.com/apedriza/imprint/internal/build"
	"github.com/apedriza/imprint/internal/registry"
)

const (
	// Finalizer stops the build before a MachineImage goes away. Builds run in another namespace, so
	// owner references cannot do it.
	Finalizer = "imprint.dev/build"

	registryTimeout = 15 * time.Second
	// Secrets and registries are not watched, so check them again after this time.
	retryInterval = 30 * time.Second
)

// MachineImageReconciler builds and publishes the image of each MachineImage.
type MachineImageReconciler struct {
	// Client must not cache Secrets: the controller may only get them by name.
	client.Client
	Build build.Config
}

// +kubebuilder:rbac:groups=imprint.dev,resources=machineimages,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=imprint.dev,resources=machineimages/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=imprint.dev,resources=machineimages/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// Access to the build namespace is granted in config/builder.

// Reconcile publishes the image, reusing it if it is already in the registry. The build itself runs in
// a Job.
func (r *MachineImageReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	mi := &imprintv1.MachineImage{}
	if err := r.Get(ctx, req.NamespacedName, mi); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !mi.DeletionTimestamp.IsZero() {
		if !controllerutil.ContainsFinalizer(mi, Finalizer) {
			return ctrl.Result{}, nil
		}
		if err := r.releaseJob(ctx, mi, mi.Status.BuildJob); err != nil {
			return ctrl.Result{}, err
		}
		controllerutil.RemoveFinalizer(mi, Finalizer)
		return ctrl.Result{}, client.IgnoreNotFound(r.Update(ctx, mi))
	}
	if controllerutil.AddFinalizer(mi, Finalizer) {
		if err := r.Update(ctx, mi); err != nil {
			return ctrl.Result{}, err
		}
	}

	before := mi.DeepCopy()
	result, err := r.reconcile(ctx, mi)
	mi.Status.ObservedGeneration = mi.Generation
	if !equality.Semantic.DeepEqual(before.Status, mi.Status) {
		err = errors.Join(err, r.Status().Patch(ctx, mi, client.MergeFrom(before)))
	}
	return result, err
}

func (r *MachineImageReconciler) reconcile(ctx context.Context, mi *imprintv1.MachineImage) (ctrl.Result, error) {
	// A published image is final, even if this version of Imprint would build it differently.
	if mi.Status.Image != "" {
		setReady(mi, metav1.ConditionTrue, imprintv1.ReadyReasonImageAvailable, "The image is published")
		return ctrl.Result{}, r.releaseJob(ctx, mi, mi.Status.BuildJob)
	}

	b, err := r.Build.For(mi.Spec)
	if err != nil {
		setReady(mi, metav1.ConditionFalse, imprintv1.ReadyReasonInvalidSpec, err.Error())
		return ctrl.Result{}, nil
	}
	if previous := mi.Status.BuildJob; previous != b.Name {
		// Imprint was upgraded during the build: its result would no longer match the hash.
		if err := r.releaseJob(ctx, mi, previous); err != nil {
			return ctrl.Result{}, err
		}
		mi.Status.Hash, mi.Status.BuildJob = b.Hash, b.Name
		// Record the name before creating the Job, so that deletion always finds it.
		if err := r.Status().Update(ctx, mi); err != nil {
			return ctrl.Result{}, err
		}
	}

	auth, dockerConfig, err := r.credentials(ctx, mi, b)
	if err != nil {
		if _, ok := errors.AsType[*credentialsError](err); !ok {
			return ctrl.Result{}, err
		}
		setReady(mi, metav1.ConditionFalse, imprintv1.ReadyReasonInvalidCredentials, err.Error())
		return ctrl.Result{RequeueAfter: retryInterval}, nil
	}

	registryCtx, cancel := context.WithTimeout(ctx, registryTimeout)
	defer cancel()
	digest, err := registry.Digest(registryCtx, b.Tag, auth)
	if err != nil {
		log.FromContext(ctx).Error(err, "Failed to query the registry", "tag", b.Tag.Name())
		setReady(mi, metav1.ConditionFalse, imprintv1.ReadyReasonRegistryError,
			fmt.Sprintf("Could not query %s; see the controller logs", b.Tag.Name()))
		return ctrl.Result{RequeueAfter: retryInterval}, nil
	}
	if digest != "" {
		mi.Status.Image = b.Tag.Digest(digest).Name()
		setReady(mi, metav1.ConditionTrue, imprintv1.ReadyReasonImageAvailable, "The image is published")
		// The status update triggers another reconcile, which releases the Job.
		return ctrl.Result{}, nil
	}

	job, err := r.ensureJob(ctx, mi, b, dockerConfig)
	if err != nil {
		return ctrl.Result{}, err
	}
	return r.reportJob(mi, job), nil
}

// ensureJob creates the build Job, or adopts the one another MachineImage started for the same build.
func (r *MachineImageReconciler) ensureJob(ctx context.Context, mi *imprintv1.MachineImage, b *build.Build,
	dockerConfig []byte) (*batchv1.Job, error) {
	job := &batchv1.Job{}
	err := r.Get(ctx, types.NamespacedName{Namespace: r.Build.Namespace, Name: b.Name}, job)
	if apierrors.IsNotFound(err) {
		job = r.Build.Job(b, mi)
		// AlreadyExists means the cache is stale; the retry finds the Job.
		if err := r.Create(ctx, job); err != nil {
			return nil, fmt.Errorf("creating the build Job: %w", err)
		}
		log.FromContext(ctx).Info("Started build", "job", b.Name, "tag", b.Tag.Name())
	} else if err != nil {
		return nil, err
	}

	// Only the MachineImage that created the Job provides its credentials.
	if dockerConfig == nil || job.Annotations[build.OwnerAnnotation] != string(mi.UID) || jobFinished(job) != "" {
		return job, nil
	}
	secret := build.Secret(job, dockerConfig)
	desired := secret.DeepCopy()
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, secret, func() error {
		secret.Data, secret.OwnerReferences = desired.Data, desired.OwnerReferences
		return nil
	}); err != nil {
		return nil, fmt.Errorf("copying the registry credentials: %w", err)
	}
	return job, nil
}

func (r *MachineImageReconciler) reportJob(mi *imprintv1.MachineImage, job *batchv1.Job) ctrl.Result {
	where := fmt.Sprintf("Job %s/%s", job.Namespace, job.Name)
	attempts := max(r.Build.MaxAttempts, 1)
	switch finished := jobFinished(job); {
	case finished == batchv1.JobFailed:
		setReady(mi, metav1.ConditionFalse, imprintv1.ReadyReasonBuildFailed, fmt.Sprintf(
			"The build failed %d time(s) and will not be retried; see the logs of %s, and delete it to try again",
			job.Status.Failed, where))
	case finished == batchv1.JobComplete:
		setReady(mi, metav1.ConditionFalse, imprintv1.ReadyReasonImageNotFound,
			fmt.Sprintf("%s finished but the image is not in the registry; delete it to build again", where))
		return ctrl.Result{RequeueAfter: retryInterval}
	case job.Status.Failed > 0:
		setReady(mi, metav1.ConditionFalse, imprintv1.ReadyReasonBuildRetrying, fmt.Sprintf(
			"%d of %d attempts failed; see the logs of %s", job.Status.Failed, attempts, where))
	default:
		setReady(mi, metav1.ConditionFalse, imprintv1.ReadyReasonBuilding, "Building in "+where)
	}
	return ctrl.Result{}
}

// releaseJob deletes a Job, and with it its pods and credentials, unless another MachineImage is
// waiting for it.
func (r *MachineImageReconciler) releaseJob(ctx context.Context, mi *imprintv1.MachineImage, jobName string) error {
	if jobName == "" {
		return nil
	}
	list := &imprintv1.MachineImageList{}
	if err := r.List(ctx, list); err != nil {
		return err
	}
	for _, other := range list.Items {
		if other.UID != mi.UID && other.DeletionTimestamp.IsZero() &&
			other.Status.BuildJob == jobName && other.Status.Image == "" {
			return nil
		}
	}
	job := &batchv1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: r.Build.Namespace, Name: jobName}, job); err != nil {
		return client.IgnoreNotFound(err)
	}
	return client.IgnoreNotFound(r.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground)))
}

// credentialsError is a problem with the credentials that only the user can fix.
type credentialsError struct{ msg string }

func (e *credentialsError) Error() string { return e.msg }

func (r *MachineImageReconciler) credentials(ctx context.Context, mi *imprintv1.MachineImage,
	b *build.Build) (authn.Authenticator, []byte, error) {
	ref := mi.Spec.Platform.KubeVirt.CredentialsSecretRef
	if ref == nil {
		return authn.Anonymous, nil, nil
	}
	secret := &corev1.Secret{}
	err := r.Get(ctx, types.NamespacedName{Namespace: mi.Namespace, Name: ref.Name}, secret)
	if apierrors.IsNotFound(err) {
		return nil, nil, &credentialsError{fmt.Sprintf("Secret %s does not exist", ref.Name)}
	} else if err != nil {
		return nil, nil, err
	}
	if secret.Type != corev1.SecretTypeDockerConfigJson {
		return nil, nil, &credentialsError{fmt.Sprintf("Secret %s is not of type %s", ref.Name,
			corev1.SecretTypeDockerConfigJson)}
	}
	dockerConfig := secret.Data[corev1.DockerConfigJsonKey]
	auth, err := registry.Authenticator(dockerConfig, b.Tag.Registry)
	if err != nil {
		return nil, nil, &credentialsError{fmt.Sprintf("Secret %s: %s", ref.Name, err)}
	}
	return auth, dockerConfig, nil
}

func setReady(mi *imprintv1.MachineImage, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&mi.Status.Conditions, metav1.Condition{
		Type:               imprintv1.ReadyCondition,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: mi.Generation,
	})
}

// jobFinished returns JobComplete, JobFailed or "".
func jobFinished(job *batchv1.Job) batchv1.JobConditionType {
	for _, c := range job.Status.Conditions {
		if c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) {
			return c.Type
		}
	}
	return ""
}

// machineImagesForJob returns every MachineImage waiting for a Job.
func (r *MachineImageReconciler) machineImagesForJob(ctx context.Context, job client.Object) []reconcile.Request {
	list := &imprintv1.MachineImageList{}
	if err := r.List(ctx, list); err != nil {
		log.FromContext(ctx).Error(err, "Failed to list MachineImages")
		return nil
	}
	var requests []reconcile.Request
	for _, mi := range list.Items {
		if mi.Status.BuildJob == job.GetName() {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&mi)})
		}
	}
	return requests
}

// SetupWithManager registers the controller. The manager must cache Jobs of the build namespace only.
func (r *MachineImageReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&imprintv1.MachineImage{}).
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(r.machineImagesForJob)).
		Named("machineimage").
		Complete(r)
}
