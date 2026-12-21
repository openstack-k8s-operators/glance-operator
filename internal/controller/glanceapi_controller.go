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

package controller

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/go-logr/logr"
	networkv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	cinderv1 "github.com/openstack-k8s-operators/cinder-operator/api/v1beta1"
	glancev1 "github.com/openstack-k8s-operators/glance-operator/api/v1beta1"
	"github.com/openstack-k8s-operators/glance-operator/internal/glance"
	"github.com/openstack-k8s-operators/glance-operator/internal/glanceapi"
	horizonv1 "github.com/openstack-k8s-operators/horizon-operator/api/v1beta1"
	memcachedv1 "github.com/openstack-k8s-operators/infra-operator/apis/memcached/v1beta1"
	topologyv1 "github.com/openstack-k8s-operators/infra-operator/apis/topology/v1beta1"
	keystonev1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
	"github.com/openstack-k8s-operators/lib-common/modules/common"
	"github.com/openstack-k8s-operators/lib-common/modules/common/annotations"
	"github.com/openstack-k8s-operators/lib-common/modules/common/backup"
	"github.com/openstack-k8s-operators/lib-common/modules/common/condition"
	cronjob "github.com/openstack-k8s-operators/lib-common/modules/common/cronjob"
	"github.com/openstack-k8s-operators/lib-common/modules/common/endpoint"
	"github.com/openstack-k8s-operators/lib-common/modules/common/env"
	"github.com/openstack-k8s-operators/lib-common/modules/common/helper"
	"github.com/openstack-k8s-operators/lib-common/modules/common/labels"
	nad "github.com/openstack-k8s-operators/lib-common/modules/common/networkattachment"
	"github.com/openstack-k8s-operators/lib-common/modules/common/object"
	"github.com/openstack-k8s-operators/lib-common/modules/common/secret"
	"github.com/openstack-k8s-operators/lib-common/modules/common/service"
	"github.com/openstack-k8s-operators/lib-common/modules/common/statefulset"
	"github.com/openstack-k8s-operators/lib-common/modules/common/tls"
	"github.com/openstack-k8s-operators/lib-common/modules/common/util"
	mariadbv1 "github.com/openstack-k8s-operators/mariadb-operator/api/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	k8s_errors "k8s.io/apimachinery/pkg/api/errors"
)

// GlanceAPIReconciler reconciles a GlanceAPI object
type GlanceAPIReconciler struct {
	client.Client
	APIReader client.Reader
	Kclient   kubernetes.Interface
	Scheme    *runtime.Scheme
}

// GetLogger returns a logger object with a prefix of "controller.name" and additional controller context fields
func (r *GlanceAPIReconciler) GetLogger(ctx context.Context) logr.Logger {
	return log.FromContext(ctx).WithName("Controllers").WithName("GlanceAPI")
}

// +kubebuilder:rbac:groups=glance.openstack.org,resources=glanceapis,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=glance.openstack.org,resources=glanceapis/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=glance.openstack.org,resources=glanceapis/finalizers,verbs=update;patch
// +kubebuilder:rbac:groups=cinder.openstack.org,resources=cinders,verbs=get;list;watch
// +kubebuilder:rbac:groups=horizon.openstack.org,resources=horizons,verbs=get;list;watch
// +kubebuilder:rbac:groups=core,resources=secrets,verbs=get;list;watch;create;update;patch;delete;
// +kubebuilder:rbac:groups=apps,resources=statefulsets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=statefulsets/status,verbs=get;list;watch
// +kubebuilder:rbac:groups=core,resources=persistentvolumeclaims,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=core,resources=services,verbs=get;list;watch;create;update;patch;delete;
// +kubebuilder:rbac:groups=core,resources=pods,verbs=get;list;
// +kubebuilder:rbac:groups=keystone.openstack.org,resources=keystoneapis,verbs=get;list;watch;
// +kubebuilder:rbac:groups=keystone.openstack.org,resources=keystoneendpoints,verbs=get;list;watch;create;update;patch;delete;
// +kubebuilder:rbac:groups=k8s.cni.cncf.io,resources=network-attachment-definitions,verbs=get;list;watch
// +kubebuilder:rbac:groups=memcached.openstack.org,resources=memcacheds,verbs=get;list;watch;
// +kubebuilder:rbac:groups=topology.openstack.org,resources=topologies,verbs=get;list;watch;update

// Reconcile reconcile Glance API requests
func (r *GlanceAPIReconciler) Reconcile(ctx context.Context, req ctrl.Request) (result ctrl.Result, _err error) {
	Log := r.GetLogger(ctx)

	// Fetch the GlanceAPI instance
	instance := &glancev1.GlanceAPI{}
	err := r.Get(ctx, req.NamespacedName, instance)
	if err != nil {
		if k8s_errors.IsNotFound(err) {
			// Request object not found, could have been deleted after reconcile request.
			// Owned objects are automatically garbage collected.
			// For additional cleanup logic use finalizers. Return and don't requeue.
			return ctrl.Result{}, nil
		}
		// Error reading the object - requeue the request.
		Log.Error(err, fmt.Sprintf("could not fetch GlanceAPI instance %s", instance.Name))
		return ctrl.Result{}, err
	}

	helper, err := helper.NewHelper(
		instance,
		r.Client,
		r.Kclient,
		r.Scheme,
		Log,
	)
	if err != nil {
		Log.Error(err, fmt.Sprintf("could not instantiate helper for instance %s", instance.Name))
		return ctrl.Result{}, err
	}

	//
	// initialize status
	//
	// initialize status if Conditions is nil, but do not reset if it
	// already exists
	isNewInstance := instance.Status.Conditions == nil
	if isNewInstance {
		instance.Status.Conditions = condition.Conditions{}
	}

	// Save a copy of the condtions so that we can restore the LastTransitionTime
	// when a condition's state doesn't change.
	savedConditions := instance.Status.Conditions.DeepCopy()

	// Always patch the instance status when exiting this function so we can persist any changes.
	defer func() {
		// Don't update the status, if Reconciler Panics
		if rc := recover(); rc != nil {
			Log.Info(fmt.Sprintf("Panic during reconcile %v\n", rc))
			panic(rc)
		}
		condition.RestoreLastTransitionTimes(
			&instance.Status.Conditions, savedConditions)
		if instance.Status.Conditions.IsUnknown(condition.ReadyCondition) {
			instance.Status.Conditions.Set(
				instance.Status.Conditions.Mirror(condition.ReadyCondition))
		}
		err := helper.PatchInstance(ctx, instance)
		if err != nil {
			_err = err
			return
		}
	}()

	// initialize conditions used later as Status=Unknown
	cl := condition.CreateList(
		// Mark ReadyCondition as Unknown from the beginning, because the
		// Reconcile function is in progress. If this condition is not marked
		// as True and is still in the "Unknown" state, we `Mirror(` the actual
		// failure
		condition.UnknownCondition(condition.ReadyCondition, condition.InitReason, condition.ReadyInitMessage),
		condition.UnknownCondition(glancev1.CinderCondition, condition.InitReason, glancev1.CinderInitMessage),
		condition.UnknownCondition(condition.MemcachedReadyCondition, condition.InitReason, condition.MemcachedReadyInitMessage),
		condition.UnknownCondition(condition.CreateServiceReadyCondition, condition.InitReason, condition.CreateServiceReadyInitMessage),
		condition.UnknownCondition(condition.InputReadyCondition, condition.InitReason, condition.InputReadyInitMessage),
		condition.UnknownCondition(condition.ServiceConfigReadyCondition, condition.InitReason, condition.ServiceConfigReadyInitMessage),
		condition.UnknownCondition(condition.DeploymentReadyCondition, condition.InitReason, condition.DeploymentReadyInitMessage),
		condition.UnknownCondition(condition.TLSInputReadyCondition, condition.InitReason, condition.InputReadyInitMessage),
		// right now we have no dedicated KeystoneEndpointReadyInitMessage
		condition.UnknownCondition(condition.KeystoneEndpointReadyCondition, condition.InitReason, ""),
		condition.UnknownCondition(condition.NetworkAttachmentsReadyCondition, condition.InitReason, condition.NetworkAttachmentsReadyInitMessage),
		condition.UnknownCondition(condition.CronJobReadyCondition, condition.InitReason, condition.CronJobReadyInitMessage),
	)

	instance.Status.Conditions.Init(&cl)
	instance.Status.ObservedGeneration = instance.Generation

	// If we're not deleting this and the service object doesn't have our finalizer, add it.
	if instance.DeletionTimestamp.IsZero() && controllerutil.AddFinalizer(instance, helper.GetFinalizer()) || isNewInstance {
		// Register overall status immediately to have an early feedback e.g. in the cli
		return ctrl.Result{}, nil
	}
	if instance.Status.Hash == nil {
		instance.Status.Hash = map[string]string{}
	}
	if instance.Status.APIEndpoints == nil {
		instance.Status.APIEndpoints = map[string]string{}
	}
	if instance.Status.NetworkAttachments == nil {
		instance.Status.NetworkAttachments = map[string][]string{}
	}
	// Handle service delete
	if !instance.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, instance, helper)
	}
	// Init Topology condition if there's a reference
	if instance.Spec.TopologyRef != nil {
		c := condition.UnknownCondition(condition.TopologyReadyCondition, condition.InitReason, condition.TopologyReadyInitMessage)
		cl.Set(c)
	}
	// Handle non-deleted clusters
	return r.reconcileNormal(ctx, instance, helper)
}

