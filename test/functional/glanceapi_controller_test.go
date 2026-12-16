/*
Copyright 2023.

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
	"fmt"
	"os"

	"k8s.io/apimachinery/pkg/types"

	. "github.com/onsi/ginkgo/v2" //revive:disable:dot-imports
	. "github.com/onsi/gomega"    //revive:disable:dot-imports
	glancev1 "github.com/openstack-k8s-operators/glance-operator/api/v1beta1"
	"github.com/openstack-k8s-operators/glance-operator/internal/glance"
	memcachedv1 "github.com/openstack-k8s-operators/infra-operator/apis/memcached/v1beta1"
	topologyv1 "github.com/openstack-k8s-operators/infra-operator/apis/topology/v1beta1"
	keystonev1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
	"github.com/openstack-k8s-operators/lib-common/modules/common/clusterdns"
	"github.com/openstack-k8s-operators/lib-common/modules/common/condition"
	"github.com/openstack-k8s-operators/lib-common/modules/common/pod"
	commonservice "github.com/openstack-k8s-operators/lib-common/modules/common/service"
	"github.com/openstack-k8s-operators/lib-common/modules/users"
	"gopkg.in/ini.v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	client "sigs.k8s.io/controller-runtime/pkg/client"

	//revive:disable-next-line:dot-imports
	. "github.com/openstack-k8s-operators/lib-common/modules/common/test/helpers"
	mariadbv1 "github.com/openstack-k8s-operators/mariadb-operator/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("Glanceapi controller", func() {
	var memcachedSpec memcachedv1.MemcachedSpec
	var annotations map[string]string

	BeforeEach(func() {
		// lib-common uses OPERATOR_TEMPLATES env var to locate the "templates"
		// directory of the operator. We need to set them othervise lib-common
		// will fail to generate the ConfigMap as it does not find common.sh
		err := os.Setenv("OPERATOR_TEMPLATES", "../../templates")
		Expect(err).NotTo(HaveOccurred())

		memcachedSpec = infra.GetDefaultMemcachedSpec()
		acc, accSecret := mariadb.CreateMariaDBAccountAndSecret(glanceTest.GlanceDatabaseAccount, mariadbv1.MariaDBAccountSpec{})
		DeferCleanup(k8sClient.Delete, ctx, accSecret)
		DeferCleanup(k8sClient.Delete, ctx, acc)
		annotations = map[string]string{
			"glance.openstack.org/location-api": "true",
		}
	})

	When("GlanceAPI CR is created", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, GetDefaultGlanceAPISpec(GlanceAPITypeSingle)))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
		})
		It("is not Ready", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
		})
		It("has empty Status fields", func() {
			instance := GetGlanceAPI(glanceTest.GlanceSingle)
			Expect(instance.Status.Hash).To(BeEmpty())
			Expect(instance.Status.ReadyCount).To(Equal(int32(0)))
		})
	})
	When("an unrelated Secret is created the CR state does not change", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, GetDefaultGlanceAPISpec(GlanceAPITypeSingle)))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, GetDefaultGlanceAPISpec(GlanceAPITypeSingle)))
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "not-relevant-secret",
					Namespace: glanceTest.Instance.Namespace,
				},
			}
			Expect(k8sClient.Create(ctx, secret)).Should(Succeed())
			DeferCleanup(k8sClient.Delete, ctx, secret)
		})
		It("is not Ready", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
		})
	})
	When("the Secret is created with all the expected fields", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := GetDefaultGlanceAPISpec(GlanceAPITypeSingle)
			spec["customServiceConfig"] = "foo=bar"
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, spec))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
		})
		It("reports that input is ready", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.InputReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("generated configs successfully", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
			Expect(secretDataMap).ShouldNot(BeNil())
			// We apply customServiceConfig to the GlanceAPI Pod
			Expect(secretDataMap.Data).Should(HaveKey("02-config.conf"))
			//Double check customServiceConfig has been applied
			configData := string(secretDataMap.Data["02-config.conf"])
			Expect(configData).Should(ContainSubstring("foo=bar"))

			Expect(secretDataMap).ShouldNot(BeNil())
			myCnf := secretDataMap.Data["my.cnf"]
			Expect(myCnf).To(
				ContainSubstring("[client]\nssl=0"))
		})
		It("stops serving the image locations when the location API is enabled", func() {
			// Nova and Cinder read the locations through the location API, so
			// a single instance no longer exposes them to end users (OSSN-0090)
			expectGlanceAPIConfig(glanceTest.GlanceSingleConfigMapData,
				"show_image_direct_url=true", "show_multiple_locations=true")

			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceSingle)
				api.Annotations[glancev1.GlanceLocationAPILabel] = "true"
				g.Expect(k8sClient.Update(ctx, api)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			expectGlanceAPIConfig(glanceTest.GlanceSingleConfigMapData,
				"show_image_direct_url=false", "show_multiple_locations=false")
		})
		It("configures keystone_authtoken memcached without TLS", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
			Expect(secretDataMap).ShouldNot(BeNil())
			Expect(secretDataMap.Data).Should(HaveKey("00-config.conf"))
			configData := string(secretDataMap.Data["00-config.conf"])
			cfg, err := ini.Load([]byte(configData))
			Expect(err).ShouldNot(HaveOccurred(), "Should be able to parse config as INI")

			// Without base TLS, keystone_authtoken must use the inet-prefixed
			// (plain listener) server list and must not enable memcache TLS.
			memcachedInstance := infra.GetMemcached(glanceTest.GlanceMemcached)
			section := cfg.Section("keystone_authtoken")
			Expect(section.Key("memcached_servers").String()).Should(
				Equal(memcachedInstance.GetMemcachedServerListWithInetString()))
			Expect(section.HasKey("memcache_tls_enabled")).Should(BeFalse())
			Expect(section.HasKey("memcache_tls_certfile")).Should(BeFalse())
			Expect(section.HasKey("memcache_tls_keyfile")).Should(BeFalse())
			Expect(section.HasKey("memcache_tls_cafile")).Should(BeFalse())
		})
		It("stored the input hash in the Status", func() {
			Eventually(func(g Gomega) {
				glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(glanceAPI.Status.Hash).Should(HaveKeyWithValue("input", Not(BeEmpty())))
			}, timeout, interval).Should(Succeed())
		})
		It("includes region_name in config when KeystoneAPI has region set and endpointID exists", func() {
			const testRegion = "regionTwo"
			// Find the KeystoneAPI created in BeforeEach
			keystoneAPIList := &keystonev1.KeystoneAPIList{}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.List(ctx, keystoneAPIList, client.InNamespace(glanceTest.Instance.Namespace))).Should(Succeed())
				g.Expect(keystoneAPIList.Items).ShouldNot(BeEmpty())
			}, timeout, interval).Should(Succeed())
			keystoneAPIName := types.NamespacedName{
				Namespace: keystoneAPIList.Items[0].Namespace,
				Name:      keystoneAPIList.Items[0].Name,
			}
			// Update KeystoneAPI status to include region
			keystoneAPI := keystone.GetKeystoneAPI(keystoneAPIName)
			keystoneAPI.Status.Region = testRegion
			keystoneAPI.Status.APIEndpoints = map[string]string{
				"internal": "http://keystone-internal-openstack.testing",
				"public":   "http://keystone-public-openstack.testing",
			}
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Status().Update(ctx, keystoneAPI.DeepCopy())).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			// Create a KeystoneEndpoint so that endpointID is available
			// This is needed because Region is only set when endpointID exists
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceSingle)
			DeferCleanup(keystone.DeleteKeystoneEndpoint, glanceTest.GlanceSingle)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)

			// Trigger reconciliation
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)

			secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
			Expect(secretDataMap).ShouldNot(BeNil())
			Expect(secretDataMap.Data).Should(HaveKey("00-config.conf"))
			configData := string(secretDataMap.Data["00-config.conf"])

			// Parse the INI file to properly access sections
			cfg, err := ini.Load([]byte(configData))
			Expect(err).ShouldNot(HaveOccurred(), "Should be able to parse config as INI")

			// Verify region_name in [keystone_authtoken]
			section := cfg.Section("keystone_authtoken")
			Expect(section).ShouldNot(BeNil(), "Should find [keystone_authtoken] section")
			Expect(section.Key("region_name").String()).Should(Equal(testRegion))

			// Verify endpoint_region_name in [oslo_limit]
			section = cfg.Section("oslo_limit")
			Expect(section).ShouldNot(BeNil(), "Should find [oslo_limit] section")
			Expect(section.Key("endpoint_region_name").String()).Should(Equal(testRegion))

			// Verify barbican_region_name in [barbican]
			section = cfg.Section("barbican")
			Expect(section).ShouldNot(BeNil(), "Should find [barbican] section")
			Expect(section.Key("barbican_region_name").String()).Should(Equal(testRegion))
		})
	})
	When("the Secret is created with MTLS memcached", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMTLSMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMTLSMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := GetDefaultGlanceAPISpec(GlanceAPITypeSingle)
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, spec))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
		})
		It("configures keystone_authtoken memcached with TLS and MTLS certs", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
			Expect(secretDataMap).ShouldNot(BeNil())
			Expect(secretDataMap.Data).Should(HaveKey("00-config.conf"))
			configData := string(secretDataMap.Data["00-config.conf"])
			cfg, err := ini.Load([]byte(configData))
			Expect(err).ShouldNot(HaveOccurred(), "Should be able to parse config as INI")

			// With base TLS, keystone_authtoken must use the TLS listener server
			// list, enable memcache TLS, and include the MTLS cert files.
			memcachedInstance := infra.GetMemcached(glanceTest.GlanceMemcached)
			section := cfg.Section("keystone_authtoken")
			Expect(section.Key("memcached_servers").String()).Should(
				Equal(memcachedInstance.GetMemcachedServerListString()))
			Expect(section.Key("memcache_tls_enabled").String()).Should(Equal("true"))
			Expect(section.Key("memcache_tls_certfile").String()).ShouldNot(BeEmpty())
			Expect(section.Key("memcache_tls_keyfile").String()).ShouldNot(BeEmpty())
			Expect(section.Key("memcache_tls_cafile").String()).ShouldNot(BeEmpty())
		})
	})
	When("the Secret is created with quorum queues enabled", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, infra.CreateTransportURLSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName, true))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := GetDefaultGlanceAPISpec(GlanceAPITypeSingle)
			spec["notificationBusSecret"] = glanceTest.RabbitmqSecretName
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, spec))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
		})
		It("generated configs with quorum queue settings", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
			Expect(secretDataMap).ShouldNot(BeNil())
			configData := string(secretDataMap.Data["00-config.conf"])
			Expect(configData).Should(ContainSubstring("rabbit_quorum_queue=true"))
			Expect(configData).Should(ContainSubstring("rabbit_transient_quorum_queue=true"))
			Expect(configData).Should(ContainSubstring("amqp_durable_queues=true"))
		})
	})
	When("quorum queues are enabled dynamically", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, infra.CreateTransportURLSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName, false))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := GetDefaultGlanceAPISpec(GlanceAPITypeSingle)
			spec["notificationBusSecret"] = glanceTest.RabbitmqSecretName
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, spec))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
		})
		It("updates configs when quorum queues are enabled", func() {
			// First verify no quorum queue settings initially
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
			configData := string(secretDataMap.Data["00-config.conf"])
			Expect(configData).ShouldNot(ContainSubstring("rabbit_quorum_queue=true"))

			// Enable quorum queues by updating the secret
			secret := th.GetSecret(types.NamespacedName{Namespace: glanceTest.Instance.Namespace, Name: glanceTest.RabbitmqSecretName})
			_ = k8sClient.Delete(ctx, &secret)
			infra.CreateTransportURLSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName, true)

			// Verify quorum queue settings are now present
			Eventually(func(g Gomega) {
				secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
				configData := string(secretDataMap.Data["00-config.conf"])
				g.Expect(configData).Should(ContainSubstring("rabbit_quorum_queue=true"))
				g.Expect(configData).Should(ContainSubstring("rabbit_transient_quorum_queue=true"))
				g.Expect(configData).Should(ContainSubstring("amqp_durable_queues=true"))
			}, timeout, interval).Should(Succeed())
		})
	})
	Context("GlanceAPI is deployed with S3 backend and TLS is enabled", func() {
		keystoneAPIName := types.NamespacedName{}

		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.PublicCertSecret))
			spec := GetTLSGlanceAPISpec(GlanceAPITypeInternal)
			spec["customServiceConfig"] = GlanceS3Backend
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))

			keystoneAPIName = keystone.CreateKeystoneAPI(glanceTest.GlanceInternal.Namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceInternal)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionTrue,
			)
		})

		It("s3 backend is present in customServiceConfig", func() {
			gapi := GetGlanceAPI(glanceTest.GlanceInternal)
			Expect(gapi.Spec.CustomServiceConfig).Should(ContainSubstring("s3"))
		})

		It("extends customServiceConfig and inject s3_store_cacert", func() {
			Eventually(func(g Gomega) {
				confSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(confSecret).ShouldNot(BeNil())
				g.Expect(confSecret.Data).Should(HaveKey("02-config.conf"))
				conf := string(confSecret.Data["02-config.conf"])
				g.Expect(string(conf)).Should(
					ContainSubstring("s3_store_cacert"))
			}, timeout, interval).Should(Succeed())
		})
	})
	Context("GlanceAPI is deployed with S3 backend and a customServiceConfig override and TLS is enabled", func() {
		keystoneAPIName := types.NamespacedName{}

		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.PublicCertSecret))
			spec := GetTLSGlanceAPISpec(GlanceAPITypeInternal)
			spec["customServiceConfig"] = GlanceS3BackendOverride
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))

			keystoneAPIName = keystone.CreateKeystoneAPI(glanceTest.GlanceInternal.Namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceInternal)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionTrue,
			)
		})

		It("s3 backend is present in customServiceConfig", func() {
			gapi := GetGlanceAPI(glanceTest.GlanceInternal)
			Expect(gapi.Spec.CustomServiceConfig).Should(ContainSubstring("s3"))
		})

		It("does not extend customServiceConfig because the key s3_store_cacert is already present", func() {
			Eventually(func(g Gomega) {
				confSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(confSecret).ShouldNot(BeNil())
				g.Expect(confSecret.Data).Should(HaveKey("02-config.conf"))
				conf := string(confSecret.Data["02-config.conf"])
				g.Expect(string(conf)).Should(
					ContainSubstring("s3_store_cacert = \"\""))
			}, timeout, interval).Should(Succeed())
		})
	})
	Context("GlanceAPI is deployed with S3 backend and TLS is disabled", func() {
		keystoneAPIName := types.NamespacedName{}

		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := CreateGlanceAPISpec(GlanceAPITypeInternal)
			spec["customServiceConfig"] = GlanceS3Backend
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))

			keystoneAPIName = keystone.CreateKeystoneAPI(glanceTest.GlanceInternal.Namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceInternal)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionTrue,
			)
		})

		It("s3 backend is present in customServiceConfig", func() {
			gapi := GetGlanceAPI(glanceTest.GlanceInternal)
			Expect(gapi.Spec.CustomServiceConfig).Should(ContainSubstring("s3"))
		})

		It("does not inject s3_store_cacert param", func() {
			Eventually(func(g Gomega) {
				confSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(confSecret).ShouldNot(BeNil())
				g.Expect(confSecret.Data).Should(HaveKey("02-config.conf"))
				conf := string(confSecret.Data["02-config.conf"])
				g.Expect(string(conf)).Should(Not(
					ContainSubstring("s3_store_cacert")))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("GlanceAPI is deployed with Cinder backend", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			spec := GetDefaultGlanceAPISpec(GlanceAPITypeSplit)
			spec["customServiceConfig"] = GlanceCinderBackend
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceExternal, spec))
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))
		})
		It("waits for Cinder CR to be deployed", func() {
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				glancev1.CinderCondition,
				corev1.ConditionFalse,
			)
			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				glancev1.CinderCondition,
				corev1.ConditionFalse,
			)
		})
		It("updates CinderCondition when a Cinder CR is deployed", func() {
			DeferCleanup(th.DeleteInstance, CreateDefaultCinderInstance(glanceTest.CinderName))
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				glancev1.CinderCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				glancev1.CinderCondition,
				corev1.ConditionTrue,
			)
		})
	})
	When("GlanceAPI is generated by the top-level CR", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, CreateGlanceAPISpec(GlanceAPITypeInternal)))
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceExternal, CreateGlanceAPISpec(GlanceAPITypeExternal)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("creates a StatefulSet for glance-api service - Internal", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			ss := th.GetStatefulSet(glanceTest.GlanceInternalStatefulSet)
			// Check the resulting deployment fields
			Expect(int(*ss.Spec.Replicas)).To(Equal(1))
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(5))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))
			// No file backend in this config: no datadir-check init container
			Expect(ss.Spec.Template.Spec.InitContainers).To(BeEmpty())

			container := ss.Spec.Template.Spec.Containers[1]
			Expect(container.VolumeMounts).To(HaveLen(12))
			Expect(container.Image).To(Equal(glanceTest.ContainerImage))
			Expect(container.LivenessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))
			Expect(container.ReadinessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))
			// Check headlessSvc Name matches with the statefulSet name
			headlessSvc := th.GetService(glanceTest.GlanceInternalStatefulSet)
			Expect(headlessSvc.Name).To(Equal(glanceTest.GlanceInternalStatefulSet.Name))
		})
		It("creates a StatefulSet for glance-api service - External", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceExternalStatefulSet)
			ss := th.GetStatefulSet(glanceTest.GlanceExternalStatefulSet)
			// Check the resulting deployment fields
			Expect(int(*ss.Spec.Replicas)).To(Equal(1))
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(5))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))

			// Check the glance-api container
			container := ss.Spec.Template.Spec.Containers[1]
			Expect(container.VolumeMounts).To(HaveLen(12))
			Expect(container.Image).To(Equal(glanceTest.ContainerImage))
			Expect(container.LivenessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))
			Expect(container.ReadinessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))

			// Check the glance-log container
			container = ss.Spec.Template.Spec.Containers[0]
			Expect(container.VolumeMounts).To(HaveLen(1))
			Expect(container.Image).To(Equal(glanceTest.ContainerImage))

			// Check headlessSvc Name matches with the statefulSet name
			headlessSvc := th.GetService(glanceTest.GlanceExternalStatefulSet)
			Expect(headlessSvc.Name).To(Equal(glanceTest.GlanceExternalStatefulSet.Name))
		})
	})
	When("a GlanceAPI with a file backend is created", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, GetGlanceDefaultSpec(), annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))

			spec := CreateGlanceAPISpec(GlanceAPITypeInternal)
			spec["customServiceConfig"] = GlanceFileBackend
			spec["extraMounts"] = GetExtraMounts()
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))

			spec = CreateGlanceAPISpec(GlanceAPITypeExternal)
			spec["customServiceConfig"] = GlanceFileBackendCustomDatadir
			spec["extraMounts"] = []map[string]any{{
				"name": "file-backend",
				"extraVol": []map[string]any{{
					"propagation": []string{"GlanceAPI"},
					"volumes": []map[string]any{{
						"name": "images",
						"persistentVolumeClaim": map[string]any{
							"claimName": "image-store",
						},
					}},
					"mounts": []map[string]any{{
						"name":      "images",
						"mountPath": GlanceFileBackendMountPath,
						"subPath":   "backend",
					}},
				}},
			}}
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceExternal, spec))

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("adds the datadir-check init container to the StatefulSet", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			ss := th.GetStatefulSet(glanceTest.GlanceInternalStatefulSet)
			Expect(ss.Spec.Template.Spec.InitContainers).To(HaveLen(1))
			init := ss.Spec.Template.Spec.InitContainers[0]
			Expect(init.Name).To(Equal("glance-datadir-check"))
			Expect(init.Image).To(Equal(glanceTest.ContainerImage))
			// the script is executed from the "glance-scripts" Secret volume
			Expect(init.Command).To(Equal([]string{fmt.Sprintf("%s/datadir-check.sh", glance.ScriptMountPath)}))
			// the datadir to check is passed to the script
			Expect(init.Args).To(Equal([]string{glance.DefaultFilesystemStoreDatadir}))
			Expect(init.VolumeMounts).To(ConsistOf(
				corev1.VolumeMount{Name: glance.ServiceName, MountPath: "/var/lib/glance"},
				corev1.VolumeMount{Name: "scripts", MountPath: glance.ScriptMountPath, ReadOnly: true},
			))
			// The API keeps its configuration/credential mounts; the check does not.
			Expect(ss.Spec.Template.Spec.Containers[1].VolumeMounts).To(ContainElement(
				corev1.VolumeMount{Name: GlanceCephExtraMountsSecretName, MountPath: GlanceCephExtraMountsPath, ReadOnly: true},
			))
			// the init container only checks the datadir, so it runs unprivileged
			// as the same user as the glance-api container
			Expect(init.SecurityContext).To(Equal(
				pod.RestrictiveSecurityContext(users.GlanceUID, users.GlanceGID),
			))
		})
		It("passes the configured filesystem_store_datadir to the init container", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceExternalStatefulSet)

			ss := th.GetStatefulSet(glanceTest.GlanceExternalStatefulSet)
			Expect(ss.Spec.Template.Spec.InitContainers).To(HaveLen(1))
			Expect(ss.Spec.Template.Spec.InitContainers[0].Args).To(Equal([]string{
				GlanceFileBackendMountPath + "/images",
			}))
			Expect(ss.Spec.Template.Spec.InitContainers[0].VolumeMounts).To(ConsistOf(
				corev1.VolumeMount{Name: "images", MountPath: GlanceFileBackendMountPath, SubPath: "backend"},
				corev1.VolumeMount{Name: "scripts", MountPath: glance.ScriptMountPath, ReadOnly: true},
			))
		})
		It("renders the datadir-check.sh script into the glance-scripts Secret", func() {
			// Unblock the top-level Glance reconcile (which generates the
			// scripts Secret) by providing the inputs it is waiting for
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.ExpectCondition(
				glanceTest.Instance,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)

			scriptsSecret := th.GetSecret(types.NamespacedName{
				Namespace: glanceTest.Instance.Namespace,
				Name:      "glance-scripts",
			})
			Expect(scriptsSecret.Data).To(HaveKey("datadir-check.sh"))
		})
	})
	When("a GlanceAPI with more than one file backend is created", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, GetGlanceDefaultSpec(), annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))

			// default_backend writes to the default datadir, which lives on the
			// glance volume, second_backend writes to an extraMount
			spec := CreateGlanceAPISpec(GlanceAPITypeInternal)
			spec["customServiceConfig"] = GlanceMultipleFileBackends
			spec["extraMounts"] = []map[string]any{{
				"name": "file-backend",
				"extraVol": []map[string]any{{
					"propagation": []string{"GlanceAPI"},
					"volumes": []map[string]any{{
						"name": "images",
						"persistentVolumeClaim": map[string]any{
							"claimName": "image-store",
						},
					}},
					"mounts": []map[string]any{{
						"name":      "images",
						"mountPath": GlanceFileBackendMountPath,
					}},
				}},
			}}
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("checks the datadir of every file backend", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			ss := th.GetStatefulSet(glanceTest.GlanceInternalStatefulSet)
			// a single init container receives all the datadirs, in
			// enabled_backends order
			Expect(ss.Spec.Template.Spec.InitContainers).To(HaveLen(1))
			init := ss.Spec.Template.Spec.InitContainers[0]
			Expect(init.Args).To(Equal([]string{
				glance.DefaultFilesystemStoreDatadir,
				GlanceFileBackendMountPath + "/images",
			}))
			// both the volumes backing them are mounted
			Expect(init.VolumeMounts).To(ConsistOf(
				corev1.VolumeMount{Name: glance.ServiceName, MountPath: "/var/lib/glance"},
				corev1.VolumeMount{Name: "images", MountPath: GlanceFileBackendMountPath},
				corev1.VolumeMount{Name: "scripts", MountPath: glance.ScriptMountPath, ReadOnly: true},
			))
		})
	})
	When("GlanceAPI is generated by the top-level CR (edge-api)", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceEdge, CreateGlanceAPISpec(GlanceAPITypeEdge)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			th.ExpectCondition(
				glanceTest.GlanceEdge,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("creates a StatefulSet for glance-edge-api service", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceEdgeStatefulSet)
			ss := th.GetStatefulSet(glanceTest.GlanceEdgeStatefulSet)
			// Check the resulting deployment fields
			Expect(int(*ss.Spec.Replicas)).To(Equal(1))
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(5))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))

			container := ss.Spec.Template.Spec.Containers[1]
			Expect(container.VolumeMounts).To(HaveLen(12))
			Expect(container.Image).To(Equal(glanceTest.ContainerImage))
			Expect(container.LivenessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))
			Expect(container.ReadinessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))

			// Check headlessSvc Name matches with the statefulSet name
			headlessSvc := th.GetService(glanceTest.GlanceEdgeStatefulSet)
			Expect(headlessSvc.Name).To(Equal(glanceTest.GlanceEdgeStatefulSet.Name))

			// Check the Internal service exists and follow the usual convention
			internalSvc := th.GetService(glanceTest.GlanceInternalSvc)
			Expect(internalSvc.Name).To(Equal(glanceTest.GlanceInternalSvc.Name))

			// Check the Public service doesn't exist
			th.AssertServiceDoesNotExist(glanceTest.GlanceExternal)
		})
	})
	When("GlanceAPI is generated by the top-level CR (single-api)", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, CreateGlanceAPISpec(GlanceAPITypeSingle)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("creates a StatefulSet for glance-single-api service", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			ss := th.GetStatefulSet(glanceTest.GlanceSingle)
			// Check the resulting deployment fields
			Expect(int(*ss.Spec.Replicas)).To(Equal(1))
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(5))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))

			container := ss.Spec.Template.Spec.Containers[1]
			Expect(container.VolumeMounts).To(HaveLen(12))
			Expect(container.Image).To(Equal(glanceTest.ContainerImage))
			Expect(container.LivenessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))
			Expect(container.ReadinessProbe.HTTPGet.Port.IntVal).To(Equal(int32(9292)))

			// Check headlessSvc Name matches with the statefulSet name
			headlessSvc := th.GetService(glanceTest.GlanceSingle)
			Expect(headlessSvc.Name).To(Equal(glanceTest.GlanceSingle.Name))
		})
	})
	When("the StatefulSet has at least one Replica ready - External", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceExternal, CreateGlanceAPISpec(GlanceAPITypeExternal)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.GlanceExternal.Namespace))
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceExternal)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceExternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceExternalStatefulSet)
		})
		It("reports that StatefulSet is ready", func() {
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.DeploymentReadyCondition,
				corev1.ConditionTrue,
			)
			// StatefulSet is Ready, check the actual ReadyCount is > 0
			glanceAPI := GetGlanceAPI(glanceTest.GlanceExternal)
			Expect(glanceAPI.Status.ReadyCount).To(BeNumerically(">", 0))
		})
		It("exposes the service", func() {
			apiInstance := th.GetService(glanceTest.GlancePublicSvc)
			Expect(apiInstance.Name).To(Equal(glanceTest.GlancePublicSvc.Name))
			Expect(apiInstance.Labels["service"]).To(Equal("glance"))
			Expect(apiInstance.Spec.Ports).To(HaveLen(1))
			Expect(apiInstance.Spec.Ports[0].Name).To(Equal("public"))
		})
		It("creates KeystoneEndpoint", func() {
			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceExternal)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("public", "http://glance-default-public."+glanceTest.Instance.Namespace+".svc:9292"))
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})
	})
	When("the StatefulSet has at least one Replica ready - Internal", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, CreateGlanceAPISpec(GlanceAPITypeInternal)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.GlanceInternal.Namespace))
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceInternal)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
		})
		It("reports that StatefulSet is ready", func() {
			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.DeploymentReadyCondition,
				corev1.ConditionTrue,
			)
			// StatefulSet is Ready, check the actual ReadyCount is > 0
			glanceAPI := GetGlanceAPI(glanceTest.GlanceInternal)
			Expect(glanceAPI.Status.ReadyCount).To(BeNumerically(">", 0))
		})
		It("exposes the service - Internal", func() {
			apiInstance := th.GetService(glanceTest.GlanceInternalSvc)
			Expect(apiInstance.Name).To(Equal(glanceTest.GlanceInternalSvc.Name))
			Expect(apiInstance.Labels["service"]).To(Equal("glance"))
			Expect(apiInstance.Spec.Ports).To(HaveLen(1))
			Expect(apiInstance.Spec.Ports[0].Name).To(Equal("internal"))
		})
		It("creates KeystoneEndpoint - Internal", func() {
			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceInternal)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("internal", "http://glance-default-internal."+glanceTest.Instance.Namespace+".svc:9292"))
			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})
	})
	When("the StatefulSet has at least one Replica ready - Single", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, CreateGlanceAPISpec(GlanceAPITypeSingle)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.GlanceSingle.Namespace))
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceSingle)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
		})
		It("reports that StatefulSet is ready", func() {
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.DeploymentReadyCondition,
				corev1.ConditionTrue,
			)
			// StatefulSet is Ready, check the actual ReadyCount is > 0
			glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
			Expect(glanceAPI.Status.ReadyCount).To(BeNumerically(">", 0))
		})
		It("exposes the service", func() {
			apiInstance := th.GetService(glanceTest.GlanceInternalSvc)
			Expect(apiInstance.Name).To(Equal(glanceTest.GlanceInternalSvc.Name))
			Expect(apiInstance.Labels["service"]).To(Equal("glance"))
			Expect(apiInstance.Spec.Ports).To(HaveLen(1))
			Expect(apiInstance.Spec.Ports[0].Name).To(Equal("internal"))
		})
		It("creates KeystoneEndpoint", func() {
			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceSingle)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("internal", "http://glance-default-internal."+glanceTest.Instance.Namespace+".svc:9292"))
			Expect(endpoints).To(HaveKeyWithValue("public", "http://glance-default-public."+glanceTest.Instance.Namespace+".svc:9292"))
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})
	})
	When("A GlanceAPI is created with service override", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := CreateGlanceAPISpec(GlanceAPITypeInternal)
			serviceOverride := map[string]any{}
			serviceOverride["internal"] = map[string]any{
				"endpoint": "internal",
				"metadata": map[string]map[string]string{
					"annotations": {
						"metallb.universe.tf/address-pool":    "osp-internalapi",
						"metallb.universe.tf/allow-shared-ip": "osp-internalapi",
						"metallb.universe.tf/loadBalancerIPs": "internal-lb-ip-1,internal-lb-ip-2",
					},
					"labels": {
						"internal": "true",
						"service":  "glance",
					},
				},
				"spec": map[string]any{
					"type": "LoadBalancer",
				},
			}

			spec["override"] = map[string]any{
				"service": serviceOverride,
			}
			glance := CreateGlanceAPI(glanceTest.GlanceInternal, spec)
			th.SimulateLoadBalancerServiceIP(glanceTest.GlanceInternalSvc)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.GlanceInternal.Namespace))
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
			DeferCleanup(th.DeleteInstance, glance)
		})
		It("creates KeystoneEndpoint", func() {
			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceInternal)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("internal", "http://glance-default-internal."+glanceTest.GlanceInternal.Namespace+".svc:9292"))
			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("creates LoadBalancer service", func() {
			// As the internal endpoint is configured in service overrides it
			// gets a LoadBalancer Service with annotations
			service := th.GetService(glanceTest.GlanceInternalSvc)
			Expect(service.Name).To(Equal(glanceTest.GlanceInternalSvc.Name))
			Expect(service.Spec.Ports).To(HaveLen(1))
			Expect(service.Spec.Ports[0].Name).To(Equal("internal"))
			Expect(service.Annotations).To(
				HaveKeyWithValue(commonservice.AnnotationHostnameKey, fmt.Sprintf("%s.%s.svc", service.Name, service.Namespace)))
			Expect(service.Annotations).To(
				HaveKeyWithValue("metallb.universe.tf/address-pool", "osp-internalapi"))
			Expect(service.Annotations).To(
				HaveKeyWithValue("metallb.universe.tf/allow-shared-ip", "osp-internalapi"))
			Expect(service.Annotations).To(
				HaveKeyWithValue("metallb.universe.tf/loadBalancerIPs", "internal-lb-ip-1,internal-lb-ip-2"))

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.CreateServiceReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("uses an internal endpointURL for the vhost while keeping the in-cluster LoadBalancer DNS hostname annotation", func() {
			endpointURL := "http://glance-internal.example.test:9292"
			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				override := api.Spec.Override.Service[commonservice.EndpointInternal]
				override.EndpointURL = &endpointURL
				api.Spec.Override.Service[commonservice.EndpointInternal] = override
				g.Expect(k8sClient.Update(ctx, api)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				svc := th.GetService(glanceTest.GlanceInternalSvc)
				g.Expect(svc.Annotations).To(HaveKeyWithValue(commonservice.AnnotationHostnameKey,
					fmt.Sprintf("%s.%s.svc", svc.Name, svc.Namespace)))
				g.Expect(keystone.GetKeystoneEndpoint(glanceTest.GlanceInternal).Spec.Endpoints).To(
					HaveKeyWithValue("internal", endpointURL))
				config := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				configData := string(config.Data["10-glance-wsgi.conf"])
				g.Expect(configData).To(ContainSubstring("ServerName glance-internal.example.test"))
				g.Expect(configData).To(ContainSubstring(
					"ServerAlias glance-internal." + glanceTest.GlanceInternal.Namespace + ".svc"))
				g.Expect(configData).To(ContainSubstring(fmt.Sprintf(
					"ServerAlias glance-internal.%s.svc.%s",
					glanceTest.GlanceInternal.Namespace, clusterdns.GetDNSClusterDomain())))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				override := api.Spec.Override.Service[commonservice.EndpointInternal]
				override.EndpointURL = nil
				api.Spec.Override.Service[commonservice.EndpointInternal] = override
				g.Expect(k8sClient.Update(ctx, api)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				svc := th.GetService(glanceTest.GlanceInternalSvc)
				g.Expect(svc.Annotations).To(HaveKeyWithValue(commonservice.AnnotationHostnameKey,
					fmt.Sprintf("%s.%s.svc", svc.Name, svc.Namespace)))
				g.Expect(keystone.GetKeystoneEndpoint(glanceTest.GlanceInternal).Spec.Endpoints).To(
					HaveKeyWithValue("internal", fmt.Sprintf("http://%s.%s.svc:9292", svc.Name, svc.Namespace)))
				config := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(string(config.Data["10-glance-wsgi.conf"])).To(ContainSubstring(
					"ServerName glance-internal." + glanceTest.GlanceInternal.Namespace + ".svc"))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("A GlanceAPI is created with service override endpointURL set", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := CreateGlanceAPISpec(GlanceAPITypeSingle)
			serviceOverride := map[string]any{}
			serviceOverride["public"] = map[string]any{
				"endpoint":    "public",
				"endpointURL": "http://glance-openstack.apps-crc.testing",
				"spec": map[string]any{
					"type": "LoadBalancer",
				},
			}
			spec["override"] = map[string]any{
				"service": serviceOverride,
			}
			glance := CreateGlanceAPI(glanceTest.GlanceSingle, spec)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.GlanceSingle.Namespace))
			th.SimulateLoadBalancerServiceIP(glanceTest.GlancePublicSvc)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			DeferCleanup(th.DeleteInstance, glance)
		})
		It("creates KeystoneEndpoint", func() {
			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceSingle)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("public", "http://glance-openstack.apps-crc.testing"))
			Expect(endpoints).To(HaveKeyWithValue(
				"internal",
				"http://glance-default-internal."+glanceTest.Instance.Namespace+".svc:9292",
			))

			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("renders the custom public vhost and cluster FQDN aliases for both endpoints", func() {
			Eventually(func(g Gomega) {
				configSecret := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
				g.Expect(configSecret).NotTo(BeNil())
				g.Expect(configSecret.Data).To(HaveKey("10-glance-wsgi.conf"))
				configData := string(configSecret.Data["10-glance-wsgi.conf"])
				g.Expect(configData).To(ContainSubstring("ServerName glance-openstack.apps-crc.testing"))
				g.Expect(configData).To(ContainSubstring(
					"ServerAlias " + glanceTest.GlancePublicSvc.Name + "." + glanceTest.GlancePublicSvc.Namespace + ".svc"))
				g.Expect(configData).To(ContainSubstring("ServerName glance-internal." + glanceTest.Instance.Namespace + ".svc"))
				g.Expect(configData).To(ContainSubstring(
					"ServerAlias glance-public." + glanceTest.Instance.Namespace + ".svc"))
				g.Expect(configData).To(ContainSubstring(fmt.Sprintf(
					"ServerAlias glance-public.%s.svc.%s",
					glanceTest.Instance.Namespace, clusterdns.GetDNSClusterDomain())))
				g.Expect(configData).To(ContainSubstring(fmt.Sprintf(
					"ServerAlias glance-internal.%s.svc.%s",
					glanceTest.Instance.Namespace, clusterdns.GetDNSClusterDomain())))
				g.Expect(configData).To(ContainSubstring(
					"ServerAlias " + glanceTest.GlanceSingle.Name + "." + glanceTest.GlanceSingle.Namespace + ".svc"))
			}, timeout, interval).Should(Succeed())
		})
		It("does not set the dnsmasq hostname annotation on the public LoadBalancer Service and keeps its object name", func() {
			publicService := th.GetService(glanceTest.GlancePublicSvc)
			Expect(publicService.Name).To(Equal(glanceTest.GlancePublicSvc.Name))
			Expect(publicService.Spec.Ports).To(HaveLen(1))
			Expect(publicService.Spec.Ports[0].Name).To(Equal("public"))
			Expect(publicService.Annotations).NotTo(HaveKey(commonservice.AnnotationHostnameKey))
		})

		It("drops a stale dnsmasq hostname annotation when the public Service becomes ClusterIP", func() {
			// simulate a registration left on the public LoadBalancer by a previous release
			Eventually(func(g Gomega) {
				svc := th.GetService(glanceTest.GlancePublicSvc)
				svc.Annotations[commonservice.AnnotationHostnameKey] = "glance-public.stale.svc"
				g.Expect(k8sClient.Update(ctx, svc)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceSingle)
				override := api.Spec.Override.Service[commonservice.EndpointPublic]
				override.Spec = nil
				api.Spec.Override.Service[commonservice.EndpointPublic] = override
				g.Expect(k8sClient.Update(ctx, api)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				svc := th.GetService(glanceTest.GlancePublicSvc)
				g.Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
				g.Expect(svc.Annotations).NotTo(HaveKey(commonservice.AnnotationHostnameKey))
			}, timeout, interval).Should(Succeed())
		})

		It("does not set the dnsmasq hostname annotation on a public LoadBalancer without endpointURL", func() {
			apiName := "no-url"
			noURLSpec := CreateGlanceAPISpec(GlanceAPITypeSingle)
			noURLSpec["name"] = apiName
			noURLSpec["override"] = map[string]any{
				"service": map[string]any{
					"public": map[string]any{
						"endpoint": "public",
						"spec":     map[string]any{"type": "LoadBalancer"},
					},
				},
			}
			noURLAPI := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "glance.openstack.org/v1beta1",
				"kind":       "GlanceAPI",
				"metadata": map[string]any{
					"name":      "glance-" + apiName,
					"namespace": glanceTest.GlanceSingle.Namespace,
					"labels":    map[string]any{"api-name": apiName},
				},
				"spec": noURLSpec,
			}}
			Expect(k8sClient.Create(ctx, noURLAPI)).To(Succeed())
			DeferCleanup(k8sClient.Delete, ctx, noURLAPI)

			serviceName := types.NamespacedName{
				Name:      fmt.Sprintf("%s-%s-public", glance.ServiceName, apiName),
				Namespace: glanceTest.GlanceSingle.Namespace,
			}
			Eventually(func(g Gomega) {
				publicService := &corev1.Service{}
				g.Expect(k8sClient.Get(ctx, serviceName, publicService)).To(Succeed())
				g.Expect(publicService.Annotations).NotTo(HaveKey(commonservice.AnnotationHostnameKey))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("A split GlanceAPI with TLS is generated by the top-level CR", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			mariadb.SimulateMariaDBTLSDatabaseCompleted(glanceTest.GlanceDatabaseName)

			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.PublicCertSecret))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, GetTLSGlanceAPISpec(GlanceAPITypeInternal)))
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceExternal, GetTLSGlanceAPISpec(GlanceAPITypeExternal)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceExternal)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("creates a StatefulSet for glance-api service with TLS certs attached - Internal", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			ss := th.GetStatefulSet(glanceTest.GlanceInternalStatefulSet)
			// Check the resulting deployment fields
			Expect(int(*ss.Spec.Replicas)).To(Equal(1))
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(7))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))

			// cert deployment volumes
			th.AssertVolumeExists(glanceTest.CABundleSecret.Name, ss.Spec.Template.Spec.Volumes)
			th.AssertVolumeExists(glanceTest.InternalCertSecret.Name, ss.Spec.Template.Spec.Volumes)
			Expect(ss.Spec.Template.Spec.Volumes).ToNot(ContainElement(HaveField("Name", glanceTest.PublicCertSecret.Name)))

			// svc container ca cert
			svcContainer := ss.Spec.Template.Spec.Containers[1]
			th.AssertVolumeMountPathExists(glanceTest.CABundleSecret.Name, "", "tls-ca-bundle.pem", svcContainer.VolumeMounts)

			// httpd container certs
			httpdProxyContainer := ss.Spec.Template.Spec.Containers[1]
			th.AssertVolumeMountPathExists(glanceTest.InternalCertSecret.Name, "", "tls.key", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.InternalCertSecret.Name, "", "tls.crt", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.CABundleSecret.Name, "", "tls-ca-bundle.pem", httpdProxyContainer.VolumeMounts)

			Expect(httpdProxyContainer.ReadinessProbe.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))
			Expect(httpdProxyContainer.LivenessProbe.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))
		})
		It("creates a StatefulSet for glance-api service with TLS certs attached - External", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceExternalStatefulSet)
			ss := th.GetStatefulSet(glanceTest.GlanceExternalStatefulSet)
			// Check the resulting deployment fields
			Expect(int(*ss.Spec.Replicas)).To(Equal(1))
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(7))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))

			// cert deployment volumes
			th.AssertVolumeExists(glanceTest.CABundleSecret.Name, ss.Spec.Template.Spec.Volumes)
			th.AssertVolumeExists(glanceTest.PublicCertSecret.Name, ss.Spec.Template.Spec.Volumes)
			Expect(ss.Spec.Template.Spec.Volumes).ToNot(ContainElement(HaveField("Name", glanceTest.InternalCertSecret.Name)))

			// svc container ca cert
			svcContainer := ss.Spec.Template.Spec.Containers[1]
			th.AssertVolumeMountPathExists(glanceTest.CABundleSecret.Name, "", "tls-ca-bundle.pem", svcContainer.VolumeMounts)

			// httpd container certs
			httpdProxyContainer := ss.Spec.Template.Spec.Containers[1]
			th.AssertVolumeMountPathExists(glanceTest.PublicCertSecret.Name, "", "tls.key", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.PublicCertSecret.Name, "", "tls.crt", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.CABundleSecret.Name, "", "tls-ca-bundle.pem", httpdProxyContainer.VolumeMounts)

			Expect(httpdProxyContainer.ReadinessProbe.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))
			Expect(httpdProxyContainer.LivenessProbe.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))
		})

		It("TLS Endpoints are created", func() {
			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceExternal)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("public", "https://glance-default-public."+glanceTest.Instance.Namespace+".svc:9292"))
			th.ExpectCondition(
				glanceTest.GlanceExternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)

			keystoneEndpoint = keystone.GetKeystoneEndpoint(glanceTest.GlanceInternal)
			endpoints = keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("internal", "https://glance-default-internal."+glanceTest.Instance.Namespace+".svc:9292"))
			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})
	})
	When("A single GlanceAPI with TLS is generated by the top-level CR (single-api)", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			mariadb.SimulateMariaDBTLSDatabaseCompleted(glanceTest.GlanceDatabaseName)

			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceSingle, GetTLSGlanceAPISpec(GlanceAPITypeSingle)))
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
		})

		It("reports that the CA secret is missing", func() {
			th.ExpectConditionWithDetails(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.TLSInputReadyCondition,
				corev1.ConditionFalse,
				condition.ErrorReason,
				fmt.Sprintf("TLSInput is missing: %s", CABundleSecretName),
			)
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
		})

		It("reports that the internal cert secret is missing", func() {
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			th.ExpectConditionWithDetails(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.TLSInputReadyCondition,
				corev1.ConditionFalse,
				condition.RequestedReason,
				fmt.Sprintf("TLSInput is missing: secrets \"%s in namespace %s\" not found",
					glanceTest.InternalCertSecret.Name, glanceTest.InternalCertSecret.Namespace),
			)
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
		})

		It("reports that the public cert secret is missing", func() {
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			th.ExpectConditionWithDetails(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.TLSInputReadyCondition,
				corev1.ConditionFalse,
				condition.RequestedReason,
				fmt.Sprintf("TLSInput is missing: secrets \"%s in namespace %s\" not found",
					glanceTest.PublicCertSecret.Name, glanceTest.PublicCertSecret.Namespace),
			)
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ReadyCondition,
				corev1.ConditionFalse,
			)
		})

		It("creates a StatefulSet for glance-api service with TLS certs attached", func() {
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.PublicCertSecret))
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)

			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)

			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.TLSInputReadyCondition,
				corev1.ConditionTrue,
			)

			ss := th.GetStatefulSet(glanceTest.GlanceSingle)
			// Check the resulting deployment fields
			Expect(int(*ss.Spec.Replicas)).To(Equal(1))
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(8))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))

			// cert deployment volumes
			th.AssertVolumeExists(glanceTest.CABundleSecret.Name, ss.Spec.Template.Spec.Volumes)
			th.AssertVolumeExists(glanceTest.InternalCertSecret.Name, ss.Spec.Template.Spec.Volumes)
			th.AssertVolumeExists(glanceTest.PublicCertSecret.Name, ss.Spec.Template.Spec.Volumes)

			// svc container ca cert
			svcContainer := ss.Spec.Template.Spec.Containers[1]
			th.AssertVolumeMountPathExists(glanceTest.CABundleSecret.Name, "", "tls-ca-bundle.pem", svcContainer.VolumeMounts)

			// httpd container certs
			httpdProxyContainer := ss.Spec.Template.Spec.Containers[1]
			th.AssertVolumeMountPathExists(glanceTest.InternalCertSecret.Name, "", "tls.key", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.InternalCertSecret.Name, "", "tls.crt", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.PublicCertSecret.Name, "", "tls.key", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.PublicCertSecret.Name, "", "tls.crt", httpdProxyContainer.VolumeMounts)
			th.AssertVolumeMountPathExists(glanceTest.CABundleSecret.Name, "", "tls-ca-bundle.pem", httpdProxyContainer.VolumeMounts)

			Expect(httpdProxyContainer.ReadinessProbe.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))
			Expect(httpdProxyContainer.LivenessProbe.HTTPGet.Scheme).To(Equal(corev1.URISchemeHTTPS))

			secretDataMap := th.GetSecret(glanceTest.GlanceSingleConfigMapData)
			Expect(secretDataMap).ShouldNot(BeNil())
			myCnf := secretDataMap.Data["my.cnf"]
			Expect(myCnf).To(
				ContainSubstring("[client]\nssl-ca=/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem\nssl=1"))
		})

		It("TLS Endpoints are created", func() {
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.PublicCertSecret))
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)

			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.ServiceConfigReadyCondition,
				corev1.ConditionTrue,
			)

			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.TLSInputReadyCondition,
				corev1.ConditionTrue,
			)

			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceSingle)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("public", "https://glance-default-public."+glanceTest.Instance.Namespace+".svc:9292"))
			Expect(endpoints).To(HaveKeyWithValue("internal", "https://glance-default-internal."+glanceTest.Instance.Namespace+".svc:9292"))
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})

		It("reconfigures the glance pods when CA changes", func() {
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.PublicCertSecret))
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)

			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.TLSInputReadyCondition,
				corev1.ConditionTrue,
			)

			// Grab the current config hash
			apiOriginalHash := GetEnvVarValue(
				th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.Containers[0].Env, "CONFIG_HASH", "")
			Expect(apiOriginalHash).NotTo(BeEmpty())

			// Change the content of the CA secret
			th.UpdateSecret(glanceTest.CABundleSecret, "tls-ca-bundle.pem", []byte("DifferentCAData"))

			// Assert that the deployment is updated
			Eventually(func(g Gomega) {
				newHash := GetEnvVarValue(
					th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.Containers[0].Env, "CONFIG_HASH", "")
				g.Expect(newHash).NotTo(BeEmpty())
				g.Expect(newHash).NotTo(Equal(apiOriginalHash))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("A GlanceAPI with TLS is created with service override endpointURL", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			DeferCleanup(k8sClient.Delete, ctx, th.CreateCABundleSecret(glanceTest.CABundleSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.InternalCertSecret))
			DeferCleanup(k8sClient.Delete, ctx, th.CreateCertSecret(glanceTest.PublicCertSecret))
			spec := GetTLSGlanceAPISpec(GlanceAPITypeSingle)
			serviceOverride := map[string]any{}
			serviceOverride["public"] = map[string]any{
				"endpoint":    "public",
				"endpointURL": "https://glance-openstack.apps-crc.testing",
			}
			spec["override"] = map[string]any{
				"service": serviceOverride,
			}
			glance := CreateGlanceAPI(glanceTest.GlanceSingle, spec)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.GlanceSingle.Namespace))
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			DeferCleanup(th.DeleteInstance, glance)
		})
		It("creates KeystoneEndpoint", func() {
			keystoneEndpoint := keystone.GetKeystoneEndpoint(glanceTest.GlanceSingle)
			endpoints := keystoneEndpoint.Spec.Endpoints
			Expect(endpoints).To(HaveKeyWithValue("public", "https://glance-openstack.apps-crc.testing"))
			Expect(endpoints).To(HaveKeyWithValue("internal", "https://glance-default-internal."+glanceTest.Instance.Namespace+".svc:9292"))

			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.TLSInputReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				glanceTest.GlanceSingle,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.KeystoneEndpointReadyCondition,
				corev1.ConditionTrue,
			)
		})
		It("keeps the default vhost ServerName when the public endpointURL is set without a LoadBalancer (Route)", func() {
			Eventually(func(g Gomega) {
				configData := string(th.GetSecret(glanceTest.GlanceSingleConfigMapData).Data["10-glance-wsgi.conf"])
				// the router sends no SNI, so the route host must not be a ServerName
				g.Expect(configData).NotTo(ContainSubstring("glance-openstack.apps-crc.testing"))
				g.Expect(configData).To(ContainSubstring("ServerName glance-public." + glanceTest.Instance.Namespace + ".svc"))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("GlanceAPI instance overrides a topology", func() {
		var topologyRefAlt *topologyv1.TopoRef
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))

			// Create Test Topologies
			for _, t := range glanceTest.GlanceAPITopologies {
				// Build the topology Spec
				topologySpec, _ := GetSampleTopologySpec(t.Name)
				infra.CreateTopology(t, topologySpec)
			}
			// Define the two topology references used in this test
			topologyRefAlt = &topologyv1.TopoRef{
				Name:      glanceTest.GlanceAPITopologies[1].Name,
				Namespace: glanceTest.GlanceAPITopologies[1].Namespace,
			}

			rawSpec := CreateGlanceAPIWithTopologySpec()
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, rawSpec, annotations))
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
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystoneAPI := keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPI)
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
		})

		It("Checks the Topology has been applied to the resulting StatefulSets", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			Eventually(func(g Gomega) {
				glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(glanceAPI.Status.LastAppliedTopology).ShouldNot(BeNil())
				g.Expect(glanceAPI.Status.LastAppliedTopology).To(Equal(topologyRefAlt))
			}, timeout, interval).Should(Succeed())
			// Check the statefulSet has a default TopologySpreadConstraints and no Affinity
			// TopologySpreadConstraints is part of the sample Topology used to test Glance,
			// and is referenced using the Topology CR passed to the GlanceAPI
			Eventually(func(g Gomega) {
				ss := th.GetStatefulSet(glanceTest.GlanceSingle)
				_, topologySpecObj := GetSampleTopologySpec(topologyRefAlt.Name)
				// Check the resulting deployment fields
				g.Expect(ss.Spec.Template.Spec.Affinity).To(BeNil())
				g.Expect(ss.Spec.Template.Spec.TopologySpreadConstraints).ToNot(BeNil())
				g.Expect(ss.Spec.Template.Spec.TopologySpreadConstraints).To(Equal(topologySpecObj))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				tp := infra.GetTopology(types.NamespacedName{
					Name:      topologyRefAlt.Name,
					Namespace: topologyRefAlt.Namespace,
				})
				finalizers := tp.GetFinalizers()
				g.Expect(finalizers).To(HaveLen(1))
				glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(finalizers).To(ContainElement(
					fmt.Sprintf("openstack.org/glanceapi-%s", glanceAPI.APIName())))
			}, timeout, interval).Should(Succeed())
		})
	})
	Context("GlanceAPI is fully deployed", func() {
		keystoneAPIName := types.NamespacedName{}

		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceTest.Instance))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceName.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))

			spec := CreateGlanceAPISpec(GlanceAPITypeInternal)
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))

			keystoneAPIName = keystone.CreateKeystoneAPI(glanceTest.GlanceInternal.Namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPIName)
			keystone.CreateKeystoneEndpoint(glanceTest.GlanceInternal)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)

			th.ExpectCondition(
				glanceTest.GlanceInternal,
				ConditionGetterFunc(GlanceAPIConditionGetter),
				condition.DeploymentReadyCondition,
				corev1.ConditionTrue,
			)
		})

		It("updates the KeystoneAuthURL if keystone internal endpoint changes", func() {
			newInternalEndpoint := "https://keystone-internal"

			keystone.UpdateKeystoneAPIEndpoint(keystoneAPIName, "internal", newInternalEndpoint)
			logger.Info("Reconfigured")

			Eventually(func(g Gomega) {
				confSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(confSecret).ShouldNot(BeNil())

				conf := string(confSecret.Data["00-config.conf"])
				g.Expect(string(conf)).Should(
					ContainSubstring("auth_url=%s", newInternalEndpoint))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("An ApplicationCredential is created for Glance", func() {
		var (
			acName       string
			acSecretName string
		)
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceSecret(glanceTest.Instance.Namespace, ACTestServicePasswordSecret))
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(glanceTest.Instance.Namespace, MemcachedInstance, memcachedv1.MemcachedSpec{}))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)

			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					glanceTest.GlanceDatabaseName.Name,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}}}))
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)

			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))

			acName = fmt.Sprintf("ac-%s", glance.ServiceName)
			acSecretName = acName + "-secret"
			DeferCleanup(k8sClient.Delete, ctx, CreateACSecret(glanceTest.Instance.Namespace, acSecretName))

			// Create AC CR using helper
			ac := GetDefaultGlanceAC(glanceTest.Instance.Namespace, acName)
			DeferCleanup(k8sClient.Delete, ctx, ac)
			Expect(k8sClient.Create(ctx, ac)).To(Succeed())

			// Simulate AC controller updating the status
			fetched := &keystonev1.KeystoneApplicationCredential{}
			key := types.NamespacedName{Namespace: ac.Namespace, Name: ac.Name}
			Expect(k8sClient.Get(ctx, key, fetched)).To(Succeed())

			fetched.Status.SecretName = acSecretName
			now := metav1.Now()
			readyCond := condition.Condition{
				Type:               condition.ReadyCondition,
				Status:             corev1.ConditionTrue,
				Reason:             condition.ReadyReason,
				Message:            condition.ReadyMessage,
				LastTransitionTime: now,
			}
			fetched.Status.Conditions = condition.Conditions{readyCond}
			Expect(k8sClient.Status().Update(ctx, fetched)).To(Succeed())

			// Create standalone GlanceAPI CR with AC secret using helper
			spec := GetGlanceAPISpecWithAC(GlanceAPITypeInternal, acSecretName)
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))

			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
		})

		It("should render ApplicationCredential auth in 00-config.conf", func() {
			// Wait for the config to be generated and updated with AC auth
			Eventually(func(g Gomega) {
				cfgSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(cfgSecret).NotTo(BeNil())

				conf := string(cfgSecret.Data["00-config.conf"])

				// AC auth is configured
				g.Expect(conf).To(ContainSubstring("auth_type = v3applicationcredential"))
				g.Expect(conf).To(ContainSubstring("application_credential_id = test-ac-id"))
				g.Expect(conf).To(ContainSubstring("application_credential_secret = test-ac-secret"))

				// Password auth fields should not be present
				g.Expect(conf).NotTo(ContainSubstring("auth_type = password"))
				g.Expect(conf).NotTo(ContainSubstring("username = glance"))
				g.Expect(conf).NotTo(ContainSubstring("project_name = service"))
			}, timeout, interval).Should(Succeed())
		})

		It("should update config when AC secret is updated", func() {
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)

			// Wait for initial AC config
			Eventually(func(g Gomega) {
				cfgSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(cfgSecret).NotTo(BeNil())
				conf := string(cfgSecret.Data["00-config.conf"])
				g.Expect(conf).To(ContainSubstring("application_credential_id = test-ac-id"))
			}, timeout, interval).Should(Succeed())

			// Update the AC secret with new values
			secret := th.GetSecret(types.NamespacedName{
				Namespace: glanceTest.Instance.Namespace,
				Name:      acSecretName,
			})
			secret.Data[keystonev1.ACIDSecretKey] = []byte("updated-ac-id")
			secret.Data[keystonev1.ACSecretSecretKey] = []byte("updated-ac-secret")
			Expect(k8sClient.Update(ctx, &secret)).Should(Succeed())

			// Wait for GlanceAPI ServiceConfig update
			Eventually(func(_ Gomega) {
				th.ExpectCondition(
					glanceTest.GlanceInternal,
					ConditionGetterFunc(GlanceAPIConditionGetter),
					condition.InputReadyCondition,
					corev1.ConditionTrue,
				)
			}, timeout, interval).Should(Succeed())

			// Verify config is updated with new values
			Eventually(func(g Gomega) {
				cfgSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(cfgSecret).NotTo(BeNil())
				conf := string(cfgSecret.Data["00-config.conf"])
				g.Expect(conf).To(ContainSubstring("application_credential_id = updated-ac-id"))
				g.Expect(conf).To(ContainSubstring("application_credential_secret = updated-ac-secret"))
			}, timeout, interval).Should(Succeed())
		})

		It("should fallback to password auth when AC is removed", func() {
			// Wait for initial AC config
			Eventually(func(g Gomega) {
				cfgSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(cfgSecret).NotTo(BeNil())
				conf := string(cfgSecret.Data["00-config.conf"])
				g.Expect(conf).To(ContainSubstring("auth_type = v3applicationcredential"))
			}, timeout, interval).Should(Succeed())

			// Remove AC secret reference from GlanceAPI CR
			Eventually(func(g Gomega) {
				glanceAPIInstance := GetGlanceAPI(glanceTest.GlanceInternal)
				glanceAPIInstance.Spec.Auth.ApplicationCredentialSecret = ""
				g.Expect(k8sClient.Update(ctx, glanceAPIInstance)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			// Wait for GlanceAPI ServiceConfig update
			Eventually(func(_ Gomega) {
				th.ExpectCondition(
					glanceTest.GlanceInternal,
					ConditionGetterFunc(GlanceAPIConditionGetter),
					condition.InputReadyCondition,
					corev1.ConditionTrue,
				)
			}, timeout, interval).Should(Succeed())

			// Verify config falls back to password auth
			Eventually(func(g Gomega) {
				cfgSecret := th.GetSecret(glanceTest.GlanceInternalConfigMapData)
				g.Expect(cfgSecret).NotTo(BeNil())
				conf := string(cfgSecret.Data["00-config.conf"])
				g.Expect(conf).To(ContainSubstring("auth_type = password"))
				g.Expect(conf).To(ContainSubstring("username = glance"))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("ApplicationCredential consumer finalizer is managed", func() {
		var acSecretName string

		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceSecret(glanceTest.Instance.Namespace, ACTestServicePasswordSecret))
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(glanceTest.Instance.Namespace, MemcachedInstance, memcachedv1.MemcachedSpec{}))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					glanceTest.GlanceDatabaseName.Name,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}}}))
			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))

			acSecretName = "ac-glance-a1b2c-secret" //nolint:gosec // G101
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				},
				Data: map[string][]byte{
					keystonev1.ACIDSecretKey:     []byte("a1b2ctest-ac-id"),
					keystonev1.ACSecretSecretKey: []byte("test-ac-secret"),
				},
			}
			DeferCleanup(k8sClient.Delete, ctx, secret)
			Expect(k8sClient.Create(ctx, secret)).To(Succeed())

			spec := GetGlanceAPISpecWithAC(GlanceAPITypeInternal, acSecretName)
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
		})

		It("should add the consumer finalizer to the AC secret", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"))
			}, timeout, interval).Should(Succeed())
		})

		It("should track the consumed AC secret in status", func() {
			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				g.Expect(api.Status.ApplicationCredentialSecret).To(Equal(acSecretName))
			}, timeout, interval).Should(Succeed())
		})

		It("should move the finalizer from the old to the new secret on rotation", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
				keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				g.Expect(api.Status.Conditions.IsTrue(condition.ReadyCondition)).To(BeTrue())
			}, timeout, interval).Should(Succeed())

			newACSecretName := "ac-glance-x9y8z-secret" //nolint:gosec // G101
			newSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: glanceTest.Instance.Namespace,
					Name:      newACSecretName,
				},
				Data: map[string][]byte{
					keystonev1.ACIDSecretKey:     []byte("x9y8zrotated-ac-id"),
					keystonev1.ACSecretSecretKey: []byte("rotated-ac-secret"),
				},
			}
			DeferCleanup(k8sClient.Delete, ctx, newSecret)
			Expect(k8sClient.Create(ctx, newSecret)).To(Succeed())

			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				api.Spec.Auth.ApplicationCredentialSecret = newACSecretName
				g.Expect(k8sClient.Update(ctx, api)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      newACSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
				keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				g.Expect(api.Status.ApplicationCredentialSecret).To(Equal(newACSecretName))
			}, timeout, interval).Should(Succeed())
		})

		It("should remove the consumer finalizer from AC secret on CR deletion", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"))
			}, timeout, interval).Should(Succeed())

			th.DeleteInstance(GetGlanceAPI(glanceTest.GlanceInternal))

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"))
			}, timeout, interval).Should(Succeed())
		})

		It("should remove finalizer and clear status when AC secret is removed from spec", func() {
			// Wait for initial readiness and status tracking
			Eventually(func(g Gomega) {
				th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
				keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				g.Expect(api.Status.Conditions.IsTrue(condition.ReadyCondition)).To(BeTrue())
				g.Expect(api.Status.ApplicationCredentialSecret).To(Equal(acSecretName))
			}, timeout, interval).Should(Succeed())

			// Clear applicationCredentialSecret from spec (simulates AC being disabled)
			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				api.Spec.Auth.ApplicationCredentialSecret = ""
				g.Expect(k8sClient.Update(ctx, api)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			// After services re-deploy with password config, the old finalizer should be removed
			Eventually(func(g Gomega) {
				th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
				keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"))
			}, timeout, interval).Should(Succeed())

			// Status should be cleared
			Eventually(func(g Gomega) {
				api := GetGlanceAPI(glanceTest.GlanceInternal)
				g.Expect(api.Status.ApplicationCredentialSecret).To(Equal(""))
			}, timeout, interval).Should(Succeed())
		})
	})

})
