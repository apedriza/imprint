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

package controller

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	containername "github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
	"github.com/apedriza/imprint/internal/build"
)

const (
	buildNamespace = "imprint-builds"
	dockerPassword = "s3cret"
)

var (
	ctx          = context.Background()
	k8s          client.Client
	registryHost string
	// registryDown makes every registry request fail.
	registryDown atomic.Bool
	testBuild    build.Config
	nsCounter    atomic.Int32
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctrl.SetLogger(zap.New(zap.WriteTo(io.Discard)))
	must(imprintv1.AddToScheme(scheme.Scheme))

	handler := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if registryDown.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	registryHost = strings.TrimPrefix(server.URL, "http://")

	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	cfg, err := env.Start()
	must(err)
	defer func() { _ = env.Stop() }()
	k8s, err = client.New(cfg, client.Options{Scheme: scheme.Scheme})
	must(err)
	must(k8s.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: buildNamespace}}))

	testBuild = build.Config{
		Namespace:          buildNamespace,
		BuilderImage:       "builder:test",
		RecipeHash:         "recipe",
		DefaultBootcImage:  "base@sha256:1",
		InsecureRegistries: []string{registryHost},
		MaxAttempts:        3,
	}
	// Same cache settings as cmd/main.go.
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme.Scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
		Cache: cache.Options{ByObject: map[client.Object]cache.ByObject{
			&batchv1.Job{}: {Namespaces: map[string]cache.Config{buildNamespace: {}}},
		}},
		Client: client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}}}},
	})
	must(err)
	must((&MachineImageReconciler{Client: mgr.GetClient(), Build: testBuild}).SetupWithManager(mgr))
	mgrCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { must(mgr.Start(mgrCtx)) }()

	return m.Run()
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

const testVersion = "v1.36.8"

// newImage returns a MachineImage in its own namespace, pushing to its own repository.
func newImage(t *testing.T) *imprintv1.MachineImage {
	t.Helper()
	ns := fmt.Sprintf("test-%d", nsCounter.Add(1))
	must(k8s.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	return &imprintv1.MachineImage{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "image"},
		Spec: imprintv1.MachineImageSpec{
			KubernetesVersion: testVersion,
			Platform: imprintv1.Platform{KubeVirt: &imprintv1.KubeVirtPlatform{
				Repository: registryHost + "/" + ns,
			}},
		},
	}
}

func create(t *testing.T, obj client.Object) {
	t.Helper()
	if err := k8s.Create(ctx, obj); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, check func() error) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if err = check(); err == nil {
			return
		}
	}
	t.Fatalf("timed out waiting for %s: %v", what, err)
}

func waitReason(t *testing.T, mi *imprintv1.MachineImage, reason string) *metav1.Condition {
	t.Helper()
	var ready *metav1.Condition
	eventually(t, "reason "+reason, func() error {
		if err := k8s.Get(ctx, client.ObjectKeyFromObject(mi), mi); err != nil {
			return err
		}
		ready = meta.FindStatusCondition(mi.Status.Conditions, imprintv1.ReadyCondition)
		if ready == nil || ready.Reason != reason || mi.Status.ObservedGeneration != mi.Generation {
			return fmt.Errorf("status is %+v", mi.Status)
		}
		return nil
	})
	if want := reason == imprintv1.ReadyReasonImageAvailable; (ready.Status == metav1.ConditionTrue) != want {
		t.Fatalf("Ready is %s with reason %s", ready.Status, reason)
	}
	return ready
}

func getJob(mi *imprintv1.MachineImage) (*batchv1.Job, error) {
	job := &batchv1.Job{}
	return job, k8s.Get(ctx, types.NamespacedName{Namespace: buildNamespace, Name: mi.Status.BuildJob}, job)
}