// SetupWithManager sets up the controller with the Manager.
func (r *GlanceAPIReconciler) SetupWithManager(ctx context.Context, mgr ctrl.Manager) error {
	Log := r.GetLogger(ctx)
	// index passwordSecretField
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &glancev1.GlanceAPI{}, passwordSecretField, func(rawObj client.Object) []string {
		// Extract the secret name from the spec, if one is provided
		cr := rawObj.(*glancev1.GlanceAPI)
		if cr.Spec.Secret == "" {
			return nil
		}
		return []string{cr.Spec.Secret}
	}); err != nil {
		return err
	}

	// index caBundleSecretNameField
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &glancev1.GlanceAPI{}, caBundleSecretNameField, func(rawObj client.Object) []string {
		// Extract the secret name from the spec, if one is provided
		cr := rawObj.(*glancev1.GlanceAPI)
		if cr.Spec.TLS.CaBundleSecretName == "" {
			return nil
		}
		return []string{cr.Spec.TLS.CaBundleSecretName}
	}); err != nil {
		return err
	}

	// index tlsAPIInternalField
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &glancev1.GlanceAPI{}, tlsAPIInternalField, func(rawObj client.Object) []string {
		// Extract the secret name from the spec, if one is provided
		cr := rawObj.(*glancev1.GlanceAPI)
		if cr.Spec.TLS.API.Internal.SecretName == nil {
			return nil
		}
		return []string{*cr.Spec.TLS.API.Internal.SecretName}
	}); err != nil {
		return err
	}

	// index tlsAPIPublicField
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &glancev1.GlanceAPI{}, tlsAPIPublicField, func(rawObj client.Object) []string {
		// Extract the secret name from the spec, if one is provided
		cr := rawObj.(*glancev1.GlanceAPI)
		if cr.Spec.TLS.API.Public.SecretName == nil {
			return nil
		}
		return []string{*cr.Spec.TLS.API.Public.SecretName}
	}); err != nil {
		return err
	}

	// index topologyField
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &glancev1.GlanceAPI{}, topologyField, func(rawObj client.Object) []string {
		// Extract the topology name from the spec, if one is provided
		cr := rawObj.(*glancev1.GlanceAPI)
		if cr.Spec.TopologyRef == nil {
			return nil
		}
		return []string{cr.Spec.TopologyRef.Name}
	}); err != nil {
		return err
	}

	// index notificationBusSecretField
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &glancev1.GlanceAPI{}, notificationBusSecretField, func(rawObj client.Object) []string {
		// Extract the notification bus secret name from the spec, if one is provided
		cr := rawObj.(*glancev1.GlanceAPI)
		if cr.Spec.NotificationBusSecret == "" {
			return nil
		}
		return []string{cr.Spec.NotificationBusSecret}
	}); err != nil {
		return err
	}

	// index authAppCredSecretField
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &glancev1.GlanceAPI{}, authAppCredSecretField, func(rawObj client.Object) []string {
		// Extract the application credential secret name from the spec, if one is provided
		cr := rawObj.(*glancev1.GlanceAPI)
		if cr.Spec.Auth.ApplicationCredentialSecret == "" {
			return nil
		}
		return []string{cr.Spec.Auth.ApplicationCredentialSecret}
	}); err != nil {
		return err
	}

	// Watch for changes to any CustomServiceConfigSecrets. Global secrets
	svcSecretFn := func(_ context.Context, o client.Object) []reconcile.Request {
		var namespace = o.GetNamespace()
		var secretName = o.GetName()
		result := []reconcile.Request{}

		// get all API CRs
		apis := &glancev1.GlanceAPIList{}
		listOpts := []client.ListOption{
			client.InNamespace(namespace),
		}
		if err := r.List(context.Background(), apis, listOpts...); err != nil {
			Log.Error(err, "Unable to retrieve API CRs %v")
			return nil
		}
		for _, cr := range apis.Items {
			for _, v := range cr.Spec.CustomServiceConfigSecrets {
				if v == secretName {
					name := client.ObjectKey{
						Namespace: namespace,
						Name:      cr.Name,
					}
					Log.Info(fmt.Sprintf("Secret %s is used by Glance CR %s", secretName, cr.Name))
					result = append(result, reconcile.Request{NamespacedName: name})
				}
			}
		}
		if len(result) > 0 {
			return result
		}
		return nil
	}

	// Watch for changes to NADs
	nadFn := func(_ context.Context, o client.Object) []reconcile.Request {
		result := []reconcile.Request{}

		// get all GlanceAPI CRs
		glanceAPIs := &glancev1.GlanceAPIList{}
		listOpts := []client.ListOption{
			client.InNamespace(o.GetNamespace()),
		}
		if err := r.List(context.Background(), glanceAPIs, listOpts...); err != nil {
			Log.Error(err, "Unable to retrieve GlanceAPI CRs %w")
			return nil
		}
		for _, cr := range glanceAPIs.Items {
			if util.StringInSlice(o.GetName(), cr.Spec.NetworkAttachments) {
				name := client.ObjectKey{
					Namespace: cr.GetNamespace(),
					Name:      cr.GetName(),
				}
				Log.Info(fmt.Sprintf("NAD %s is used by GlanceAPI CR %s", o.GetName(), cr.GetName()))
				result = append(result, reconcile.Request{NamespacedName: name})
			}
		}
		if len(result) > 0 {
			return result
		}
		return nil
	}

	// Watch for changes in memcached used by Glance
	memcachedFn := func(_ context.Context, o client.Object) []reconcile.Request {
		result := []reconcile.Request{}

		// get all GlanceAPIs CRs
		glanceAPIs := &glancev1.GlanceAPIList{}
		listOpts := []client.ListOption{
			client.InNamespace(o.GetNamespace()),
		}
		if err := r.List(context.Background(), glanceAPIs, listOpts...); err != nil {
			Log.Error(err, "Unable to retrieve GlanceAPI CRs %w")
			return nil
		}

		for _, cr := range glanceAPIs.Items {
			if o.GetName() == cr.Spec.MemcachedInstance {
				name := client.ObjectKey{
					Namespace: o.GetNamespace(),
					Name:      cr.Name,
				}
				Log.Info(fmt.Sprintf("Memcached %s is used by GlanceAPI CR %s", o.GetName(), cr.Name))
				result = append(result, reconcile.Request{NamespacedName: name})
			}
		}
		if len(result) > 0 {
			return result
		}
		return nil
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&glancev1.GlanceAPI{}).
		Owns(&keystonev1.KeystoneEndpoint{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Secret{}).
		Owns(&appsv1.StatefulSet{}).
		Watches(&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(svcSecretFn)).
		Watches(&networkv1.NetworkAttachmentDefinition{},
			handler.EnqueueRequestsFromMapFunc(nadFn)).
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.findObjectsForSrc),
			builder.WithPredicates(predicate.ResourceVersionChangedPredicate{}),
		).
		Watches(&memcachedv1.Memcached{},
			handler.EnqueueRequestsFromMapFunc(memcachedFn)).
		Watches(&topologyv1.Topology{},
			handler.EnqueueRequestsFromMapFunc(r.findObjectsForSrc),
			builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&keystonev1.KeystoneAPI{},
			handler.EnqueueRequestsFromMapFunc(r.findObjectForSrc),
			builder.WithPredicates(keystonev1.KeystoneAPIStatusChangedPredicate)).
		Watches(&horizonv1.Horizon{},
			handler.EnqueueRequestsFromMapFunc(r.findObjectForSrc),
			builder.WithPredicates(horizonv1.HorizonEndpointChangedPredicate)).
		Watches(&corev1.ConfigMap{},
			util.WatchDefaultTemplateConfigMap(r.Client, &glancev1.GlanceAPI{})).
		Complete(r)
}

func (r *GlanceAPIReconciler) findObjectsForSrc(ctx context.Context, src client.Object) []reconcile.Request {
	requests := []reconcile.Request{}

	Log := r.GetLogger(ctx)

	for _, field := range glanceAPIWatchFields {
		crList := &glancev1.GlanceAPIList{}
		listOps := &client.ListOptions{
			FieldSelector: fields.OneTermEqualSelector(field, src.GetName()),
			Namespace:     src.GetNamespace(),
		}
		err := r.List(ctx, crList, listOps)
		if err != nil {
			Log.Error(err, fmt.Sprintf("listing %s for field: %s - %s", crList.GroupVersionKind().Kind, field, src.GetNamespace()))
			return requests
		}

		for _, item := range crList.Items {
			Log.Info(fmt.Sprintf("input source %s changed, reconcile: %s - %s", src.GetName(), item.GetName(), item.GetNamespace()))

			requests = append(requests,
				reconcile.Request{
					NamespacedName: types.NamespacedName{
						Name:      item.GetName(),
						Namespace: item.GetNamespace(),
					},
				},
			)
		}
	}

	return requests
}

