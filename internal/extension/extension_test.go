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

package extension

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	runtimehooksv1 "sigs.k8s.io/cluster-api/api/runtime/hooks/v1alpha1"
	"sigs.k8s.io/cluster-api/utils/runtimesdk/server"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
)

const (
	namespace = "team-a"
	oldImage  = "registry.example.com/node@sha256:old"
	newImage  = "registry.example.com/node@sha256:new"
	oldVer    = "v1.35.12"
	newVer    = "v1.36.8"
	class     = "imprint"
	arch      = "arm64"
)

var settings = map[string]string{
	SettingRepository:        "registry.example.com/node",
	SettingArchitecture:      arch,
	SettingCredentialsSecret: "push",
}

func clusterClass(name, extension string, patchSettings map[string]string) *clusterv1.ClusterClass {
	return &clusterv1.ClusterClass{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: clusterv1.ClusterClassSpec{Patches: []clusterv1.ClusterClassPatch{
			{Name: "inline"},
			{Name: "external", External: &clusterv1.ExternalPatchDefinition{
				GeneratePatchesExtension: extension, Settings: patchSettings,
			}},
		}},
	}
}

func cluster(className, version string) clusterv1.Cluster {
	return clusterv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "demo"},
		Spec: clusterv1.ClusterSpec{Topology: clusterv1.Topology{
			ClassRef: clusterv1.ClusterClassRef{Name: className}, Version: version,
		}},
	}
}

func published(t *testing.T, version, image string) *imprintv1.MachineImage {
	t.Helper()
	m, err := newMachineImage(namespace, version, settings)
	if err != nil {
		t.Fatal(err)
	}
	m.Status.Image = image
	return m
}

func newHandler(t *testing.T, funcs interceptor.Funcs, objects ...client.Object) *Handler {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := errors.Join(imprintv1.AddToScheme(scheme), clusterv1.AddToScheme(scheme)); err != nil {
		t.Fatal(err)
	}
	objects = append(objects, clusterClass(class, GeneratePatchesHandler+".imprint", nil))
	return &Handler{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
		WithInterceptorFuncs(funcs).Build()}
}