func waitJob(t *testing.T, mi *imprintv1.MachineImage) *batchv1.Job {
	t.Helper()
	waitReason(t, mi, imprintv1.ReadyReasonBuilding)
	job, err := getJob(mi)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

// waitJobGone treats a Job marked for deletion as gone: envtest has no garbage collector to finish it.
func waitJobGone(t *testing.T, mi *imprintv1.MachineImage) {
	t.Helper()
	eventually(t, "the Job to be deleted", func() error {
		job, err := getJob(mi)
		if apierrors.IsNotFound(err) || (err == nil && !job.DeletionTimestamp.IsZero()) {
			return nil
		}
		return fmt.Errorf("Job still exists (%w)", err)
	})
}

func tagOf(t *testing.T, b *build.Build) containername.Tag {
	t.Helper()
	tag, err := containername.NewTag(b.Destination.Name(), containername.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	return tag
}

func push(t *testing.T, mi *imprintv1.MachineImage) string {
	t.Helper()
	b, err := testBuild.For(mi.Spec)
	if err != nil {
		t.Fatal(err)
	}
	image, err := random.Image(16, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(tagOf(t, b), image); err != nil {
		t.Fatal(err)
	}
	digest, _ := image.Digest()
	return mi.Spec.Platform.KubeVirt.Repository + "@" + digest.String()
}

func failJob(t *testing.T, job *batchv1.Job, failed int32, final bool) {
	t.Helper()
	now := metav1.Now()
	job.Status.StartTime, job.Status.Failed = &now, failed
	if final {
		for _, c := range []batchv1.JobConditionType{batchv1.JobFailureTarget, batchv1.JobFailed} {
			job.Status.Conditions = append(job.Status.Conditions, batchv1.JobCondition{
				Type: c, Status: corev1.ConditionTrue, Reason: batchv1.JobReasonBackoffLimitExceeded,
			})
		}
	}
	if err := k8s.Status().Update(ctx, job); err != nil {
		t.Fatal(err)
	}
}

func TestBuildAndPublish(t *testing.T) {
	mi := newImage(t)
	create(t, mi)
	job := waitJob(t, mi)
	if mi.Spec.Architecture != "amd64" || mi.Spec.Distribution != imprintv1.DistributionUpstream || mi.Spec.OS != nil {
		t.Errorf("unexpected defaults: %+v", mi.Spec)
	}

	want := push(t, mi)
	now := metav1.Now()
	job.Status = batchv1.JobStatus{StartTime: &now, CompletionTime: &now, Succeeded: 1, Conditions: []batchv1.JobCondition{
		{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue},
		{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
	}}
	if err := k8s.Status().Update(ctx, job); err != nil {
		t.Fatal(err)
	}
	waitReason(t, mi, imprintv1.ReadyReasonImageAvailable)
	if mi.Status.Image != want || mi.Status.Hash == "" {
		t.Errorf("image = %s, want %s; hash = %q", mi.Status.Image, want, mi.Status.Hash)
	}
	waitJobGone(t, mi)
}

func TestReusesPublishedImage(t *testing.T) {
	mi := newImage(t)
	// Apply the API defaults, which are part of the hash.
	mi.Spec.Architecture = "amd64"
	want := push(t, mi)
	create(t, mi)
	waitReason(t, mi, imprintv1.ReadyReasonImageAvailable)
	if mi.Status.Image != want {
		t.Errorf("image = %s, want %s", mi.Status.Image, want)
	}
	if _, err := getJob(mi); !apierrors.IsNotFound(err) {
		t.Errorf("a Job was created for an image that already exists (%v)", err)
	}
}

func TestPublishedImageSurvivesUpgrade(t *testing.T) {
	mi := newImage(t)
	create(t, mi)
	waitJob(t, mi)
	push(t, mi)
	// Wake the controller up.
	mi.Annotations = map[string]string{"touch": "1"}
	if err := k8s.Update(ctx, mi); err != nil {
		t.Fatal(err)
	}
	waitReason(t, mi, imprintv1.ReadyReasonImageAvailable)
	image, hash := mi.Status.Image, mi.Status.Hash

	upgraded := testBuild
	upgraded.RecipeHash = "new recipe"
	r := &MachineImageReconciler{Client: k8s, Build: upgraded}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(mi)}); err != nil {
		t.Fatal(err)
	}
	if err := k8s.Get(ctx, client.ObjectKeyFromObject(mi), mi); err != nil {
		t.Fatal(err)
	}
	if mi.Status.Image != image || mi.Status.Hash != hash {
		t.Errorf("a new recipe changed the published image: %+v", mi.Status)
	}
}

func TestFailedBuild(t *testing.T) {
	mi := newImage(t)
	create(t, mi)
	job := waitJob(t, mi)

	failJob(t, job, 1, false)
	if c := waitReason(t, mi, imprintv1.ReadyReasonBuildRetrying); !strings.Contains(c.Message, "1 of 3") {
		t.Errorf("unexpected message %q", c.Message)
	}
	failJob(t, job, 3, true)
	if c := waitReason(t, mi, imprintv1.ReadyReasonBuildFailed); !strings.Contains(c.Message, job.Name) {
		t.Errorf("the message does not say where the logs are: %q", c.Message)
	}

	// The limit holds: the failed Job stays until someone deletes it.
	time.Sleep(500 * time.Millisecond)
	if current, err := getJob(mi); err != nil || current.UID != job.UID {
		t.Fatalf("the failed Job was replaced (%v)", err)
	}
	if err := k8s.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil {
		t.Fatal(err)
	}
	if retry := waitJob(t, mi); retry.UID == job.UID {
		t.Error("deleting the failed Job did not start a new build")
	}
}

func TestSharedBuild(t *testing.T) {
	first := newImage(t)
	create(t, first)
	job := waitJob(t, first)
	second := newImage(t)
	second.Spec.Platform = first.Spec.Platform
	create(t, second)
	if shared := waitJob(t, second); shared.UID != job.UID {
		t.Fatal("the same image is being built twice")
	}

	if err := k8s.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}
	waitGone(t, first)
	// Compare the UID: a deleted Job would be created again, losing the progress of the build.
	if current, err := getJob(second); err != nil || current.UID != job.UID || !current.DeletionTimestamp.IsZero() {
		t.Fatalf("the Job was deleted while another MachineImage needs it (%v)", err)
	}
	if err := k8s.Delete(ctx, second); err != nil {
		t.Fatal(err)
	}
	waitGone(t, second)
	waitJobGone(t, second)
}

func waitGone(t *testing.T, mi *imprintv1.MachineImage) {
	t.Helper()
	eventually(t, "the MachineImage to be deleted", func() error {
		err := k8s.Get(ctx, client.ObjectKeyFromObject(mi), &imprintv1.MachineImage{})
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("still exists (%w)", err)
	})
}

func TestDeleteKeepsPublishedImage(t *testing.T) {
	mi := newImage(t)
	create(t, mi)
	waitJob(t, mi)
	push(t, mi)
	if err := k8s.Delete(ctx, mi); err != nil {
		t.Fatal(err)
	}
	waitGone(t, mi)
	b, err := testBuild.For(mi.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Head(tagOf(t, b)); err != nil {
		t.Errorf("the image is no longer in the registry: %v", err)
	}
}

func TestCredentials(t *testing.T) {
	mi := newImage(t)
	mi.Spec.Platform.KubeVirt.CredentialsSecretRef = &imprintv1.SecretReference{Name: "creds"}
	create(t, mi)
	if c := waitReason(t, mi, imprintv1.ReadyReasonInvalidCredentials); !strings.Contains(c.Message, "creds") {
		t.Errorf("unexpected message %q", c.Message)
	}

	config := fmt.Sprintf(`{"auths":{%q:{"username":"u","password":%q}}}`, registryHost, dockerPassword)
	create(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: mi.Namespace, Name: "creds"},
		Type:       corev1.SecretTypeDockerConfigJson,
		StringData: map[string]string{corev1.DockerConfigJsonKey: config},
	})
	mi.Annotations = map[string]string{"touch": "1"}
	if err := k8s.Update(ctx, mi); err != nil {
		t.Fatal(err)
	}
	job := waitJob(t, mi)
	if strings.Contains(job.String(), dockerPassword) || strings.Contains(fmt.Sprint(mi.Status), dockerPassword) {
		t.Error("the credentials leaked into the Job or the status")
	}
	copied := &corev1.Secret{}
	eventually(t, "the copied Secret", func() error {
		return k8s.Get(ctx, client.ObjectKeyFromObject(job), copied)
	})
	if string(copied.Data[corev1.DockerConfigJsonKey]) != config {
		t.Error("the copy has other credentials")
	}
	if len(copied.OwnerReferences) != 1 || copied.OwnerReferences[0].UID != job.UID {
		t.Error("the copy would outlive the Job")
	}
}