func (r *GlanceAPIReconciler) findObjectForSrc(ctx context.Context, src client.Object) []reconcile.Request {
	requests := []reconcile.Request{}

	Log := r.GetLogger(ctx)

	crList := &glancev1.GlanceAPIList{}
	listOps := &client.ListOptions{
		Namespace: src.GetNamespace(),
	}
	err := r.List(ctx, crList, listOps)
	if err != nil {
		Log.Error(err, fmt.Sprintf("listing %s for namespace: %s", crList.GroupVersionKind().Kind, src.GetNamespace()))
		return requests
	}

	for _, item := range crList.Items {
		Log.Info(fmt.Sprintf("input source %s changed, reconcile: %s - %s", src.GetName(), item.GetName(), item.GetNamespace()))

		requests = append(requests,
			reconcile.Request{
				NamespacedName: types.NamespacedName{
					Name:      item.GetName(),
					Namespace: item.GetNamespace(),
				},
			},
		)
	}

	return requests
}

func (r *GlanceAPIReconciler) reconcileDelete(ctx context.Context, instance *glancev1.GlanceAPI, helper *helper.Helper) (ctrl.Result, error) {
	Log := r.GetLogger(ctx)
	Log.Info(fmt.Sprintf("Reconciling Service '%s' delete", instance.Name))
	// Remove finalizer on the KeystoneEndpoints CR
	if ctrlResult, err := r.ensureDeletedEndpoints(ctx, instance, helper); err != nil {
		return ctrlResult, err
	}

	// Remove consumer finalizer from AC secrets GlanceAPI was consuming.
	// Check both status and spec to handle the edge case where the reconciler
	// crashed after adding the finalizer but before updating the status.
	for _, secretName := range []string{
		instance.Status.ApplicationCredentialSecret,
		instance.Spec.Auth.ApplicationCredentialSecret,
	} {
		if err := object.RemoveSecretConsumerFinalizer(ctx, helper, instance.Namespace,
			secretName, instance.ACConsumerFinalizerName()); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Remove finalizer on the Topology CR
	if ctrlResult, err := topologyv1.EnsureDeletedTopologyRef(
		ctx,
		helper,
		instance.Status.LastAppliedTopology,
		instance.APIName(),
	); err != nil {
		return ctrlResult, err
	}

	// Endpoints are deleted so remove the finalizer.
	controllerutil.RemoveFinalizer(instance, helper.GetFinalizer())
	Log.Info(fmt.Sprintf("Reconciled Service '%s' delete successfully", instance.Name))

	return ctrl.Result{}, nil
}

func (r *GlanceAPIReconciler) reconcileInit(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
	helper *helper.Helper,
	serviceLabels map[string]string,
) (ctrl.Result, error) {
	Log := r.GetLogger(ctx)
	Log.Info(fmt.Sprintf("Reconciling Service '%s' init", instance.Name))

	//
	// create service/s
	//
	glanceEndpoints := glanceapi.GetGlanceEndpoints(instance.Spec.APIType)
	apiEndpoints := make(map[string]string)

	for _, endpointType := range slices.Sorted(maps.Keys(glanceEndpoints)) {
		data := glanceEndpoints[endpointType]
		endpointTypeStr := string(endpointType)
		apiName := instance.APIName()
		endpointName := fmt.Sprintf("%s-%s-%s", glance.ServiceName, apiName, endpointTypeStr)
		svcOverride := instance.Spec.Override.Service[endpointType]
		if svcOverride.EmbeddedLabelsAnnotations == nil {
			svcOverride.EmbeddedLabelsAnnotations = &service.EmbeddedLabelsAnnotations{}
		}

		exportLabels := util.MergeStringMaps(
			serviceLabels,
			map[string]string{
				service.AnnotationEndpointKey: endpointTypeStr,
			},
		)

		// For each StatefulSet associated with a given glanceAPI (single, internal, external)
		// we create a headless service that allow to resolve pods by hostname (using kube-dns)
		// and it allows to enable the glance-direct import method
		ctrlResult, headlessSvcName, err := GetHeadlessService(
			ctx,
			helper,
			instance,
			serviceLabels,
		)
		if err != nil {
			// The CreateServiceReadyCondition is already marked as False
			// within the GetHeadlessService function: we can return
			return ctrlResult, err
		}

		// Create the internal/externl service(s) associated to the current API
		svc, err := service.NewService(
			service.GenericService(&service.GenericServiceDetails{
				Name:      endpointName,
				Namespace: instance.Namespace,
				Labels:    exportLabels,
				Selector:  serviceLabels,
				Port: service.GenericServicePort{
					Name:     endpointTypeStr,
					Port:     data.Port,
					Protocol: corev1.ProtocolTCP,
				},
			}),
			5,
			&svcOverride.OverrideSpec,
		)
		if err != nil {
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.CreateServiceReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.CreateServiceReadyErrorMessage,
				err.Error()))

			return ctrl.Result{}, err
		}

		svc.AddAnnotation(map[string]string{
			service.AnnotationEndpointKey: endpointTypeStr,
			// Add to the current service an annotation that refers to the associated
			// headless service: this information will be used by the openstack-operator
			// to have an additional SubjectName that allows to reach every replica with
			// an https endpoint
			tls.AdditionalSubjectNamesKey: fmt.Sprintf("*.%s.%s.svc,*.%s.%s.svc.%s",
				headlessSvcName,
				instance.Namespace,
				headlessSvcName,
				instance.Namespace,
				tls.DefaultClusterInternalDomain,
			),
		})

		// drop a registration left by a previous release or a former LoadBalancer;
		// AddAnnotation below cancels this for the endpoints that still need it
		svc.RemoveAnnotation(service.AnnotationHostnameKey)

		// add Annotation to whether creating an ingress is required or not
		// A route should get created for the glance-api instance which has
		// - annotation with glance.KeystoneEndpoint -> true
		// - it is the service.EndpointPublic
		// - and the k8s service is corev1.ServiceTypeClusterIP
		if keystoneEndpoint, ok := instance.GetAnnotations()[glance.KeystoneEndpoint]; ok &&
			keystoneEndpoint == "true" && endpointType == service.EndpointPublic &&
			svc.GetServiceType() == corev1.ServiceTypeClusterIP {
			svc.AddAnnotation(map[string]string{
				service.AnnotationIngressCreateKey: "true",
			})
		} else {
			svc.AddAnnotation(map[string]string{
				service.AnnotationIngressCreateKey: "false",
			})
			// The public endpoint's DNS is user-managed (its hostname is the
			// endpointURL host, not the in-cluster Service name), so skip
			// registering it in dnsmasq even when it is a LoadBalancer.
			if svc.GetServiceType() == corev1.ServiceTypeLoadBalancer && endpointType != service.EndpointPublic {
				svc.AddAnnotation(map[string]string{
					service.AnnotationHostnameKey: svc.GetServiceHostname(), // add annotation to register service name in dnsmasq
				})
			}
		}

		ctrlResult, err = svc.CreateOrPatch(ctx, helper)
		if err != nil {
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.CreateServiceReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.CreateServiceReadyErrorMessage,
				err.Error()))

			return ctrlResult, err
		} else if (ctrlResult != ctrl.Result{}) {
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.CreateServiceReadyCondition,
				condition.RequestedReason,
				condition.SeverityInfo,
				condition.CreateServiceReadyRunningMessage))
			return ctrlResult, nil
		}

		// create service - end

		// if TLS is enabled
		if instance.Spec.TLS.API.Enabled(endpointType) {
			// set endpoint protocol to https
			data.Protocol = ptr.To(service.ProtocolHTTPS)
		}

		apiEndpoints[string(endpointType)], err = svc.GetAPIEndpoint(
			svcOverride.EndpointURL, data.Protocol, data.Path)
		if err != nil {
			instance.Status.Conditions.MarkFalse(
				condition.CreateServiceReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.CreateServiceReadyErrorMessage,
				err.Error())
			return ctrl.Result{}, err
		}
	}
	instance.Status.Conditions.MarkTrue(condition.CreateServiceReadyCondition, condition.CreateServiceReadyMessage)

	//
	// Update instance status with service endpoint url from route host information
	//
	if instance.Status.APIEndpoints == nil {
		instance.Status.APIEndpoints = map[string]string{}
	}
	instance.Status.APIEndpoints = apiEndpoints

	// expose service - end

	// Create/Patch the KeystoneEndpoints
	ctrlResult, err := r.ensureKeystoneEndpoints(ctx, helper, instance, serviceLabels)
	if err != nil {
		instance.Status.Conditions.MarkFalse(
			condition.KeystoneEndpointReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			"Creating KeyStoneEndpoint CR %s",
			err.Error())
		return ctrlResult, err
	}
	if (ctrlResult != ctrl.Result{}) {
		return ctrlResult, nil
	}
	Log.Info(fmt.Sprintf("Reconciled Service '%s' init successfully", instance.Name))
	return ctrl.Result{}, nil
}