func machineImages(t *testing.T, h *Handler) []imprintv1.MachineImage {
	t.Helper()
	list := &imprintv1.MachineImageList{}
	if err := h.Client.List(t.Context(), list); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func TestBeforeClusterCreate(t *testing.T) {
	h := newHandler(t, interceptor.Funcs{})
	call := func() *runtimehooksv1.BeforeClusterCreateResponse {
		resp := &runtimehooksv1.BeforeClusterCreateResponse{}
		h.BeforeClusterCreate(t.Context(), &runtimehooksv1.BeforeClusterCreateRequest{
			CommonRequest: runtimehooksv1.CommonRequest{Settings: settings}, Cluster: cluster(class, oldVer),
		}, resp)
		return resp
	}

	first := call()
	if first.Status != runtimehooksv1.ResponseStatusSuccess || first.RetryAfterSeconds == 0 {
		t.Fatalf("must block while the image is built: %+v", first)
	}
	images := machineImages(t, h)
	if len(images) != 1 {
		t.Fatalf("got %d MachineImages, want 1", len(images))
	}
	image := images[0]
	if image.Namespace != namespace || image.Spec.KubernetesVersion != oldVer || image.Spec.Architecture != arch ||
		image.Spec.Platform.KubeVirt.Repository != settings[SettingRepository] ||
		image.Spec.Platform.KubeVirt.CredentialsSecretRef.Name != "push" || image.Spec.OS != nil {
		t.Fatalf("unexpected MachineImage: %+v", image)
	}

	if second := call(); second.Message != first.Message || second.RetryAfterSeconds == 0 {
		t.Fatalf("the answer changed without any change: %q, then %q", first.Message, second.Message)
	}

	image.Status.Conditions = []metav1.Condition{{
		Type: imprintv1.ReadyCondition, Status: metav1.ConditionFalse, Reason: imprintv1.ReadyReasonBuildFailed,
	}}
	if err := h.Client.Update(t.Context(), &image); err != nil {
		t.Fatal(err)
	}
	if resp := call(); resp.RetryAfterSeconds == 0 || !strings.Contains(resp.Message, imprintv1.ReadyReasonBuildFailed) {
		t.Fatalf("a failed build must block and say so: %+v", resp)
	}

	image.Status.Image = oldImage
	if err := h.Client.Update(t.Context(), &image); err != nil {
		t.Fatal(err)
	}
	if resp := call(); resp.Status != runtimehooksv1.ResponseStatusSuccess || resp.RetryAfterSeconds != 0 {
		t.Fatalf("must not block once the image is published: %+v", resp)
	}
}

func TestBeforeClusterUpgradeCoversEveryStep(t *testing.T) {
	h := newHandler(t, interceptor.Funcs{}, published(t, "v1.34.5", oldImage))
	resp := &runtimehooksv1.BeforeClusterUpgradeResponse{}
	h.BeforeClusterUpgrade(t.Context(), &runtimehooksv1.BeforeClusterUpgradeRequest{
		CommonRequest:         runtimehooksv1.CommonRequest{Settings: settings},
		Cluster:               cluster(class, newVer),
		FromKubernetesVersion: "v1.34.5", ToKubernetesVersion: newVer,
		ControlPlaneUpgrades: []runtimehooksv1.UpgradeStepInfo{{Version: oldVer}, {Version: newVer}},
		WorkersUpgrades:      []runtimehooksv1.UpgradeStepInfo{{Version: newVer}},
	}, resp)
	if resp.Status != runtimehooksv1.ResponseStatusSuccess || resp.RetryAfterSeconds == 0 {
		t.Fatalf("must block: %+v", resp)
	}
	images := machineImages(t, h)
	versions := make([]string, 0, len(images))
	for _, image := range images {
		versions = append(versions, image.Spec.KubernetesVersion)
	}
	slices.Sort(versions)
	if want := []string{"v1.34.5", oldVer, newVer}; !slices.Equal(versions, want) {
		t.Fatalf("got MachineImages for %v, want %v", versions, want)
	}
}

func TestLifecycleHooksIgnoreOtherClusterClasses(t *testing.T) {
	h := newHandler(t, interceptor.Funcs{}, clusterClass("other", GeneratePatchesHandler+".someone-else", nil))
	resp := &runtimehooksv1.BeforeClusterCreateResponse{}
	h.BeforeClusterCreate(t.Context(), &runtimehooksv1.BeforeClusterCreateRequest{Cluster: cluster("other", oldVer)}, resp)
	if resp.Status != runtimehooksv1.ResponseStatusSuccess || resp.RetryAfterSeconds != 0 {
		t.Fatalf("must not block a Cluster that does not use Imprint: %+v", resp)
	}
	if images := machineImages(t, h); len(images) != 0 {
		t.Fatalf("created %d MachineImages", len(images))
	}
}

// Cluster API merges the settings of the patch only for GeneratePatches. All hooks must agree on the name.
func TestClusterClassSettingsTakePrecedence(t *testing.T) {
	override := map[string]string{SettingRepository: "registry.example.com/other"}
	h := newHandler(t, interceptor.Funcs{}, clusterClass("custom", GeneratePatchesHandler+".imprint", override))
	h.BeforeClusterCreate(t.Context(), &runtimehooksv1.BeforeClusterCreateRequest{
		CommonRequest: runtimehooksv1.CommonRequest{Settings: settings}, Cluster: cluster("custom", oldVer),
	}, &runtimehooksv1.BeforeClusterCreateResponse{})

	want, err := newMachineImage(namespace, oldVer, map[string]string{
		SettingRepository: "registry.example.com/other", SettingArchitecture: arch,
	})
	if err != nil {
		t.Fatal(err)
	}
	if images := machineImages(t, h); len(images) != 1 || images[0].Name != want.Name {
		t.Fatalf("got %+v, want only %s", images, want.Name)
	}
	if settings[SettingRepository] != "registry.example.com/node" {
		t.Fatal("the settings of the request were modified")
	}
}

func TestLifecycleHookErrors(t *testing.T) {
	invalid := apierrors.NewInvalid(imprintv1.SchemeGroupVersion.WithKind("MachineImage").GroupKind(), "x", nil)
	for name, tc := range map[string]struct {
		class     string
		settings  map[string]string
		createErr error
		message   string
	}{
		"no repository":     {class: class, message: `"repository" setting is required`},
		"no ClusterClass":   {class: "missing", settings: settings, message: "failed to get the ClusterClass"},
		"rejected spec":     {class: class, settings: settings, createErr: invalid, message: "is invalid"},
		"API server errors": {class: class, settings: settings, createErr: errors.New("request 1234 failed"), message: "failed to get or create"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandler(t, interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				return tc.createErr
			}})
			resp := &runtimehooksv1.BeforeClusterCreateResponse{}
			h.BeforeClusterCreate(t.Context(), &runtimehooksv1.BeforeClusterCreateRequest{
				CommonRequest: runtimehooksv1.CommonRequest{Settings: tc.settings}, Cluster: cluster(tc.class, oldVer),
			}, resp)
			if resp.Status != runtimehooksv1.ResponseStatusFailure || !strings.Contains(resp.Message, tc.message) {
				t.Fatalf("got %+v, want a failure with %q", resp, tc.message)
			}
			if strings.Contains(resp.Message, "1234") {
				t.Fatalf("the message has details that can change: %q", resp.Message)
			}
		})
	}
}

