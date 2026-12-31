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

// Package extension is the Cluster API runtime extension that gives each machine of a managed topology
// the image for its Kubernetes version.
package extension

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	runtimecatalog "sigs.k8s.io/cluster-api/api/runtime/catalog"
	runtimehooksv1 "sigs.k8s.io/cluster-api/api/runtime/hooks/v1alpha1"
	"sigs.k8s.io/cluster-api/utils/runtimesdk/server"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	imprintv1 "github.com/apedriza/imprint/api/v1alpha1"
)

// Settings, in the ExtensionConfig or in the patch of a ClusterClass, which takes precedence.
const (
	// SettingRepository is the repository images are published to. Required.
	SettingRepository = "repository"
	// SettingCredentialsSecret is the name of the Secret with the push credentials, in the namespace of
	// each Cluster. It is only used when a MachineImage is created.
	SettingCredentialsSecret = "credentialsSecret"
	// SettingArchitecture is the architecture of the machines. Defaults to amd64.
	SettingArchitecture = "architecture"
	// SettingDistribution is the Kubernetes distribution of the machines. Defaults to upstream.
	SettingDistribution = "distribution"
	// SettingBootcImage is the operating system of the machines, as a bootc image by digest. Without it or a
	// cloud image, they have the default one of Imprint.
	SettingBootcImage = "bootcImage"
	// SettingCloudImageURL is the operating system of the machines, as a disk image.
	SettingCloudImageURL = "cloudImageURL"
	// SettingCloudImageSHA256 is the checksum of the disk image. Required with it.
	SettingCloudImageSHA256 = "cloudImageSHA256"
)

const (
	// GeneratePatchesHandler is the name ClusterClasses refer to, followed by the ExtensionConfig name.
	GeneratePatchesHandler = "generate-patches"

	retryAfterSeconds = 30

	templateGroup = "infrastructure.cluster.x-k8s.io"
	templateKind  = "KubevirtMachineTemplate"
	volumesPath   = "/spec/template/spec/virtualMachineTemplate/spec/template/spec/volumes"
)

// Handler implements the hooks. Messages end up in conditions, so they must not change between calls:
// unexpected errors are logged instead of returned.
type Handler struct {
	// Client must read MachineImages from a cache: GeneratePatches runs on every topology reconcile.
	Client client.Client
}

// Register adds the hooks to a runtime extension server.
func (h *Handler) Register(s *server.Server) error {
	return errors.Join(
		s.AddExtensionHandler(server.ExtensionHandler{
			Hook: runtimehooksv1.BeforeClusterCreate, Name: "before-cluster-create", HandlerFunc: h.BeforeClusterCreate,
		}),
		s.AddExtensionHandler(server.ExtensionHandler{
			Hook: runtimehooksv1.BeforeClusterUpgrade, Name: "before-cluster-upgrade", HandlerFunc: h.BeforeClusterUpgrade,
		}),
		s.AddExtensionHandler(server.ExtensionHandler{
			Hook: runtimehooksv1.GeneratePatches, Name: GeneratePatchesHandler, HandlerFunc: h.GeneratePatches,
		}),
	)
}

// NewCatalog returns the hooks known to Cluster API.
func NewCatalog() (*runtimecatalog.Catalog, error) {
	catalog := runtimecatalog.New()
	return catalog, runtimehooksv1.AddToCatalog(catalog)
}

// +kubebuilder:rbac:groups=imprint.dev,resources=machineimages,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=cluster.x-k8s.io,resources=clusterclasses,verbs=get

// BeforeClusterCreate blocks the creation of a Cluster until its image is published.
func (h *Handler) BeforeClusterCreate(ctx context.Context, req *runtimehooksv1.BeforeClusterCreateRequest,
	resp *runtimehooksv1.BeforeClusterCreateResponse) {
	h.ensureImages(ctx, &req.Cluster, req.Settings, []string{req.Cluster.Spec.Topology.Version}, resp)
}

