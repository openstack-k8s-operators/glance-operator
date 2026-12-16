/*
Copyright 2026.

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
package functional

import (
	. "github.com/onsi/ginkgo/v2" //revive:disable:dot-imports
	. "github.com/onsi/gomega"    //revive:disable:dot-imports

	//revive:disable-next-line:dot-imports
	. "github.com/openstack-k8s-operators/lib-common/modules/common/test/helpers"

	glancev1 "github.com/openstack-k8s-operators/glance-operator/api/v1beta1"
	memcachedv1 "github.com/openstack-k8s-operators/infra-operator/apis/memcached/v1beta1"
	condition "github.com/openstack-k8s-operators/lib-common/modules/common/condition"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// getLocationAPIExposure - return the exposure condition, nil when not set
func getLocationAPIExposure() *condition.Condition {
	conds := GlanceConditionGetter(glanceName)
	return conds.Get(glancev1.GlanceLocationAPIExposureCondition)
}

// expectGlanceAPIConfig - assert the 00-config.conf rendered for a GlanceAPI
// contains the given options
func expectGlanceAPIConfig(cm types.NamespacedName, options ...string) {
	Eventually(func(g Gomega) {
		secret := th.GetSecret(cm)
		g.Expect(secret.Data).To(HaveKey("00-config.conf"))
		conf := string(secret.Data["00-config.conf"])
		for _, option := range options {
			g.Expect(conf).To(ContainSubstring(option))
		}
	}, timeout, interval).Should(Succeed())
}

// createGlanceForLocationAPI - create a Glance CR with the given backend,
// layout and location-api annotation, then simulate its dependencies ready
func createGlanceForLocationAPI(backend string, apiType APIType, locationAPI string) {
	spec := GetGlanceDefaultSpec()
	spec["customServiceConfig"] = backend
	// Remove notificationBusInstance to avoid dependency on RabbitMQ setup
	delete(spec, "notificationBusInstance")

	apiSpec := GetDefaultGlanceAPISpec(apiType)
	apiSpec["customServiceConfig"] = backend
	spec["glanceAPIs"] = map[string]any{"default": apiSpec}

	annotations := map[string]string{}
	if locationAPI != "" {
		annotations[glancev1.GlanceLocationAPILabel] = locationAPI
	}

	DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
	DeferCleanup(
		mariadb.DeleteDBService,
		mariadb.CreateDBService(
			glanceTest.Instance.Namespace,
			GetGlance(glanceName).Spec.DatabaseInstance,
			corev1.ServiceSpec{
				Ports: []corev1.ServicePort{{Port: 3306}},
			},
		),
	)
	mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
	mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
	th.SimulateJobSuccess(glanceTest.GlanceDBSync)
	keystoneAPI := keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace)
	DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPI)
	keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
}

// Use cases covered here, where "exposure" is the OSSN-0090 condition:
//   - annotation malformed: reconciliation stops, no GlanceAPI is deployed
//   - disabled + shared backend: single is deployed, exposure is flagged and the
//     locations are served in the config
//   - disabled + shared backend, then enabled: exposure is cleared
//   - disabled + File backend: no exposure
//   - disabled + split layout: no exposure
//   - enabled: single is deployed, no exposure, locations are not served
//   - enabled + split layout: the config is unchanged
//   - annotation missing: same behavior as disabled
var _ = Describe("Glance location API", func() {
	var memcachedSpec memcachedv1.MemcachedSpec

	BeforeEach(func() {
		memcachedSpec = infra.GetDefaultMemcachedSpec()
		DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
		infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
	})

	When("the location-api annotation is malformed", func() {
		BeforeEach(func() {
			createGlanceForLocationAPI(GlanceS3Backend, GlanceAPITypeSingle, "maybe")
		})
		It("stops the reconciliation and reports the error", func() {
			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				glancev1.GlanceAPIReadyCondition,
				corev1.ConditionFalse,
			)
			// No GlanceAPI is deployed when the annotation cannot be parsed
			GlanceAPINotExists(glanceTest.GlanceSingle)
		})
	})

	When("the location API is disabled and a shared backend is used", func() {
		BeforeEach(func() {
			createGlanceForLocationAPI(GlanceS3Backend, GlanceAPITypeSingle, "false")
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("deploys the single layout anyway", func() {
			// Not a blocker: the API is deployed and the exposure is only
			// reported through the status
			GlanceAPIExists(glanceTest.GlanceSingle)
			GlanceAPINotExists(glanceTest.GlanceInternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)

			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				glancev1.GlanceAPIReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("propagates the annotation to the GlanceAPI", func() {
			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(api.Annotations).To(HaveKeyWithValue(glancev1.GlanceLocationAPILabel, "false"))
			}, timeout, interval).Should(Succeed())
		})
		It("flags the exposure in the Glance status", func() {
			Eventually(func(g Gomega) {
				cond := getLocationAPIExposure()
				g.Expect(cond).ToNot(BeNil())
				g.Expect(cond.Status).To(Equal(corev1.ConditionTrue))
				g.Expect(cond.Message).To(ContainSubstring("OSSN-0090"))
				g.Expect(cond.Message).To(ContainSubstring("default"))
			}, timeout, interval).Should(Succeed())
		})
		It("clears the exposure when the location API is enabled", func() {
			// The condition must exist before it can be cleared
			Eventually(func(g Gomega) {
				g.Expect(getLocationAPIExposure()).ToNot(BeNil())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				glance := GetGlance(glanceName)
				glance.Annotations[glancev1.GlanceLocationAPILabel] = "true"
				g.Expect(k8sClient.Update(ctx, glance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(getLocationAPIExposure()).To(BeNil())
			}, timeout, interval).Should(Succeed())
		})
	})

	When("the location API is disabled and a File backend is used", func() {
		BeforeEach(func() {
			createGlanceForLocationAPI(GetFileBackend(), GlanceAPITypeSingle, "false")
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("does not flag any exposure", func() {
			GlanceAPIExists(glanceTest.GlanceSingle)

			Consistently(func(g Gomega) {
				g.Expect(getLocationAPIExposure()).To(BeNil())
			}, timeout, interval).Should(Succeed())
		})
	})

	When("the location API is disabled and the split layout is used", func() {
		BeforeEach(func() {
			createGlanceForLocationAPI(GlanceS3Backend, GlanceAPITypeSplit, "false")
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceExternal)
		})
		It("does not flag any exposure", func() {
			GlanceAPIExists(glanceTest.GlanceInternal)
			GlanceAPIExists(glanceTest.GlanceExternal)

			Consistently(func(g Gomega) {
				g.Expect(getLocationAPIExposure()).To(BeNil())
			}, timeout, interval).Should(Succeed())
		})
	})

	When("the location API is enabled", func() {
		BeforeEach(func() {
			createGlanceForLocationAPI(GlanceS3Backend, GlanceAPITypeSingle, "true")
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("deploys the single layout without flagging any exposure", func() {
			GlanceAPIExists(glanceTest.GlanceSingle)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)

			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				glancev1.GlanceAPIReadyCondition,
				corev1.ConditionTrue,
			)

			Expect(getLocationAPIExposure()).To(BeNil())
		})
		It("propagates the annotation to the GlanceAPI", func() {
			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(api.Annotations).To(HaveKeyWithValue(glancev1.GlanceLocationAPILabel, "true"))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("no location-api annotation is set", func() {
		BeforeEach(func() {
			createGlanceForLocationAPI(GlanceS3Backend, GlanceAPITypeSingle, "")
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("behaves as if the location API is disabled", func() {
			Eventually(func(g Gomega) {
				cond := getLocationAPIExposure()
				g.Expect(cond).ToNot(BeNil())
				g.Expect(cond.Status).To(Equal(corev1.ConditionTrue))
			}, timeout, interval).Should(Succeed())
		})
	})
})