func (r *GlanceAPIReconciler) reconcileNormal(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
	helper *helper.Helper,
) (ctrl.Result, error) {
	Log := r.GetLogger(ctx)
	Log.Info(fmt.Sprintf("Reconciling Service '%s'", instance.Name))

	var wsgi bool
	configVars := make(map[string]env.Setter)
	privileged := false
	imageConv := false
	fileBackend := false
	extConfigOptions := []util.IniOption{}

	//
	// check for required OpenStack secret holding passwords for service/admin user and add hash to the vars map
	//
	ctrlResult, err := verifyServiceSecret(
		ctx,
		types.NamespacedName{Namespace: instance.Namespace, Name: instance.Spec.Secret},
		[]string{
			instance.Spec.PasswordSelectors.Service,
		},
		helper.GetClient(),
		&instance.Status.Conditions,
		glance.NormalDuration,
		&configVars,
	)
	if (err != nil || ctrlResult != ctrl.Result{}) {
		return ctrlResult, err
	}
	instance.Status.Conditions.MarkTrue(condition.InputReadyCondition, condition.InputReadyMessage)
	// run check OpenStack secret - end

	//
	// Check for required memcached used for caching
	//
	memcached, err := memcachedv1.GetMemcachedByName(ctx, helper, instance.Spec.MemcachedInstance, instance.Namespace)
	if err != nil {
		if k8s_errors.IsNotFound(err) {
			// Memcached should be automatically created by the encompassing OpenStackControlPlane,
			// but we don't propagate its name into the "memcachedInstance" field of other sub-resources,
			// so we treat this as a warning because it means that the service will not be able to start.
			Log.Info(fmt.Sprintf("memcached %s not found", instance.Spec.MemcachedInstance))
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.MemcachedReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.MemcachedReadyWaitingMessage))
			return glance.ResultRequeue, nil
		}
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.MemcachedReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.MemcachedReadyErrorMessage,
			err.Error()))
		return ctrl.Result{}, err
	}

	if !memcached.IsReady() {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.MemcachedReadyCondition,
			condition.RequestedReason,
			condition.SeverityInfo,
			condition.MemcachedReadyWaitingMessage))
		Log.Info(fmt.Sprintf("%s...requeueing", condition.MemcachedReadyWaitingMessage))
		return glance.ResultRequeue, nil
	}
	// Mark the Memcached Service as Ready if we get to this point with no errors
	instance.Status.Conditions.MarkTrue(
		condition.MemcachedReadyCondition, condition.MemcachedReadyMessage)
	// run check memcached - end

	// Get Enabled backends from customServiceConfig and run pre backend conditions
	availableBackends := glancev1.GetEnabledBackends(instance.Spec.CustomServiceConfig)
	_, hashChanged, err := r.createHashOfBackendConfig(ctx, instance, availableBackends)
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.InputReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.InputReadyErrorMessage,
			err.Error()))
		return ctrl.Result{}, err
	}
	// Update the current StateFulSet (by recreating it) only when a backend is
	// added or removed from an already existing API
	if hashChanged {
		if err = r.glanceAPIRefresh(ctx, helper, instance); err != nil {
			instance.Status.Conditions.MarkFalse(
				condition.DeploymentReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.DeploymentReadyErrorMessage,
				err.Error(),
			)
			return ctrl.Result{}, err
		}
	}
	// iterate over availableBackends for backend specific cases
	for i := range availableBackends {
		backendToken := strings.SplitN(availableBackends[i], ":", 2)
		switch backendToken[1] {
		case "cinder":
			cinderList := &cinderv1.CinderList{}
			err := r.List(ctx, cinderList, client.InNamespace(instance.Namespace))
			if err != nil {
				// Error listing Cinder objects, GlanceAPI can't be executed with this config
				Log.Info("Error listing Cinder resources")
				instance.Status.Conditions.MarkFalse(
					glancev1.CinderCondition,
					condition.RequestedReason,
					condition.SeverityError,
					glancev1.CinderReadyErrorMessage,
					err.Error(),
				)
				return glance.ResultRequeue, nil
			}
			if len(cinderList.Items) == 0 {
				// We are able to list Cinder resources in the current namespace,
				// but we're waiting for it to appear. In this case GlanceAPI
				// can't be executed with this config, but the Condition should
				// have CinderInitMessage
				Log.Info("Cinder resource not found. Waiting for it to be deployed")
				instance.Status.Conditions.Set(condition.FalseCondition(
					glancev1.CinderCondition,
					condition.RequestedReason,
					condition.SeverityInfo,
					glancev1.CinderInitMessage),
				)
				return glance.ResultRequeue, nil
			}
			// We see at least a Cinder CR in the namespace, unblock glance
			// deployment
			privileged = true
		case "file":
			// The image store directory has to be writable by the glance user
			// before the API starts. This triggers an initContainer that runs
			// as the glance user and stops the pod when the datadir is not
			// usable, reporting the server side fix the admin has to apply.
			fileBackend = true
		case "rbd":
			// enable image conversion by default
			Log.Info("Ceph config detected: enable image conversion by default")
			imageConv = true
		case "s3":
			Log.Info(fmt.Sprintf(
				"s3 config detected: inject s3_store_cacert parameter to backend %s\n", backendToken[0]))
			if instance.Spec.TLS.CaBundleSecretName != "" {
				extConfigOptions = append(extConfigOptions, util.IniOption{
					Section: backendToken[0],
					Key:     "s3_store_cacert",
					Value:   "/etc/pki/tls/certs/ca-bundle.crt",
				})
			}
		}
	}
	// If we reach this point, it means that either Cinder is not a backend for Glance
	// or, in case Cinder is a backend for the current GlanceAPI, the associated resources
	// are present in the control plane
	instance.Status.Conditions.MarkTrue(glancev1.CinderCondition, glancev1.CinderReadyMessage)
	//
	// TLS input validation
	//
	// Validate the CA cert secret if provided
	if instance.Spec.TLS.CaBundleSecretName != "" {
		hash, err := tls.ValidateCACertSecret(
			ctx,
			helper.GetClient(),
			types.NamespacedName{
				Name:      instance.Spec.TLS.CaBundleSecretName,
				Namespace: instance.Namespace,
			},
		)
		if err != nil {
			if k8s_errors.IsNotFound(err) {
				// Since the CA cert secret should have been manually created by the user and provided in the spec,
				// we treat this as a warning because it means that the service will not be able to start.
				instance.Status.Conditions.Set(condition.FalseCondition(
					condition.TLSInputReadyCondition,
					condition.ErrorReason,
					condition.SeverityWarning,
					condition.TLSInputReadyWaitingMessage, instance.Spec.TLS.CaBundleSecretName))
				return ctrl.Result{}, nil
			}
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.TLSInputReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.TLSInputErrorMessage,
				err.Error()))
			return ctrl.Result{}, err
		}
		if hash != "" {
			configVars[tls.CABundleKey] = env.SetValue(hash)
		}
	}

	// Validate API service certs secrets
	certsHash, err := instance.Spec.TLS.API.ValidateCertSecrets(ctx, helper, instance.Namespace)
	if err != nil {
		if k8s_errors.IsNotFound(err) {
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.TLSInputReadyCondition,
				condition.RequestedReason,
				condition.SeverityInfo,
				condition.TLSInputReadyWaitingMessage, err.Error()))
			return ctrl.Result{}, nil
		}
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.TLSInputReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.TLSInputErrorMessage,
			err.Error()))
		return ctrl.Result{}, err
	}
	configVars[tls.TLSHashName] = env.SetValue(certsHash)
	// all cert input checks out so report InputReady
	instance.Status.Conditions.MarkTrue(condition.TLSInputReadyCondition, condition.InputReadyMessage)

	var serviceAnnotations map[string]string
	// networks to attach to
	serviceAnnotations, ctrlResult, err = ensureNAD(ctx, &instance.Status.Conditions, instance.Spec.NetworkAttachments, helper)
	if err != nil {
		instance.Status.Conditions.MarkFalse(
			condition.NetworkAttachmentsReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.NetworkAttachmentsReadyErrorMessage,
			err,
		)
		return ctrlResult, err
	} else if (ctrlResult != ctrl.Result{}) {
		return ctrlResult, nil
	}

	// Handle service init
	ctrlResult, err = r.reconcileInit(ctx, instance, helper, GetServiceLabels(instance))
	if err != nil {
		return ctrlResult, err
	} else if (ctrlResult != ctrl.Result{}) {
		return ctrlResult, nil
	}

	// Get deployment mode annotation (wsgi vs proxypass): if the annotation is
	// not a valid boolean we are not able to generate the Service Config and
	// the associated condition is False as we require an external input to
	// provide the right annotation
	wsgi, exists, err := annotations.GetBoolFromAnnotation(
		instance.GetAnnotations(), glancev1.GlanceWSGILabel)
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.ServiceConfigReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.ServiceConfigReadyErrorMessage,
			err.Error()))
		return ctrlResult, err
	}
	// If there's no associated annotation, glance-operators defaults to WSGI
	// and we explicitly set this variable to true
	if !exists {
		wsgi = true
	}

	// Get the location API annotation propagated by the top-level CR: it drives
	// whether image locations are exposed in the API responses (OSSN-0090)
	locationAPI, err := instance.GetLocationAPI()
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.ServiceConfigReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.ServiceConfigReadyErrorMessage,
			err.Error()))
		return ctrlResult, err
	}

	// Generate service config
	err = r.generateServiceConfig(ctx, helper, instance, &configVars,
		imageConv, memcached, wsgi, locationAPI, extConfigOptions)
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.ServiceConfigReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.ServiceConfigReadyErrorMessage,
			err.Error()))
		return glance.ResultRequeue, err
	}

	configVars[glance.KeystoneEndpoint] = env.SetValue(instance.Annotations[glance.KeystoneEndpoint])
	//
	// normal reconcile tasks
	//

	//
	// create hash over all the different input resources to identify if any those changed
	// and a restart/recreate is required.
	//
	inputHash, _, err := r.createHashOfInputHashes(ctx, instance, configVars)
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.ServiceConfigReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.ServiceConfigReadyErrorMessage,
			err.Error()))
		return ctrl.Result{}, err
	}

	// Add consumer finalizer to the new AC secret early, before deployment.
	// The old secret's finalizer is removed later (after all services deploy)
	// so that rapid rotations don't revoke a credential still in use by pods.
	if instance.Spec.Auth.ApplicationCredentialSecret != "" {
		if err := object.ManageSecretConsumerFinalizer(ctx, helper, instance.Namespace,
			instance.Spec.Auth.ApplicationCredentialSecret,
			instance.ACConsumerFinalizerName()); err != nil {
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.ServiceConfigReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.ServiceConfigReadyErrorMessage,
				err.Error()))
			return ctrl.Result{}, err
		}
	}

	// At this point the config is generated and the inputHash is computed
	// we can mark the ServiceConfigReady as True and rollout the new pods
	instance.Status.Conditions.MarkTrue(condition.ServiceConfigReadyCondition, condition.ServiceConfigReadyMessage)

	//
	// Handle Topology
	//
	topology, err := topologyv1.EnsureServiceTopology(
		ctx,
		helper,
		instance.Spec.TopologyRef,
		instance.Status.LastAppliedTopology,
		instance.APIName(),
		labels.GetLabelSelector(GetServiceLabels(instance)),
	)
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.TopologyReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.TopologyReadyErrorMessage,
			err.Error()))
		return ctrl.Result{}, fmt.Errorf("waiting for Topology requirements: %w", err)
	}

	// If TopologyRef is present and ensureGlanceAPITopology returned a valid
	// topology object, set .Status.LastAppliedTopology to the referenced one
	// and mark the condition as true
	if instance.Spec.TopologyRef != nil {
		// update the Status with the last retrieved Topology name
		instance.Status.LastAppliedTopology = instance.Spec.TopologyRef
		// update the TopologyRef associated condition
		instance.Status.Conditions.MarkTrue(condition.TopologyReadyCondition, condition.TopologyReadyMessage)
	} else {
		// remove LastAppliedTopology from the .Status
		instance.Status.LastAppliedTopology = nil
	}

	// Note: image-cache node colocation with its cleaner/pruner CronJobs is
	// handled via pod affinity (ColocateWithPod), not via HostPID/Privileged --
	// enabling image cache alone no longer elevates this GlanceAPI's SCC.

	// Define a new StatefuleSet object
	deplDef, err := glanceapi.StatefulSet(instance,
		inputHash,
		GetServiceLabels(instance),
		serviceAnnotations,
		privileged,
		fileBackend,
		topology,
		wsgi,
		memcached,
	)
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.DeploymentReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.DeploymentReadyErrorMessage,
			err.Error()))
		return ctrlResult, err
	}
	depl := statefulset.NewStatefulSet(
		deplDef,
		glance.ShortDuration,
	)

	ctrlResult, err = depl.CreateOrPatch(ctx, helper)
	if err != nil {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.DeploymentReadyCondition,
			condition.ErrorReason,
			condition.SeverityWarning,
			condition.DeploymentReadyErrorMessage,
			err.Error()))
		return ctrlResult, err
	} else if (ctrlResult != ctrl.Result{}) {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.DeploymentReadyCondition,
			condition.RequestedReason,
			condition.SeverityInfo,
			condition.DeploymentReadyRunningMessage))
		return ctrlResult, nil
	}

	// Read expected hash from annotation set by parent
	expectedHash := ""
	if ann := instance.GetAnnotations(); ann != nil {
		expectedHash = ann["openstack.org/input-secret-hash"]
	}

	sts := depl.GetStatefulSet()
	if sts.Generation == sts.Status.ObservedGeneration {
		instance.Status.ReadyCount = sts.Status.ReadyReplicas
		// verify if network attachment matches expectations
		networkReady := false
		networkAttachmentStatus := map[string][]string{}
		if *instance.Spec.Replicas > 0 {
			networkReady, networkAttachmentStatus, err = nad.VerifyNetworkStatusFromAnnotation(
				ctx,
				helper,
				instance.Spec.NetworkAttachments,
				GetServiceLabels(instance),
				instance.Status.ReadyCount,
			)
			if err != nil {
				err = fmt.Errorf("verifying API NetworkAttachments (%s) %w", instance.Spec.NetworkAttachments, err)
				instance.Status.Conditions.MarkFalse(
					condition.NetworkAttachmentsReadyCondition,
					condition.ErrorReason,
					condition.SeverityWarning,
					condition.NetworkAttachmentsReadyErrorMessage,
					err)
				return ctrl.Result{}, err
			}
		} else {
			networkReady = true
		}
		instance.Status.NetworkAttachments = networkAttachmentStatus
		if networkReady {
			instance.Status.Conditions.MarkTrue(condition.NetworkAttachmentsReadyCondition, condition.NetworkAttachmentsReadyMessage)
		} else {
			err := fmt.Errorf("%w: %s", ErrNetworkAttachmentConfig, instance.Spec.NetworkAttachments)
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.NetworkAttachmentsReadyCondition,
				condition.ErrorReason,
				condition.SeverityWarning,
				condition.NetworkAttachmentsReadyErrorMessage,
				err.Error()))
			return ctrl.Result{}, err
		}
		ready := false
		if statefulset.IsReady(sts) {
			ready, err = statefulset.IsReadyForInput(ctx, r.APIReader,
				types.NamespacedName{Name: sts.Name, Namespace: sts.Namespace},
				inputHash)
			if err != nil {
				return ctrl.Result{}, err
			}
		}
		if ready {
			instance.Status.Conditions.MarkTrue(
				condition.DeploymentReadyCondition,
				condition.DeploymentReadyMessage,
			)
			instance.Status.AppliedInputSecretHash = expectedHash
		} else {
			instance.Status.Conditions.Set(condition.FalseCondition(
				condition.DeploymentReadyCondition,
				condition.RequestedReason,
				condition.SeverityInfo,
				condition.DeploymentReadyRunningMessage))
		}
	} else {
		instance.Status.Conditions.Set(condition.FalseCondition(
			condition.DeploymentReadyCondition,
			condition.RequestedReason,
			condition.SeverityInfo,
			condition.DeploymentReadyRunningMessage))
	}
	// create StatefulSet - end

	// Reconcile PVC labels for backup/restore
	// Note: We reconcile PVC labels here in addition to setting them in VolumeClaimTemplates
	// because VolumeClaimTemplates are immutable on existing StatefulSets. This allows
	// updating labels on PVCs in existing environments without recreating the StatefulSet.
	if !instance.Spec.Storage.External {
		err = r.reconcilePVCLabels(ctx, instance)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	// create ImageCache cronJobs

	if len(instance.Spec.ImageCache.Size) > 0 {
		// If image-cache has been enabled, create two additional cronJobs:
		// - CacheCleanerJob: clean stalled images or in an invalid state
		// - CachePrunerJob: clean the image-cache folder to stay under ImageCacheSize
		//   limit
		for _, item := range []glance.CronJobType{glance.CacheCleaner, glance.CachePruner} {
			ctrlResult, err = r.ensureImageCacheJob(
				ctx,
				helper,
				instance,
				GetServiceLabels(instance),
				serviceAnnotations,
				item,
			)
			if err != nil {
				instance.Status.Conditions.Set(condition.FalseCondition(
					condition.CronJobReadyCondition,
					condition.ErrorReason,
					condition.SeverityWarning,
					condition.CronJobReadyErrorMessage,
					err.Error()))
				return ctrlResult, err
			}
		}
	}
	// Cleanup existing (but not required anymore) ImageCache cronJob
	if ctrlResult, err = r.cleanupImageCacheJob(
		ctx,
		helper,
		instance,
		GetServiceLabels(instance),
	); err != nil {
		return ctrlResult, err
	} else if (ctrlResult != ctrl.Result{}) {
		return ctrlResult, nil
	}

	// If we reach this point, we can mark the CronJobReadyCondition as True
	instance.Status.Conditions.MarkTrue(
		condition.CronJobReadyCondition,
		condition.CronJobReadyMessage,
	)
	// create ImageCache cronJobs - end

	acGuardReady := instance.Status.Conditions.IsTrue(condition.DeploymentReadyCondition)

	acSecretName, err := object.FinalizeSecretRotation(
		ctx, helper, instance.Namespace,
		instance.Status.ApplicationCredentialSecret,
		instance.Spec.Auth.ApplicationCredentialSecret,
		instance.ACConsumerFinalizerName(),
		acGuardReady,
	)
	if err != nil {
		return ctrl.Result{}, err
	}
	instance.Status.ApplicationCredentialSecret = acSecretName

	// Self-heal consumer finalizers stranded on secrets superseded during
	// rapid rotation (A -> B -> C before the workload became ready):
	// FinalizeSecretRotation only ever releases the single tracked "old"
	// secret, so any intermediate secret's finalizer would otherwise leak.
	// keep enumerates every secret that legitimately still holds the
	// finalizer; all others in the namespace are pruned.
	// Gate on acGuardReady: until the StatefulSet has rolled out the current
	// config, pods may still reference an intermediate secret that is in
	// neither the status nor current keep set, so pruning it would revoke an
	// application-credential still in use. Once ready, status has advanced to
	// current and the intermediate secrets are safe to prune.
	if acGuardReady {
		if err := object.PruneSecretConsumerFinalizers(
			ctx, helper, instance.Namespace, instance.ACConsumerFinalizerName(),
			instance.Status.ApplicationCredentialSecret,
			instance.Spec.Auth.ApplicationCredentialSecret,
		); err != nil {
			return ctrl.Result{}, err
		}
	}

	// We reached the end of the Reconcile, update the Ready condition based on
	// the sub conditions
	if instance.Status.Conditions.AllSubConditionIsTrue() {
		instance.Status.Conditions.MarkTrue(
			condition.ReadyCondition, condition.ReadyMessage)
	}
	Log.Info(fmt.Sprintf("Reconciled Service '%s' successfully", instance.Name))
	return ctrl.Result{}, nil
}