// BeforeClusterUpgrade blocks an upgrade until the images of all its steps are published. The hook is
// not called again between steps.
func (h *Handler) BeforeClusterUpgrade(ctx context.Context, req *runtimehooksv1.BeforeClusterUpgradeRequest,
	resp *runtimehooksv1.BeforeClusterUpgradeResponse) {
	steps := slices.Concat(req.ControlPlaneUpgrades, req.WorkersUpgrades)
	versions := make([]string, 0, len(steps)+1)
	versions = append(versions, req.ToKubernetesVersion)
	for _, step := range steps {
		versions = append(versions, step.Version)
	}
	h.ensureImages(ctx, &req.Cluster, req.Settings, versions, resp)
}

func (h *Handler) ensureImages(ctx context.Context, cluster *clusterv1.Cluster, settings map[string]string,
	versions []string, resp runtimehooksv1.RetryResponseObject) {
	log := ctrl.LoggerFrom(ctx).WithValues("cluster", client.ObjectKeyFromObject(cluster))

	patch, err := h.imprintPatch(ctx, cluster)
	if err != nil {
		log.Error(err, "Failed to get the ClusterClass")
		fail(resp, "failed to get the ClusterClass")
		return
	}
	if patch == nil {
		// Lifecycle hooks are called for every ClusterClass, also for those that do not use Imprint.
		resp.SetStatus(runtimehooksv1.ResponseStatusSuccess)
		return
	}
	// Cluster API only merges the settings of the patch when it calls GeneratePatches.
	merged := map[string]string{}
	maps.Copy(merged, settings)
	maps.Copy(merged, patch.Settings)

	slices.Sort(versions)
	var pending []string
	for _, version := range slices.Compact(versions) {
		image, err := newMachineImage(cluster.Namespace, version, merged)
		if err != nil {
			fail(resp, err.Error())
			return
		}
		key := client.ObjectKeyFromObject(image)
		current := &imprintv1.MachineImage{}
		err = h.Client.Get(ctx, key, current)
		if apierrors.IsNotFound(err) {
			log.Info("Creating MachineImage", "machineImage", key)
			current = image
			err = client.IgnoreAlreadyExists(h.Client.Create(ctx, current))
		}
		if apierrors.IsInvalid(err) {
			// It only depends on the version and the settings, so it does not change between calls.
			fail(resp, err.Error())
			return
		}
		if err != nil {
			log.Error(err, "Failed to get or create the MachineImage", "machineImage", key)
			fail(resp, fmt.Sprintf("failed to get or create MachineImage %s", key))
			return
		}
		if current.Status.Image == "" {
			pending = append(pending, describe(current))
		}
	}

	resp.SetStatus(runtimehooksv1.ResponseStatusSuccess)
	if len(pending) > 0 {
		resp.SetRetryAfterSeconds(retryAfterSeconds)
		resp.SetMessage("waiting for " + strings.Join(pending, ", "))
	}
}

// imprintPatch returns the patch of the ClusterClass that uses this extension, or nil.
func (h *Handler) imprintPatch(ctx context.Context, cluster *clusterv1.Cluster) (*clusterv1.ExternalPatchDefinition, error) {
	class := &clusterv1.ClusterClass{}
	if err := h.Client.Get(ctx, cluster.GetClassKey(), class); err != nil {
		return nil, err
	}
	for _, patch := range class.Spec.Patches {
		if patch.External != nil &&
			strings.HasPrefix(patch.External.GeneratePatchesExtension, GeneratePatchesHandler+".imprint") {
			return patch.External, nil
		}
	}
	return nil, nil
}