func TestRegistryError(t *testing.T) {
	registryDown.Store(true)
	defer registryDown.Store(false)
	mi := newImage(t)
	create(t, mi)
	waitReason(t, mi, imprintv1.ReadyReasonRegistryError)
	if _, err := getJob(mi); !apierrors.IsNotFound(err) {
		t.Errorf("a build started without knowing whether the image exists (%v)", err)
	}
}

func TestInvalidRepository(t *testing.T) {
	mi := newImage(t)
	mi.Spec.Platform.KubeVirt.Repository += ":tag"
	create(t, mi)
	waitReason(t, mi, imprintv1.ReadyReasonInvalidSpec)
}

func TestOperatingSystemNotAllowed(t *testing.T) {
	mi := newImage(t)
	mi.Spec.OS = bootcOS("example.com/os")
	create(t, mi)
	if c := waitReason(t, mi, imprintv1.ReadyReasonInvalidSpec); !strings.Contains(c.Message, "--allowed-os-sources") {
		t.Errorf("unexpected message %q", c.Message)
	}
}

func bootcOS(repository string) *imprintv1.OperatingSystem {
	return &imprintv1.OperatingSystem{Bootc: &imprintv1.BootcImage{
		Image: repository + "@sha256:" + strings.Repeat("a", 64),
	}}
}