// generateServiceConfig - create create secrets which hold scripts and service configuration
func (r *GlanceAPIReconciler) generateServiceConfig(
	ctx context.Context,
	h *helper.Helper,
	instance *glancev1.GlanceAPI,
	envVars *map[string]env.Setter,
	imageConv bool,
	memcached *memcachedv1.Memcached,
	wsgi bool,
	locationAPI bool,
	extConfigOptions []util.IniOption,
) error {
	Log := r.GetLogger(ctx)
	labels := labels.GetLabels(instance, labels.GetGroupLabel(glance.ServiceName), GetServiceLabels(instance))
	extendedConfig := instance.Spec.CustomServiceConfig

	db, err := mariadbv1.GetDatabaseByNameAndAccount(ctx, h, glance.DatabaseName, instance.Spec.DatabaseAccount, instance.Namespace)
	if err != nil {
		return err
	}

	var tlsCfg *tls.Service
	if instance.Spec.TLS.CaBundleSecretName != "" {
		tlsCfg = &tls.Service{}
	}
	// extend customServiceConfig is []IniOption has elements
	for _, opt := range extConfigOptions {
		extendedConfig, err = util.ExtendCustomServiceConfig(extendedConfig, opt)
		if err != nil {
			// The error returned from this library is not blocking, but it is
			// useful to log it for troubleshooting purposes
			Log.Info(err.Error())
		}
	}
	// 02-config.conf
	customData := map[string]string{
		glance.CustomServiceConfigFileName: extendedConfig,
		"my.cnf":                           db.GetDatabaseClientConfig(tlsCfg), //(mschuppert) for now just get the default my.cnf
	}

	// 03-config.conf
	customSecrets := ""
	for _, secretName := range instance.Spec.CustomServiceConfigSecrets {
		secret, _, err := secret.GetSecret(ctx, h, secretName, instance.Namespace)
		if err != nil {
			return err
		}
		for _, key := range slices.Sorted(maps.Keys(secret.Data)) {
			customSecrets += string(secret.Data[key]) + "\n"
		}
	}
	customData[glance.CustomServiceConfigSecretsFileName] = customSecrets

	keystoneAPI, err := keystonev1.GetKeystoneAPI(ctx, h, instance.Namespace, map[string]string{})
	// KeystoneAPI not available we should not aggregate the error and continue
	if err != nil {
		return err
	}
	keystoneInternalURL, err := keystoneAPI.GetEndpoint(endpoint.EndpointInternal)
	if err != nil {
		return err
	}
	keystonePublicURL, err := keystoneAPI.GetEndpoint(endpoint.EndpointPublic)
	if err != nil {
		return err
	}

	ospSecret, _, err := secret.GetSecret(ctx, h, instance.Spec.Secret, instance.Namespace)
	if err != nil {
		return err
	}

	endpointID, err := r.getEndpointID(ctx, instance)
	if err != nil {
		return err
	}

	databaseAccount := db.GetAccount()
	dbSecret := db.GetSecret()

	glanceEndpoints := glanceapi.GetGlanceEndpoints(instance.Spec.APIType)
	endptName := instance.Name
	if instance.Spec.APIType != glancev1.APISingle {
		endptName = fmt.Sprintf("%s-api", instance.Name)
	}
	httpdVhostConfig := map[string]any{}
	for _, endpt := range slices.Sorted(maps.Keys(glanceEndpoints)) {
		endptConfig := map[string]any{}
		defaultServerName := fmt.Sprintf("glance-%s.%s.svc", endpt.String(), instance.Namespace)
		endptConfig["ServerAlias"] = fmt.Sprintf("%s.%s.svc", endptName, instance.Namespace)
		serviceObjectName := fmt.Sprintf("%s-%s-%s", glance.ServiceName, instance.APIName(), endpt.String())
		serverName, serverAliases, err := service.GetVHostServerName(
			instance.Spec.Override.Service[endpt],
			defaultServerName,
			fmt.Sprintf("%s.%s.svc", serviceObjectName, instance.Namespace),
		)
		if err != nil {
			return err
		}
		endptConfig["ServerName"] = serverName
		endptConfig["ServerAliases"] = serverAliases
		endptConfig["TLS"] = false // default TLS to false, and set it bellow to true if enabled
		endptConfig["TimeOut"] = instance.Spec.APITimeout
		if instance.Spec.TLS.API.Enabled(endpt) {
			endptConfig["TLS"] = true
			endptConfig["SSLCertificateFile"] = fmt.Sprintf("/etc/pki/tls/certs/%s.crt", endpt.String())
			endptConfig["SSLCertificateKeyFile"] = fmt.Sprintf("/etc/pki/tls/private/%s.key", endpt.String())
		}
		httpdVhostConfig[endpt.String()] = endptConfig
	}

	templateParameters := map[string]any{
		"ServiceUser":         instance.Spec.ServiceUser,
		"ServicePassword":     string(ospSecret.Data[instance.Spec.PasswordSelectors.Service]),
		"KeystoneInternalURL": keystoneInternalURL,
		"KeystonePublicURL":   keystonePublicURL,
		"DatabaseConnection": fmt.Sprintf("mysql+pymysql://%s:%s@%s/%s?read_default_file=/etc/my.cnf",
			databaseAccount.Spec.UserName,
			string(dbSecret.Data[mariadbv1.DatabasePasswordSelector]),
			instance.Spec.DatabaseHostname,
			glance.DatabaseName,
		),
		// If Quota values are defined in the top level spec (they are global values),
		// each GlanceAPI instance should build the config file according to
		// https://docs.openstack.org/glance/latest/admin/quotas.html
		"QuotaEnabled": instance.Spec.Quota,
		"LogFile":      fmt.Sprintf("%s%s.log", glance.GlanceLogPath, instance.Name),
		"VHosts":       httpdVhostConfig,
		"Wsgi":         wsgi,
	}

	// Try to get Application Credential from the secret specified in the CR
	if instance.Spec.Auth.ApplicationCredentialSecret != "" {
		acSecretObj, _, err := secret.GetSecret(ctx, h, instance.Spec.Auth.ApplicationCredentialSecret, instance.Namespace)
		if err != nil {
			if k8s_errors.IsNotFound(err) {
				Log.Info("ApplicationCredential secret not found, waiting", "secret", instance.Spec.Auth.ApplicationCredentialSecret)
				return fmt.Errorf("%w: %s", ErrACSecretNotFound, instance.Spec.Auth.ApplicationCredentialSecret)
			}
			Log.Error(err, "Failed to get ApplicationCredential secret", "secret", instance.Spec.Auth.ApplicationCredentialSecret)
			return err
		}
		acID, okID := acSecretObj.Data[keystonev1.ACIDSecretKey]
		acSecretData, okSecret := acSecretObj.Data[keystonev1.ACSecretSecretKey]
		if okID && len(acID) > 0 && okSecret && len(acSecretData) > 0 {
			templateParameters["ApplicationCredentialID"] = string(acID)
			templateParameters["ApplicationCredentialSecret"] = string(acSecretData)
			Log.Info("Using ApplicationCredentials auth", "secret", instance.Spec.Auth.ApplicationCredentialSecret)
		} else {
			return fmt.Errorf("%w: %s", ErrACSecretMissingKeys, instance.Spec.Auth.ApplicationCredentialSecret)
		}
	}

	// (OSPRH-18291)Only set EndpointID parameter when the Endpoint has been
	// created and the associated ID is set in the keystoneapi CR. Because we
	// have the Keystone CR, we get the Region parameter mirrored in its
	// .Status.
	if len(endpointID) > 0 {
		templateParameters["EndpointID"] = endpointID
		templateParameters["Region"] = keystoneAPI.GetRegion()
	}

	// Configure the internal GlanceAPI to provide image location data, and the
	// external version to *not* provide it; if we don't split, the resulting
	// GlanceAPI instance will provide it.
	if instance.Spec.APIType == glancev1.APIInternal ||
		instance.Spec.APIType == glancev1.APISingle ||
		instance.Spec.APIType == glancev1.APIEdge {
		// single and edge serve end users too: stop exposing locations once
		// Nova and Cinder read them through the location API (OSSN-0090)
		showLocations := instance.Spec.APIType == glancev1.APIInternal || !locationAPI
		templateParameters["ShowImageDirectUrl"] = showLocations
		templateParameters["ShowMultipleLocations"] = showLocations
	} else {
		templateParameters["ShowImageDirectUrl"] = false
		templateParameters["ShowMultipleLocations"] = false
		templateParameters["ImageConversion"] = imageConv
	}

	// Configure the cache bits accordingly as global options (00-config.conf)
	if len(instance.Spec.ImageCache.Size) > 0 {
		// if ImageCacheSize is not a valid k8s Quantity, return an error
		cacheSize, err := resource.ParseQuantity(instance.Spec.ImageCache.Size)
		if err != nil {
			return err
		}
		templateParameters["CacheEnabled"] = true
		templateParameters["CacheMaxSize"] = cacheSize.Value()
		templateParameters["ImageCacheDir"] = glance.ImageCacheDir
	}
	templateParameters["MemcachedServersWithInet"] = memcached.GetMemcachedServerListWithInetString()
	templateParameters["MemcachedServers"] = memcached.GetMemcachedServerListString()
	templateParameters["MemcachedTLS"] = memcached.GetMemcachedTLSSupport()

	// MTLS
	if memcached.GetMemcachedMTLSSecret() != "" {
		templateParameters["MemcachedAuthCert"] = fmt.Sprint(memcachedv1.CertMountPath())
		templateParameters["MemcachedAuthKey"] = fmt.Sprint(memcachedv1.KeyMountPath())
		templateParameters["MemcachedAuthCa"] = fmt.Sprint(memcachedv1.CaMountPath())
	}

	// only get the secret and add the entry in templateParameters when
	// a transportURL is referenced through the NotificationBusSecret spec
	// parameter
	if instance.Spec.NotificationBusSecret != "" {
		notificationBusSecret, _, err := secret.GetSecret(ctx, h, instance.Spec.NotificationBusSecret, instance.Namespace)
		if err != nil {
			return err
		}
		templateParameters["TransportURL"] = string(notificationBusSecret.Data["transport_url"])
		templateParameters["QuorumQueues"] = string(notificationBusSecret.Data["quorumqueues"]) == "true"
	}

	// Try to get Horizon endpoint and setup CORS section if the CR is found
	if horizonEndpoint, err := r.GetHorizonEndpoint(ctx, h, instance); err == nil {
		templateParameters["HorizonEndpoint"] = horizonEndpoint
	}

	// 00-default.conf will be regenerated as we have a ln -s of the
	// templates/glance/config directory
	// Do not generate -scripts as they are inherited from the top-level CR
	return GenerateConfigsGeneric(ctx, h, instance, envVars, templateParameters, customData, labels, false)
}