// GeneratePatches sets the image in the KubevirtMachineTemplates. It only reads the cache: if an image
// is missing it fails instead of waiting.
func (h *Handler) GeneratePatches(ctx context.Context, req *runtimehooksv1.GeneratePatchesRequest,
	resp *runtimehooksv1.GeneratePatchesResponse) {
	for i := range req.Items {
		patch, err := h.patch(ctx, &req.Items[i], req.Settings)
		if err != nil {
			resp.Items = nil
			fail(resp, err.Error())
			return
		}
		if patch != nil {
			resp.Items = append(resp.Items, runtimehooksv1.GeneratePatchesResponseItem{
				UID: req.Items[i].UID, PatchType: runtimehooksv1.JSONPatchType, Patch: patch,
			})
		}
	}
	resp.SetStatus(runtimehooksv1.ResponseStatusSuccess)
}

// machineTemplate has the only fields of a KubevirtMachineTemplate that are needed.
type machineTemplate struct {
	metav1.TypeMeta `json:",inline"`

	Spec struct {
		Template struct {
			Spec struct {
				VirtualMachineTemplate struct {
					Spec struct {
						Template struct {
							Spec struct {
								Volumes []struct {
									ContainerDisk *struct{} `json:"containerDisk"`
								} `json:"volumes"`
							} `json:"spec"`
						} `json:"template"`
					} `json:"spec"`
				} `json:"virtualMachineTemplate"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
}

// patch returns the JSON patch for a template, or nil if it does not need one.
func (h *Handler) patch(ctx context.Context, item *runtimehooksv1.GeneratePatchesRequestItem,
	settings map[string]string) ([]byte, error) {
	kind := metav1.TypeMeta{}
	if err := json.Unmarshal(item.Object.Raw, &kind); err != nil {
		return nil, fmt.Errorf("invalid template: %w", err)
	}
	if kind.GroupVersionKind().Group != templateGroup || kind.Kind != templateKind {
		return nil, nil
	}
	template := machineTemplate{}
	if err := json.Unmarshal(item.Object.Raw, &template); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", templateKind, err)
	}

	builtins, err := builtinVariables(item.Variables)
	if err != nil {
		return nil, err
	}
	version, owner := machineVersion(builtins)
	if version == "" {
		return nil, fmt.Errorf("a %s has no Kubernetes version", templateKind)
	}

	volume := -1
	for i, v := range template.Spec.Template.Spec.VirtualMachineTemplate.Spec.Template.Spec.Volumes {
		if v.ContainerDisk == nil {
			continue
		}
		if volume >= 0 {
			return nil, fmt.Errorf("the %s of the %s has more than one containerDisk volume", templateKind, owner)
		}
		volume = i
	}
	if volume < 0 {
		return nil, fmt.Errorf("the %s of the %s has no containerDisk volume", templateKind, owner)
	}

	image, err := newMachineImage(item.HolderReference.Namespace, version, settings)
	if err != nil {
		return nil, err
	}
	key := client.ObjectKeyFromObject(image)
	if err := h.Client.Get(ctx, key, image); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("MachineImage %s, needed by the %s, does not exist", key, owner)
		}
		ctrl.LoggerFrom(ctx).Error(err, "Failed to get the MachineImage", "machineImage", key)
		return nil, fmt.Errorf("failed to get MachineImage %s", key)
	}
	if image.Status.Image == "" {
		return nil, fmt.Errorf("%s, needed by the %s, has no image yet", describe(image), owner)
	}
	return json.Marshal([]map[string]string{{
		"op":    "add",
		"path":  fmt.Sprintf("%s/%d/containerDisk/image", volumesPath, volume),
		"value": image.Status.Image,
	}})
}

func builtinVariables(variables []runtimehooksv1.Variable) (*runtimehooksv1.Builtins, error) {
	builtins := &runtimehooksv1.Builtins{}
	for _, variable := range variables {
		if variable.Name == runtimehooksv1.BuiltinsName {
			if err := json.Unmarshal(variable.Value.Raw, builtins); err != nil {
				return nil, fmt.Errorf("invalid builtin variable: %w", err)
			}
		}
	}
	return builtins, nil
}

// machineVersion returns the version of the machines a template is for, and what they belong to. During
// an upgrade it differs from the version of the Cluster.
func machineVersion(builtins *runtimehooksv1.Builtins) (version, owner string) {
	switch {
	case builtins.MachineDeployment != nil:
		return builtins.MachineDeployment.Version, "MachineDeployment " + builtins.MachineDeployment.TopologyName
	case builtins.MachinePool != nil:
		return builtins.MachinePool.Version, "MachinePool " + builtins.MachinePool.TopologyName
	case builtins.ControlPlane != nil:
		return builtins.ControlPlane.Version, "control plane"
	}
	return "", ""
}

// newMachineImage returns the MachineImage for a version. The Clusters in a namespace with the same
// settings share it. Its name does not depend on the recipe, so that upgrading Imprint does not replace
// machines.
func newMachineImage(namespace, version string, settings map[string]string) (*imprintv1.MachineImage, error) {
	repository := settings[SettingRepository]
	if repository == "" {
		return nil, fmt.Errorf("the %q setting is required", SettingRepository)
	}
	image := &imprintv1.MachineImage{Spec: imprintv1.MachineImageSpec{
		KubernetesVersion: version,
		Distribution:      imprintv1.DistributionUpstream,
		Architecture:      "amd64",
		Platform:          imprintv1.Platform{KubeVirt: &imprintv1.KubeVirtPlatform{Repository: repository}},
	}}
	if value := settings[SettingDistribution]; value != "" {
		image.Spec.Distribution = imprintv1.Distribution(value)
	}
	if value := settings[SettingArchitecture]; value != "" {
		image.Spec.Architecture = imprintv1.Architecture(value)
	}
	if value := settings[SettingCredentialsSecret]; value != "" {
		image.Spec.Platform.KubeVirt.CredentialsSecretRef = &imprintv1.SecretReference{Name: value}
	}

	// Computing the name in a different way would leave existing Clusters without their images.
	source := "centos-stream-10"
	bootc, url, checksum := settings[SettingBootcImage], settings[SettingCloudImageURL], settings[SettingCloudImageSHA256]
	switch {
	case bootc != "" && url+checksum != "":
		return nil, fmt.Errorf("the %q and %q settings exclude each other", SettingBootcImage, SettingCloudImageURL)
	case bootc != "":
		image.Spec.OS = &imprintv1.OperatingSystem{Bootc: &imprintv1.BootcImage{Image: bootc}}
		source = bootc
	case url != "" && checksum != "":
		image.Spec.OS = &imprintv1.OperatingSystem{CloudImage: &imprintv1.CloudImage{URL: url, SHA256: checksum}}
		source = checksum
	case url+checksum != "":
		return nil, fmt.Errorf("the %q and %q settings need each other", SettingCloudImageURL, SettingCloudImageSHA256)
	}
	inputs := []string{source, string(image.Spec.Architecture), "containerDisk", repository}
	if image.Spec.Distribution != imprintv1.DistributionUpstream {
		inputs = append(inputs, string(image.Spec.Distribution))
	}
	hash := sha256.Sum256([]byte(strings.Join(inputs, "\n")))
	image.Namespace = namespace
	// Names cannot have the "+" of versions such as v1.36.8+k0s.0.
	image.Name = strings.ReplaceAll(version, "+", "-") + "-" + hex.EncodeToString(hash[:])[:8]
	return image, nil
}

func describe(image *imprintv1.MachineImage) string {
	reason := imprintv1.ReadyReasonBuilding
	for _, condition := range image.Status.Conditions {
		if condition.Type == imprintv1.ReadyCondition {
			reason = condition.Reason
		}
	}
	return fmt.Sprintf("MachineImage %s (%s)", client.ObjectKeyFromObject(image), reason)
}

func fail(resp runtimehooksv1.ResponseObject, message string) {
	resp.SetStatus(runtimehooksv1.ResponseStatusFailure)
	resp.SetMessage(message)
}