func template(t *testing.T, uid, kind string, volumes []any, builtins runtimehooksv1.Builtins) runtimehooksv1.GeneratePatchesRequestItem {
	t.Helper()
	nest := func(value any, keys ...string) any {
		for _, key := range slices.Backward(keys) {
			value = map[string]any{key: value}
		}
		return value
	}
	object := map[string]any{
		"apiVersion": "infrastructure.cluster.x-k8s.io/v1alpha1", "kind": kind,
		"spec": nest(volumes, "template", "spec", "virtualMachineTemplate", "spec", "template", "spec", "volumes"),
	}
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	variable, err := json.Marshal(builtins)
	if err != nil {
		t.Fatal(err)
	}
	return runtimehooksv1.GeneratePatchesRequestItem{
		UID:             types.UID(uid),
		HolderReference: runtimehooksv1.HolderReference{Namespace: namespace, Name: "demo"},
		Object:          runtime.RawExtension{Raw: raw},
		Variables: []runtimehooksv1.Variable{{
			Name: runtimehooksv1.BuiltinsName, Value: apiextensionsv1.JSON{Raw: variable},
		}},
	}
}

func containerDisk() any {
	return map[string]any{"name": "root", "containerDisk": map[string]any{"image": "x"}}
}
func otherVolume() any { return map[string]any{"name": "data", "emptyDisk": map[string]any{}} }

func controlPlaneAt(version string) runtimehooksv1.Builtins {
	return runtimehooksv1.Builtins{ControlPlane: &runtimehooksv1.ControlPlaneBuiltins{Version: version}}
}

func workersAt(version string) runtimehooksv1.Builtins {
	return runtimehooksv1.Builtins{MachineDeployment: &runtimehooksv1.MachineDeploymentBuiltins{
		Version: version, TopologyName: "workers",
	}}
}

func TestGeneratePatchesDuringUpgrade(t *testing.T) {
	writes := func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		t.Error("GeneratePatches must not create anything")
		return nil
	}
	h := newHandler(t, interceptor.Funcs{Create: writes}, published(t, oldVer, oldImage), published(t, newVer, newImage))
	req := &runtimehooksv1.GeneratePatchesRequest{
		CommonRequest: runtimehooksv1.CommonRequest{Settings: settings},
		Items: []runtimehooksv1.GeneratePatchesRequestItem{
			template(t, "cluster", "KubevirtClusterTemplate", nil, runtimehooksv1.Builtins{}),
			template(t, "control-plane", templateKind, []any{containerDisk()}, controlPlaneAt(newVer)),
			template(t, "workers", templateKind, []any{otherVolume(), containerDisk()}, workersAt(oldVer)),
		},
	}
	resp := &runtimehooksv1.GeneratePatchesResponse{}
	h.GeneratePatches(t.Context(), req, resp)
	if resp.Status != runtimehooksv1.ResponseStatusSuccess || len(resp.Items) != 2 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	for i, want := range []struct{ uid, volume, image string }{
		{"control-plane", "0", newImage}, {"workers", "1", oldImage},
	} {
		item := resp.Items[i]
		patch := `[{"op":"add","path":"/spec/template/spec/virtualMachineTemplate/spec/template/spec/volumes/` +
			want.volume + `/containerDisk/image","value":"` + want.image + `"}]`
		if string(item.UID) != want.uid || item.PatchType != runtimehooksv1.JSONPatchType || string(item.Patch) != patch {
			t.Errorf("got patch %s for %s, want %s for %s", item.Patch, item.UID, patch, want.uid)
		}
	}
}