// createHashOfInputHashes - creates a hash of hashes which gets added to the resources which requires a restart
// if any of the input resources change, like configs, passwords, ...
//
// returns the hash, whether the hash changed (as a bool) and any error
func (r *GlanceAPIReconciler) createHashOfInputHashes(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
	envVars map[string]env.Setter,
) (string, bool, error) {
	var hashMap map[string]string
	Log := r.GetLogger(ctx)
	changed := false
	mergedMapVars := env.MergeEnvs([]corev1.EnvVar{}, envVars)
	hash, err := util.ObjectHash(mergedMapVars)
	if err != nil {
		return hash, changed, err
	}
	if hashMap, changed = util.SetHash(instance.Status.Hash, common.InputHashName, hash); changed {
		instance.Status.Hash = hashMap
		Log.Info(fmt.Sprintf("Input maps hash %s - %s", common.InputHashName, hash))
	}
	return hash, changed, nil
}

// createHashOfBackendConfig - It creates an Hash of the current "enabledBackend"
// string, combined with the storage interface configuration (both PVCs and imageCache).
// The resulting hash is set in the .Status.Hash of the GlanceAPI object.
// If a backend is added or removed, we're able to plug or unplug a PVC for an
// existing API by recreating the StateFulSet through the glanceAPIRefresh function.
// The hash update results in a glanceAPIRefresh trigger.
func (r *GlanceAPIReconciler) createHashOfBackendConfig(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
	backends []string,
) (string, bool, error) {
	var hashMap map[string]string
	Log := r.GetLogger(ctx)
	changed := false
	// Compute enabled_backend hash
	backendHash, err := util.ObjectHash(backends)
	if err != nil {
		return backendHash, changed, err
	}
	// Compute storage interface settings hash
	storageHash, err := util.ObjectHash(instance.Spec.Storage)
	if err != nil {
		return storageHash, changed, err
	}
	// Compute Image Cache settings hash (using only the Size parameter as we
	// don't need to check the cronJobs settings)
	cacheHash, err := util.ObjectHash(instance.Spec.ImageCache.Size)
	if err != nil {
		return cacheHash, changed, err
	}
	// The final Hash (stored in instance.Status.Hash) is the concatenation
	// between backendHash (retrieved by customServiceConfig), storageHash
	// (coming from instance.Spec.Storage interface), and cacheHash (based on
	// instance.Spec.ImageCache.Size).
	// The combination of the three represents the "Storage" configuration
	// of the current GlanceAPI
	hash, err := util.ObjectHash((backendHash + storageHash + cacheHash))
	if err != nil {
		return hash, changed, err
	}
	if hashMap, changed = util.SetHash(instance.Status.Hash, "backendHash", hash); changed {
		instance.Status.Hash = hashMap
		Log.Info(fmt.Sprintf("Backend hash %s - %s", "backendHash", hash))
	}
	return hash, changed, nil
}

