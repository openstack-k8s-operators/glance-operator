/*
Copyright 2022.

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

package v1beta1

import (
	"fmt"
	"strings"

	"github.com/google/go-cmp/cmp"
	topologyv1 "github.com/openstack-k8s-operators/infra-operator/apis/topology/v1beta1"
	"github.com/openstack-k8s-operators/lib-common/modules/common/service"
	common_webhook "github.com/openstack-k8s-operators/lib-common/modules/common/webhook"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func validateServicePortNames(
	basePath *field.Path,
	overrides map[service.Endpoint]service.RoutedOverrideSpec,
) field.ErrorList {
	return common_webhook.ValidatePortNameOverrides(
		basePath,
		overrides,
		common_webhook.DefaultServicePortNames(),
	)
}

// GlanceDefaults -
type GlanceDefaults struct {
	ContainerImageURL string
	DBPurgeAge        int
	DBPurgeSchedule   string
	CleanerSchedule   string
	PrunerSchedule    string
	APITimeout        int
}

var glanceDefaults GlanceDefaults

// log is for logging in this package.
var glancelog = logf.Log.WithName("glance-resource")

// SetupGlanceDefaults - initialize Glance spec defaults for use with either internal or external webhooks
func SetupGlanceDefaults(defaults GlanceDefaults) {
	glanceDefaults = defaults
	glancelog.Info("Glance defaults initialized", "defaults", defaults)
}

// GetGlanceDefaults -
func GetGlanceDefaults() GlanceDefaults {
	return glanceDefaults
}

// Default implements webhook.Defaulter so a webhook will be registered for the type
func (r *Glance) Default() {
	glancelog.Info("default", "name", r.Name)

	// .Spec.ContainerImage is inherited by all the GlanceAPI instances.
	// It's not supported to deploy different ContainerImages for different
	// instances.
	if len(r.Spec.ContainerImage) == 0 {
		r.Spec.ContainerImage = glanceDefaults.ContainerImageURL
	}
	r.Spec.GlanceSpecCore.Default()
}

// Check if the KeystoneEndpoint matches with a deployed glanceAPI
func (r *GlanceSpecCore) isValidKeystoneEP() bool {
	for name, api := range r.GlanceAPIs {
		// A valid keystoneEndpoint can either be applied to
		// a single API or split type, but not to an EdgeAPI
		if api.Type != APIEdge && r.KeystoneEndpoint == name {
			return true
		}
	}
	return false
}

// GetTemplateBackend -
func GetTemplateBackend() string {
	section := "[DEFAULT]"
	dummyBackend := "enabled_backends=backend1:type1 # CHANGE_ME"
	return fmt.Sprintf("%s\n%s", section, dummyBackend)
}

// Default - set defaults for this Glance spec
func (r *GlanceSpecCore) Default() {
	var rep int32 = 0

	// If no storage request has been made, do not provision PVCs
	if r.Storage.StorageRequest == "" {
		r.Storage.External = true
	}

	if r.APITimeout == 0 {
		r.APITimeout = glanceDefaults.APITimeout
	}

	if r.DBPurge.Age == 0 {
		r.DBPurge.Age = glanceDefaults.DBPurgeAge
	}

	if r.DBPurge.Schedule == "" {
		r.DBPurge.Schedule = glanceDefaults.DBPurgeSchedule
	}

	// NotificationsBus.Cluster is not defaulted - it must be explicitly set if NotificationsBus is configured
	// Migration from deprecated fields is handled by openstack-operator
	// This ensures users make a conscious choice about which cluster to use for notifications
	// When no glanceAPI(s) are specified in the top-level CR
	// we build one by default, but we set replicas=0 and we
	// build a "CustomServiceConfig" template that should be
	// customized: by doing this we force to provide the
	// required parameters
	if len(r.GlanceAPIs) == 0 {
		// keystoneEndpoint will match with the only instance
		// deployed by default
		r.KeystoneEndpoint = "default"
		r.CustomServiceConfig = GetTemplateBackend()
		r.GlanceAPIs = map[string]GlanceAPITemplate{
			"default": {
				Replicas: &rep,
			},
		}
	}

	for key, glanceAPI := range r.GlanceAPIs {
		if glanceAPI.ImageCache.CleanerScheduler == "" {
			glanceAPI.ImageCache.CleanerScheduler = glanceDefaults.CleanerSchedule
			r.GlanceAPIs[key] = glanceAPI
		}
		if glanceAPI.ImageCache.PrunerScheduler == "" {
			glanceAPI.ImageCache.PrunerScheduler = glanceDefaults.PrunerSchedule
			r.GlanceAPIs[key] = glanceAPI
		}
		// Default to the global Glance APITimeout
		if glanceAPI.APITimeout == 0 {
			glanceAPI.APITimeout = r.APITimeout
			r.GlanceAPIs[key] = glanceAPI
		}
	}
	// In the special case where the GlanceAPI list is composed by a single
	// element, we can omit the "KeystoneEndpoint" spec parameter and default
	// it to that only instance present in the main CR
	if r.KeystoneEndpoint == "" && len(r.GlanceAPIs) == 1 {
		for k := range r.GlanceAPIs {
			r.KeystoneEndpoint = k
			break
		}
	}
}

// Check if File is used as a backend for Glance
func IsFileBackend(customServiceConfig string, topLevel bool) bool {
	availableBackends := GetEnabledBackends(customServiceConfig)

	// If the iteration over the list has not produced file, we have yet another
	// possible scenario to evaluate:
	// - availableBackends is []
	// - the topLevel CR is [] or has File has backend (topLevel is true)
	if len(availableBackends) == 0 {
		return topLevel
	}

	// More than one file store can be enabled, e.g. to migrate images between
	// two NFS exports, but any other store type rules the file layout out
	for _, backend := range availableBackends {
		if _, storeType, found := strings.Cut(backend, ":"); !found || storeType != "file" {
			return false
		}
	}
	return true
}

// Check if the File is used in combination with a wrong layout
func (r *GlanceSpecCore) isInvalidBackend(glanceAPI GlanceAPITemplate, topLevel bool) (bool, string) {
	var rep int32 = 0

	// Do not take assumptions about the backend when replicas: 0, because it
	// means the human operator has not made any choice or has no backend
	// available yet.
	if *glanceAPI.Replicas == rep {
		return false, ""
	}
	// For the current glanceAPI instance, detect an invalid configuration
	// made by "type: split && backend: file": raise an issue if this config
	// is found.
	if glanceAPI.Type == APISplit && IsFileBackend(glanceAPI.CustomServiceConfig, topLevel) {
		return true, InvalidBackendErrorMessageSplit
	}
	return false, ""
}

// getDeprecatedFields returns the centralized list of deprecated fields for GlanceSpecCore
func (spec *GlanceSpecCore) getDeprecatedFields(old *GlanceSpecCore) []common_webhook.DeprecatedFieldUpdate {
	// Get new field value (handle nil NotificationsBus)
	var newNotifBusCluster *string
	if spec.NotificationsBus != nil {
		newNotifBusCluster = &spec.NotificationsBus.Cluster
	}

	deprecatedFields := []common_webhook.DeprecatedFieldUpdate{
		{
			DeprecatedFieldName: "notificationBusInstance",
			NewFieldPath:        []string{"notificationsBus", "cluster"},
			NewDeprecatedValue:  spec.NotificationBusInstance,
			NewValue:            newNotifBusCluster,
		},
	}

	// If old spec is provided (UPDATE operation), add old values
	if old != nil {
		deprecatedFields[0].OldDeprecatedValue = old.NotificationBusInstance
	}

	return deprecatedFields
}

// validateDeprecatedFieldsCreate validates deprecated fields during CREATE operations
func (spec *GlanceSpecCore) validateDeprecatedFieldsCreate(basePath *field.Path) ([]string, field.ErrorList) {
	// Get deprecated fields list (without old values for CREATE)
	deprecatedFieldsUpdate := spec.getDeprecatedFields(nil)

	// Convert to DeprecatedField list for CREATE validation
	deprecatedFields := make([]common_webhook.DeprecatedField, len(deprecatedFieldsUpdate))
	for i, df := range deprecatedFieldsUpdate {
		deprecatedFields[i] = common_webhook.DeprecatedField{
			DeprecatedFieldName: df.DeprecatedFieldName,
			NewFieldPath:        df.NewFieldPath,
			DeprecatedValue:     df.NewDeprecatedValue,
			NewValue:            df.NewValue,
		}
	}

	return common_webhook.ValidateDeprecatedFieldsCreate(deprecatedFields, basePath), nil
}

// validateDeprecatedFieldsUpdate validates deprecated fields during UPDATE operations
func (spec *GlanceSpecCore) validateDeprecatedFieldsUpdate(old GlanceSpecCore, basePath *field.Path) ([]string, field.ErrorList) {
	// Get deprecated fields list with old values
	deprecatedFields := spec.getDeprecatedFields(&old)
	return common_webhook.ValidateDeprecatedFieldsUpdate(deprecatedFields, basePath)
}

// ValidateCreate implements webhook.Validator so a webhook will be registered for the type
func (r *Glance) ValidateCreate() (admission.Warnings, error) {
	glancelog.Info("validate create", "name", r.Name)
	var allErrs field.ErrorList
	var allWarns []string
	basePath := field.NewPath("spec")

	for key, glanceAPI := range r.Spec.GlanceAPIs {
		// Validate glanceapi name is valid
		// GlanceAPI name is <glance name>-<api name>-<api type>
		// The glanceAPI controller creates StatefulSet for glanceapi to run.
		// This adds a StatefulSet pod's label
		// "controller-revision-hash": "<statefulset_name>-<hash>"
		// to the pod.
		// The kubernetes label is restricted under 63 char and the revision
		// hash is an int32, 10 chars + the hyphen. Which results in a default
		// statefulset max len of 52 chars. The statefulset name also
		// contain the glance name and the glanceAPI type + 2 hyphens. So the
		// max len also need to be reduced bye the length of those.
		err := common_webhook.ValidateDNS1123Label(
			basePath.Child("glanceAPIs"),
			[]string{key},
			GetCrMaxLengthCorrection(r.Name, glanceAPI.Type)) // omit issue with statefulset pod label "controller-revision-hash": "<statefulset_name>-<hash>"
		allErrs = append(allErrs, err...)
	}

	warns, errs := r.Spec.ValidateCreate(basePath, r.Namespace)
	allWarns = append(allWarns, warns...)
	allErrs = append(allErrs, errs...)

	if len(allErrs) != 0 {
		return allWarns, apierrors.NewInvalid(
			schema.GroupKind{Group: "glance.openstack.org", Kind: "Glance"},
			r.Name, allErrs)
	}

	return allWarns, nil
}

// ValidateCreate - Exported function wrapping non-exported validate functions,
// this function can be called externally to validate an ironic spec.
func (r *GlanceSpec) ValidateCreate(basePath *field.Path, namespace string) ([]string, field.ErrorList) {
	return r.GlanceSpecCore.ValidateCreate(basePath, namespace)
}

// ValidateCreate implements webhook.Validator so a webhook will be registered for the type
func (r *GlanceSpecCore) ValidateCreate(basePath *field.Path, namespace string) ([]string, field.ErrorList) {
	var allErrs field.ErrorList
	var allWarns []string

	// Validate deprecated fields using shared helper
	warns, errs := r.validateDeprecatedFieldsCreate(basePath)
	allWarns = append(allWarns, warns...)
	allErrs = append(allErrs, errs...)

	// Check if the top-level CR has a "customServiceConfig" with an explicit
	// "backend:file || empty string" and save the result into topLevel var.
	// If it's empty it should be ignored and having a file backend depends
	// only on the sub-cr.
	// if it has an explicit "backend:file", then the top-level "customServiceConfig"
	// should play a role in the backedn evaluation. To save the result of
	// top-level using the same function, "true" as the second parameter, as it
	// represents an invariant for the top-level CR.
	topLevelFileBackend := IsFileBackend(r.CustomServiceConfig, true)

	// When a TopologyRef CR is referenced, fail if a different Namespace is
	// referenced because is not supported
	allErrs = append(allErrs, topologyv1.ValidateTopologyRef(
		r.TopologyRef, *basePath.Child("topologyRef"), namespace)...)

	// For each Glance backend
	for key, glanceAPI := range r.GlanceAPIs {
		path := basePath.Child("glanceAPIs").Key(key)

		// From 19 onwards single is the default layout: warn if split is used
		if glanceAPI.Type == APISplit {
			allWarns = append(allWarns, GlanceWarnSplitDeprecateMsg)
		}

		// fail if a wrong topology is referenced
		allErrs = append(allErrs, glanceAPI.ValidateTopology(path, namespace)...)

		// fail if an invalid configuration/layout is detected
		if ok, err := r.isInvalidBackend(glanceAPI, topLevelFileBackend); ok {
			allErrs = append(allErrs, field.Invalid(path, key, err))
		}

		// validate the service override key is valid
		serviceOverridePath := path.Child("override").Child("service")
		allErrs = append(allErrs, service.ValidateRoutedOverrides(
			serviceOverridePath,
			glanceAPI.Override.Service)...)
		allErrs = append(allErrs, validateServicePortNames(
			serviceOverridePath,
			glanceAPI.Override.Service)...)

		// Probes validation
		probeErrs := r.ValidateProbes(path)
		allErrs = append(allErrs, probeErrs...)
	}

	// At creation time, if the CR has an invalid keystoneEndpoint value (that
	// doesn't match with any defined backend), return an error.
	if !r.isValidKeystoneEP() {
		path := basePath.Child("keystoneEndpoint")
		allErrs = append(allErrs, field.Invalid(
			path, r.KeystoneEndpoint, KeystoneEndpointErrorMessage))
	}

	return allWarns, allErrs
}

// ValidateUpdate implements webhook.Validator so a webhook will be registered for the type
func (r *Glance) ValidateUpdate(old runtime.Object) (admission.Warnings, error) {
	o, ok := old.(*Glance)
	if !ok || o == nil {
		return nil, apierrors.NewInternalError(fmt.Errorf("unable to convert existing object"))
	}
	glancelog.Info("validate update", "diff", cmp.Diff(old, r))

	var allErrs field.ErrorList
	var allWarns []string
	basePath := field.NewPath("spec")

	for key, glanceAPI := range r.Spec.GlanceAPIs {
		// Validate glanceapi name is valid
		// GlanceAPI name is <glance name>-<api name>-<api type>
		// The glanceAPI controller creates StatefulSet for glanceapi to run.
		// This adds a StatefulSet pod's label
		// "controller-revision-hash": "<statefulset_name>-<hash>"
		// to the pod.
		// The kubernetes label is restricted under 63 char and the revision
		// hash is an int32, 10 chars + the hyphen. Which results in a default
		// statefulset max len of 52 chars. The statefulset name also
		// contain the glance name and the glanceAPI type + 2 hyphens. So the
		// max len also need to be reduced bye the length of those.
		err := common_webhook.ValidateDNS1123Label(
			basePath.Child("glanceAPIs"),
			[]string{key},
			GetCrMaxLengthCorrection(r.Name, glanceAPI.Type)) // omit issue with statefulset pod label "controller-revision-hash": "<statefulset_name>-<hash>"
		allErrs = append(allErrs, err...)
	}

	warns, errs := r.Spec.ValidateUpdate(o.Spec, basePath, r.Namespace)
	allWarns = append(allWarns, warns...)
	allErrs = append(allErrs, errs...)

	if len(allErrs) != 0 {
		return allWarns, apierrors.NewInvalid(
			schema.GroupKind{Group: "glance.openstack.org", Kind: "Glance"},
			r.Name, allErrs)
	}

	return allWarns, nil
}

// ValidateUpdate - Exported function wrapping non-exported validate functions,
// this function can be called externally to validate an glance spec.
func (r *GlanceSpec) ValidateUpdate(old GlanceSpec, basePath *field.Path, namespace string) ([]string, field.ErrorList) {
	return r.GlanceSpecCore.ValidateUpdate(old.GlanceSpecCore, basePath, namespace)
}

// ValidateUpdate -
func (r *GlanceSpecCore) ValidateUpdate(old GlanceSpecCore, basePath *field.Path, namespace string) ([]string, field.ErrorList) {
	var allErrs field.ErrorList
	var allWarns []string

	// Validate deprecated fields using shared helper
	warns, errs := r.validateDeprecatedFieldsUpdate(old, basePath)
	allWarns = append(allWarns, warns...)
	allErrs = append(allErrs, errs...)

	// fail if a wrong topology is referenced
	allErrs = append(allErrs, topologyv1.ValidateTopologyRef(
		r.TopologyRef, *basePath.Child("topologyRef"), namespace)...)

	// Type can either be "split" or "single": we do not support changing layout
	// because there's no logic in the operator to scale down the existing statefulset
	// and scale up the new one, hence updating the Spec.GlanceAPI.Type is not supported
	topLevelFileBackend := IsFileBackend(r.CustomServiceConfig, true)
	for key, glanceAPI := range r.GlanceAPIs {
		path := basePath.Child("glanceAPIs").Key(key)
		// From 19 onwards we always raise a warning if "split" is used
		if glanceAPI.Type == APISplit {
			allWarns = append(allWarns, GlanceWarnSplitDeprecateMsg)
		}
		// fail if a wrong topology is referenced
		allErrs = append(allErrs, glanceAPI.ValidateTopology(path, namespace)...)
		// Validate new API entries too; the update-only checks below skip them.
		serviceOverridePath := path.Child("override").Child("service")
		allErrs = append(allErrs, validateServicePortNames(
			serviceOverridePath,
			glanceAPI.Override.Service)...)

		// When a new entry (new glanceAPI instance) is added in the main CR, it's
		// possible that the old CR used to compare the new map had no entry with
		// the same name. This represent a valid use case and we shouldn't prevent
		// to grow the deployment
		if _, found := old.GlanceAPIs[key]; !found {
			// Fail if an invalid configuration/layout is detected for the current
			// // glanceAPI instance
			if ok, err := r.isInvalidBackend(glanceAPI, topLevelFileBackend); ok {
				allErrs = append(allErrs, field.Invalid(path, key, err))
			}
			continue
		}
		// The current glanceAPI exists and the layout is different
		if glanceAPI.Type != old.GlanceAPIs[key].Type {
			allErrs = append(allErrs, field.Invalid(path, key, GlanceLayoutUpdateErrorMessage))
		}
		// Fail if an invalid configuration/layout is detected for the current
		// glanceAPI instance
		if ok, err := r.isInvalidBackend(glanceAPI, topLevelFileBackend); ok {
			allErrs = append(allErrs, field.Invalid(path, key, err))
		}
		// validate the service override key is valid
		allErrs = append(allErrs, service.ValidateRoutedOverrides(
			serviceOverridePath,
			glanceAPI.Override.Service)...)

		// Probes validation
		probeErrs := r.ValidateProbes(path)
		allErrs = append(allErrs, probeErrs...)
	}

	// At update time, if the CR has an invalid keystoneEndpoint set
	// (e.g. an Edge GlanceAPI instance that can't be registered in keystone)
	// return an error message
	if !r.isValidKeystoneEP() {
		path := basePath.Child("keystoneEndpoint")
		allErrs = append(allErrs, field.Invalid(
			path, r.KeystoneEndpoint, KeystoneEndpointErrorMessage))
	}

	return allWarns, allErrs
}

// ValidateDelete implements webhook.Validator so a webhook will be registered for the type
func (r *Glance) ValidateDelete() (admission.Warnings, error) {
	glancelog.Info("validate delete", "name", r.Name)

	// TODO(user): fill in your validation logic upon object deletion.
	return nil, nil
}

// SetDefaultRouteAnnotations sets HAProxy timeout values of the route
func (glanceAPI *GlanceAPITemplate) SetDefaultRouteAnnotations(annotations map[string]string) {
	const haProxyAnno = "haproxy.router.openshift.io/timeout"
	// Use a custom annotation to flag when the operator has set the default HAProxy timeout
	// With the annotation func determines when to overwrite existing HAProxy timeout with the APITimeout
	const glanceAnno = "api.glance.openstack.org/timeout"

	valGlance, okGlance := annotations[glanceAnno]
	valHAProxy, okHAProxy := annotations[haProxyAnno]

	// Human operator set the HAProxy timeout manually
	if !okGlance && okHAProxy {
		return
	}

	// Human operator modified the HAProxy timeout manually without removing the Glance flag
	if okGlance && okHAProxy && valGlance != valHAProxy {
		delete(annotations, glanceAnno)
		return
	}

	timeout := fmt.Sprintf("%ds", glanceAPI.APITimeout)
	annotations[glanceAnno] = timeout
	annotations[haProxyAnno] = timeout
}

// GetCrMaxLengthCorrection - get correction for ValidateDNS1123Label to get the real max string len of the glance API key
func GetCrMaxLengthCorrection(name string, apiType string) int {
	// defaultCrMaxLengthCorrection - DNS1123LabelMaxLength (63) - CrMaxLengthCorrection used in validation to
	// omit issue with statefulset pod label "controller-revision-hash": "<statefulset_name>-<hash>"
	// Int32 is a 10 character + hyphen = 11
	defaultCrMaxLengthCorrection := 11

	// GlanceAPI name is <glance name>-<api name>-<api type> with this
	// crMaxLengthCorrection = defaultCrMaxLengthCorrection + len(<glance name>) + "-" + "-" + len(<api type>)

	return (defaultCrMaxLengthCorrection + len(name) + len(apiType) + 2)
}

// ValidateProbes -
func (spec *GlanceSpecCore) ValidateProbes(basePath *field.Path) field.ErrorList {
	var allErrs field.ErrorList
	// CinderVolumes probes validation
	for name, api := range spec.GlanceAPIs {
		apiProbeErrs := api.Override.Probes.ValidateProbes(
			basePath.Child(name).Child("override"))
		allErrs = append(allErrs, apiProbeErrs...)
	}
	return allErrs
}