func TestGeneratePatchesErrors(t *testing.T) {
	ready := published(t, oldVer, oldImage)
	building := published(t, newVer, "")
	disk := []any{containerDisk()}
	for name, tc := range map[string]struct {
		volumes  []any
		builtins runtimehooksv1.Builtins
		settings map[string]string
		message  string
	}{
		"image not published":     {disk, workersAt(newVer), settings, "has no image yet"},
		"MachineImage is missing": {disk, workersAt("v1.34.5"), settings, "does not exist"},
		"no repository":           {disk, workersAt(oldVer), nil, "is required"},
		"no version":              {disk, runtimehooksv1.Builtins{}, settings, "has no Kubernetes version"},
		"no containerDisk":        {[]any{otherVolume()}, workersAt(oldVer), settings, "has no containerDisk"},
		"two containerDisks":      {[]any{containerDisk(), containerDisk()}, workersAt(oldVer), settings, "more than one"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandler(t, interceptor.Funcs{}, ready.DeepCopy(), building.DeepCopy())
			resp := &runtimehooksv1.GeneratePatchesResponse{}
			h.GeneratePatches(t.Context(), &runtimehooksv1.GeneratePatchesRequest{
				CommonRequest: runtimehooksv1.CommonRequest{Settings: tc.settings},
				Items: []runtimehooksv1.GeneratePatchesRequestItem{
					template(t, "good", templateKind, disk, controlPlaneAt(oldVer)),
					template(t, "bad", templateKind, tc.volumes, tc.builtins),
				},
			}, resp)
			if resp.Status != runtimehooksv1.ResponseStatusFailure || len(resp.Items) != 0 ||
				!strings.Contains(resp.Message, tc.message) {
				t.Fatalf("got %+v, want only a failure with %q", resp, tc.message)
			}
		})
	}
}

// The name is how existing Clusters find their images.
func TestMachineImageNameIsStable(t *testing.T) {
	image, err := newMachineImage(namespace, oldVer, settings)
	if err != nil {
		t.Fatal(err)
	}
	if want := "v1.35.12-56d4acc9"; image.Name != want {
		t.Fatalf("got %s, want %s", image.Name, want)
	}
}

func TestDistributionSetting(t *testing.T) {
	custom := map[string]string{SettingDistribution: "upstream"}
	maps.Copy(custom, settings)
	upstream, err := newMachineImage(namespace, oldVer, custom)
	if err != nil {
		t.Fatal(err)
	}
	if want := published(t, oldVer, ""); upstream.Name != want.Name || upstream.Spec.Distribution != "upstream" {
		t.Errorf("upstream must be the default: got %s, want %s", upstream.Name, want.Name)
	}

	custom[SettingDistribution] = "k0s"
	k0s, err := newMachineImage(namespace, "v1.36.8+k0s.0", custom)
	if err != nil {
		t.Fatal(err)
	}
	if want := "v1.36.8-k0s.0-5fc228a4"; k0s.Name != want || k0s.Spec.Distribution != imprintv1.DistributionK0s {
		t.Errorf("got %s with distribution %s, want %s", k0s.Name, k0s.Spec.Distribution, want)
	}
	if errs := validation.IsDNS1123Subdomain(k0s.Name); len(errs) > 0 {
		t.Errorf("invalid name: %v", errs)
	}
}

func TestOperatingSystemSettings(t *testing.T) {
	const url, checksum, image = "https://example.com/os.img", "abc", "example.com/os@sha256:abc"
	names := map[string]string{published(t, newVer, "").Name: "default"}
	for name, tc := range map[string]struct {
		bootc, url, checksum string
		message              string
	}{
		"bootc":               {bootc: image},
		"cloud image":         {url: url, checksum: checksum},
		"both":                {bootc: image, url: url, checksum: checksum, message: "exclude each other"},
		"no checksum":         {url: url, message: "need each other"},
		"checksum but no URL": {checksum: checksum, message: "need each other"},
	} {
		custom := map[string]string{
			SettingBootcImage: tc.bootc, SettingCloudImageURL: tc.url, SettingCloudImageSHA256: tc.checksum,
		}
		maps.Copy(custom, settings)
		m, err := newMachineImage(namespace, newVer, custom)
		if tc.message != "" {
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Errorf("%s: got %v, want an error with %q", name, err, tc.message)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if other, ok := names[m.Name]; ok {
			t.Errorf("%s and %s share the MachineImage", name, other)
		}
		names[m.Name] = name
		if (tc.bootc != "" && m.Spec.OS.Bootc.Image != tc.bootc) ||
			(tc.url != "" && *m.Spec.OS.CloudImage != imprintv1.CloudImage{URL: tc.url, SHA256: tc.checksum}) {
			t.Errorf("%s: unexpected os %+v", name, m.Spec.OS)
		}
	}
}

func TestRegister(t *testing.T) {
	catalog, err := NewCatalog()
	if err != nil {
		t.Fatal(err)
	}
	s, err := server.New(server.Options{Catalog: catalog, CertDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := newHandler(t, interceptor.Funcs{}).Register(s); err != nil {
		t.Fatal(err)
	}
}