// ensureKeystoneEndpoints -  create or update keystone endpoints
func (r *GlanceAPIReconciler) ensureKeystoneEndpoints(
	ctx context.Context,
	helper *helper.Helper,
	instance *glancev1.GlanceAPI,
	serviceLabels map[string]string,
) (ctrl.Result, error) {
	var ctrlResult ctrl.Result
	var err error

	Log := r.GetLogger(ctx)

	// If the parent controller didn't set the annotation, the current glanceAPIs
	// shouldn't register the endpoints in keystone
	if len(instance.Annotations) == 0 ||
		instance.Annotations[glance.KeystoneEndpoint] != "true" {
		// Mark the KeystoneEndpointReadyCondition as True because there's nothing
		// to do here
		instance.Status.Conditions.MarkTrue(
			condition.KeystoneEndpointReadyCondition, condition.ReadyMessage)
		// If the current glanceAPI was the main one and the annotation has been removed, there is
		// an associated keystone endpoint that should be removed to keep the 1:1 relation between
		// image service - keystone Endpoint. For this reason here we try to delete the existing
		// KeystoneEndpoints associated to the current glanceAPI, so that the new API can update
		// the registered endpoints with the new URL.
		err = keystonev1.DeleteKeystoneEndpointWithName(ctx, helper, instance.Name, instance.Namespace)
		if err != nil {
			Log.Info(fmt.Sprintf("Endpoint %s not found", instance.Name))
			return glance.ResultRequeue, nil
		}
		return ctrlResult, nil
	}
	// Build the keystoneEndpoints Spec
	ksEndpointSpec := keystonev1.KeystoneEndpointSpec{
		ServiceName: glance.ServiceName,
		Endpoints:   instance.Status.APIEndpoints,
	}
	ksSvc := keystonev1.NewKeystoneEndpoint(
		instance.Name,
		instance.Namespace,
		ksEndpointSpec,
		serviceLabels,
		glance.NormalDuration,
	)
	ctrlResult, err = ksSvc.CreateOrPatch(ctx, helper)
	if err != nil {
		return ctrlResult, err
	}
	// mirror the Status, Reason, Severity and Message of the latest keystoneendpoint condition
	// into a local condition with the type condition.KeystoneEndpointReadyCondition
	c := ksSvc.GetConditions().Mirror(condition.KeystoneEndpointReadyCondition)
	if c != nil {
		instance.Status.Conditions.Set(c)
	}
	return ctrlResult, nil
}

// ensureDeletedEndpoints -
func (r *GlanceAPIReconciler) ensureDeletedEndpoints(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
	h *helper.Helper,
) (ctrl.Result, error) {
	// Remove the finalizer from our KeystoneEndpoint CR
	keystoneEndpoint, err := keystonev1.GetKeystoneEndpointWithName(ctx, h, instance.Name, instance.Namespace)

	// It might happen that the resource is not found because it does not match
	// with the one exposing the keystone endpoints. If the keystoneendpoints
	// CR does not exist it doesn't mean there's an issue, hence we don't have
	// to do nothing, just return without an error (below)
	if err != nil && !k8s_errors.IsNotFound(err) {
		return ctrl.Result{}, err
	}
	if err == nil {
		if controllerutil.RemoveFinalizer(keystoneEndpoint, h.GetFinalizer()) {
			err = r.Update(ctx, keystoneEndpoint)
			if err != nil && !k8s_errors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
			util.LogForObject(h, "Removed finalizer from our KeystoneEndpoint", instance)
		}
	}
	return ctrl.Result{}, nil
}