func TestValidation(t *testing.T) {
	mi := newImage(t)
	create(t, mi)
	waitJob(t, mi)
	for name, change := range map[string]func(*imprintv1.MachineImageSpec){
		"kubernetesVersion": func(s *imprintv1.MachineImageSpec) { s.KubernetesVersion = "v1.36.9" },
		"distribution":      func(s *imprintv1.MachineImageSpec) { s.Distribution = imprintv1.DistributionK0s },
		"architecture":      func(s *imprintv1.MachineImageSpec) { s.Architecture = "arm64" },
		"os":                func(s *imprintv1.MachineImageSpec) { s.OS = bootcOS("example.com/os") },
		"repository":        func(s *imprintv1.MachineImageSpec) { s.Platform.KubeVirt.Repository = "example.com/other" },
	} {
		changed := mi.DeepCopy()
		change(&changed.Spec)
		if err := k8s.Update(ctx, changed); !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), name+" is immutable") {
			t.Errorf("%s: got %v, want an immutability error", name, err)
		}
	}
	mi.Spec.Platform.KubeVirt.CredentialsSecretRef = &imprintv1.SecretReference{Name: "rotated"}
	if err := k8s.Update(ctx, mi); err != nil {
		t.Errorf("the credentials must be mutable: %v", err)
	}

	withOS := newImage(t)
	withOS.Spec.OS = bootcOS("example.com/os")
	create(t, withOS)
	for name, system := range map[string]*imprintv1.OperatingSystem{"removed": nil, "changed": bootcOS("example.com/other")} {
		eventually(t, "the os to be immutable", func() error {
			if err := k8s.Get(ctx, client.ObjectKeyFromObject(withOS), withOS); err != nil {
				return err
			}
			changed := withOS.DeepCopy()
			changed.Spec.OS = system
			if err := k8s.Update(ctx, changed); !strings.Contains(fmt.Sprint(err), "os is immutable") {
				return fmt.Errorf("%s: got %w", name, err)
			}
			return nil
		})
	}

	checksum := strings.Repeat("a", 64)
	for name, change := range map[string]func(*imprintv1.MachineImageSpec){
		"no platform": func(s *imprintv1.MachineImageSpec) { s.Platform.KubeVirt = nil },
		"empty os":    func(s *imprintv1.MachineImageSpec) { s.OS = &imprintv1.OperatingSystem{} },
		"two systems": func(s *imprintv1.MachineImageSpec) {
			s.OS = bootcOS("example.com/os")
			s.OS.CloudImage = &imprintv1.CloudImage{URL: "https://example.com/os.img", SHA256: checksum}
		},
		"bootc image by tag": func(s *imprintv1.MachineImageSpec) {
			s.OS = &imprintv1.OperatingSystem{Bootc: &imprintv1.BootcImage{Image: "example.com/os:latest"}}
		},
		"cloud image without checksum": func(s *imprintv1.MachineImageSpec) {
			s.OS = &imprintv1.OperatingSystem{CloudImage: &imprintv1.CloudImage{URL: "https://example.com/os.img"}}
		},
		"cloud image from a file": func(s *imprintv1.MachineImageSpec) {
			s.OS = &imprintv1.OperatingSystem{CloudImage: &imprintv1.CloudImage{URL: "file:///etc/passwd", SHA256: checksum}}
		},
	} {
		invalid := newImage(t)
		change(&invalid.Spec)
		if err := k8s.Create(ctx, invalid); !apierrors.IsInvalid(err) {
			t.Errorf("%s: got %v, want a validation error", name, err)
		}
	}

	for _, version := range []string{"1.36.8", "v1.36", "v1.36.8; rm -rf /", ""} {
		invalid := newImage(t)
		invalid.Spec.KubernetesVersion = version
		if err := k8s.Create(ctx, invalid); !apierrors.IsInvalid(err) {
			t.Errorf("version %q: got %v, want a validation error", version, err)
		}
	}

	for _, tc := range []struct {
		distribution imprintv1.Distribution
		version      string
		valid        bool
	}{
		{"", testVersion, true},
		{imprintv1.DistributionK0s, "v1.36.8+k0s.0", true},
		{imprintv1.DistributionK0s, testVersion, false},
		{"", "v1.36.8+k0s.0", false},
		{"other", testVersion, false},
	} {
		mi := newImage(t)
		mi.Spec.Distribution, mi.Spec.KubernetesVersion = tc.distribution, tc.version
		if err := k8s.Create(ctx, mi); (err == nil) != tc.valid || (err != nil && !apierrors.IsInvalid(err)) {
			t.Errorf("distribution %q with version %s: got %v, want valid = %t", tc.distribution, tc.version, err, tc.valid)
		}
	}
}