// ensureImageCacheJob -
func (r *GlanceAPIReconciler) ensureImageCacheJob(
	ctx context.Context,
	h *helper.Helper,
	instance *glancev1.GlanceAPI,
	serviceLabels map[string]string,
	serviceAnnotations map[string]string,
	cjType glance.CronJobType,
) (ctrl.Result, error) {

	var overallCtrlResult ctrl.Result

	command := glance.GlanceCacheCleaner
	schedule := instance.Spec.ImageCache.CleanerScheduler

	if cjType == glance.CachePruner {
		command = glance.GlanceCachePruner
		schedule = instance.Spec.ImageCache.PrunerScheduler
	}
	cachePVCs, _ := GetPvcListWithLabel(ctx, h, instance.Namespace, serviceLabels)
	for _, vc := range cachePVCs.Items {
		var pvcName = vc.GetName()
		cacheAnnotations := vc.GetAnnotations()
		if _, ok := cacheAnnotations["image-cache"]; ok {
			cronSpec := glance.CronJobSpec{
				Name:        fmt.Sprintf("%s-%s", strings.TrimPrefix(pvcName, glance.CachePVCPrefix), cjType),
				PvcClaim:    &pvcName,
				Command:     command,
				CjType:      cjType,
				Schedule:    schedule,
				Labels:      serviceLabels,
				Annotations: serviceAnnotations,
			}
			cronjobDef := glanceapi.ImageCacheJob(
				instance,
				cronSpec,
			)
			imageCacheCronJob := cronjob.NewCronJob(
				cronjobDef,
				glance.ShortDuration,
			)
			ctrlResult, err := imageCacheCronJob.CreateOrPatch(ctx, h)
			if err != nil {
				return ctrlResult, err
			} else if (ctrlResult != ctrl.Result{}) {
				// If we get a non-empty ctrlResult here, we'll save it
				// to return to the caller for their consideration.  If
				// more than one non-empty ctrlResult is encountered in
				// the course of the encompassing loop, we'll just pick
				// the last one
				overallCtrlResult = ctrlResult
			}
		}
	}
	return overallCtrlResult, nil
}

// cleanupImageCacheJob - delete the ImageCache cronJobs associated to a given
// GlanceAPI
func (r *GlanceAPIReconciler) cleanupImageCacheJob(
	ctx context.Context,
	h *helper.Helper,
	instance *glancev1.GlanceAPI,
	serviceLabels map[string]string,
) (ctrl.Result, error) {
	var overallCtrlResult ctrl.Result

	// Get the PVCs using labelSelector (only the PVCs associated to the current
	// GlanceAPI are retrieved)
	cachePVCs, _ := GetPvcListWithLabel(ctx, h, instance.Namespace, serviceLabels)

	// For each PVC that present the image-cache annotation, check if there's an
	// associated POD (pvc and pod shares the same StatefulSet templating mechanism)
	for _, vc := range cachePVCs.Items {
		cacheAnnotations := vc.GetAnnotations()
		if _, ok := cacheAnnotations["image-cache"]; ok {
			var pvcName = vc.GetName()
			// Get the pod (by name) associated to the current pvc
			var pod corev1.Pod
			if err := r.Get(ctx, types.NamespacedName{
				Name:      strings.TrimPrefix(pvcName, glance.CachePVCPrefix),
				Namespace: instance.Namespace,
			}, &pod); err != nil && k8s_errors.IsNotFound(err) || instance.Spec.ImageCache.Size == "" {
				// if we have no pod Running with the associated cache pvc,
				// we can delete the imageCache cronJob if still exists
				ctrlResult, err := r.deleteJob(ctx, instance, pvcName)
				if err != nil && !k8s_errors.IsNotFound(err) {
					return ctrlResult, err
				} else if (ctrlResult != ctrl.Result{}) {
					// If we get a non-empty ctrlResult here, we'll save it
					// to return to the caller for their consideration.  If
					// more than one non-empty ctrlResult is encountered in
					// the course of the encompassing loop, we'll just pick
					// the last one
					overallCtrlResult = ctrlResult
				}
			}
		}
	}
	return overallCtrlResult, nil
}

// deleteJob - delete an imageCache cronJob no longer used
func (r *GlanceAPIReconciler) deleteJob(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
	pvcName string,
) (ctrl.Result, error) {
	var err error
	var cronJob batchv1.CronJob
	// For each imageCache we have both cleaner and pruner cronJobs to check and
	// cleanup if the conditions are met
	for _, cj := range []glance.CronJobType{glance.CachePruner, glance.CacheCleaner} {
		if err = r.Get(
			ctx,
			types.NamespacedName{
				Name:      fmt.Sprintf("%s-%s", strings.TrimPrefix(pvcName, glance.CachePVCPrefix), cj),
				Namespace: instance.Namespace},
			&cronJob,
		); err != nil {
			// It is possible that the pvc still exists, but the GlanceAPI has no
			// associated replicas anymore: in this case there's no cronJob and
			// we should move to the next item: we don't have to raise any exception
			continue
		}
		// A cronJob is found and the delete is called
		if err = r.Delete(ctx, &cronJob, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil && !k8s_errors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

// getEndpointID - returns the endpointID associated to a keystone Endpoint
func (r *GlanceAPIReconciler) getEndpointID(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
) (string, error) {
	Log := r.GetLogger(ctx)
	ep := &keystonev1.KeystoneEndpoint{}
	epID := ""
	epType := endpoint.EndpointInternal
	// in case of split, the external API will point to its own keystone Endpoint
	// instead of looking for a different API that might not exist or have issues
	// we can't control here
	if instance.Spec.APIType == glancev1.APIExternal {
		epType = endpoint.EndpointPublic
	}
	err := r.Get(ctx, types.NamespacedName{Namespace: instance.Namespace, Name: instance.Name}, ep)
	if err != nil {
		if k8s_errors.IsNotFound(err) {
			// Just log the keystoneEndpoint CR does not exist so we have evidence
			// in the operator output: it's not necessarily an error that should
			// trigger a reconciliation loop
			Log.Info(fmt.Sprintf("EndpointID not found for glanceAPI %s", instance.Name))
		}
		return epID, nil
	}
	if ep.Status.EndpointIDs != nil {
		epID = ep.Status.EndpointIDs[string(epType)]
	}
	return epID, nil
}

// glanceAPIRefresh - delete a StateFulSet when a configuration for a Forbidden
// parameter happens: it might be required if we add / remove a backend (including
// ceph)
func (r *GlanceAPIReconciler) glanceAPIRefresh(
	ctx context.Context,
	h *helper.Helper,
	instance *glancev1.GlanceAPI,
) error {
	Log := r.GetLogger(ctx)
	stsName := instance.Name
	if instance.Spec.APIType != glancev1.APISingle {
		stsName = fmt.Sprintf("%s-api", instance.Name)
	}
	sts, err := statefulset.GetStatefulSetWithName(ctx, h, stsName, instance.Namespace)
	if err != nil {
		if k8s_errors.IsNotFound(err) {
			// Request object not found
			Log.Info(fmt.Sprintf("GlanceAPI %s-api: Statefulset not found.", instance.Name))
			return nil
		}
		return err
	}
	err = r.Delete(ctx, sts)
	if err != nil && !k8s_errors.IsNotFound(err) {
		err = fmt.Errorf("error deleting %s: %w", instance.Name, err)
		return err
	}
	return nil
}

// GetHorizonEndpoint - Returns the horizon endpoint set in the CR .Status
func (r *GlanceAPIReconciler) GetHorizonEndpoint(
	ctx context.Context,
	h *helper.Helper,
	instance *glancev1.GlanceAPI,
) (string, error) {
	Log := r.GetLogger(ctx)

	horizon, err := horizonv1.GetHorizon(ctx, h, instance.Namespace)
	if err != nil {
		Log.Info("Error getting Horizon CR")
		return "", err
	}

	ep, err := horizon.GetEndpoint()
	if err != nil {
		Log.Info("No endpoint present in the Status")
		return "", err
	}

	return ep, nil
}

// reconcilePVCLabels ensures backup/restore labels are set on Glance PVCs
// for upgrades where VolumeClaimTemplate labels were not set at creation time.
func (r *GlanceAPIReconciler) reconcilePVCLabels(
	ctx context.Context,
	instance *glancev1.GlanceAPI,
) error {
	pvcList := &corev1.PersistentVolumeClaimList{}
	listOpts := []client.ListOption{
		client.InNamespace(instance.Namespace),
		client.MatchingLabels{
			common.OwnerSelector:     instance.Name,
			common.ComponentSelector: glance.Component,
		},
	}
	if err := r.List(ctx, pvcList, listOpts...); err != nil {
		return fmt.Errorf("listing PVCs for %s: %w", instance.Name, err)
	}
	for i := range pvcList.Items {
		// Skip cache PVCs — they are ephemeral and don't need backup
		if _, isCache := pvcList.Items[i].Annotations["image-cache"]; isCache {
			continue
		}
		if _, err := backup.EnsureBackupLabels(ctx, r.Client, &pvcList.Items[i],
			util.MergeMaps(
				backup.GetBackupLabels(backup.CategoryControlPlane),
				backup.GetRestoreLabels(backup.RestoreOrder00, backup.CategoryControlPlane),
			)); err != nil {
			return err
		}
	}
	return nil
}
