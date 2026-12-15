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

	. "github.com/onsi/ginkgo/v2" //revive:disable:dot-imports
	. "github.com/onsi/gomega"    //revive:disable:dot-imports

	//revive:disable-next-line:dot-imports
	. "github.com/openstack-k8s-operators/lib-common/modules/common/test/helpers"

	glancev1 "github.com/openstack-k8s-operators/glance-operator/api/v1beta1"
	"github.com/openstack-k8s-operators/glance-operator/internal/glance"
	memcachedv1 "github.com/openstack-k8s-operators/infra-operator/apis/memcached/v1beta1"
	topologyv1 "github.com/openstack-k8s-operators/infra-operator/apis/topology/v1beta1"
	keystonev1 "github.com/openstack-k8s-operators/keystone-operator/api/v1beta1"
	"github.com/openstack-k8s-operators/lib-common/modules/common"
	"github.com/openstack-k8s-operators/lib-common/modules/common/condition"
	commonservice "github.com/openstack-k8s-operators/lib-common/modules/common/service"
	util "github.com/openstack-k8s-operators/lib-common/modules/common/util"
	mariadb_test "github.com/openstack-k8s-operators/mariadb-operator/api/test/helpers"
	mariadbv1 "github.com/openstack-k8s-operators/mariadb-operator/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var _ = Describe("Glance controller", func() {
	var memcachedSpec memcachedv1.MemcachedSpec
	var annotations map[string]string

	BeforeEach(func() {
		memcachedSpec = infra.GetDefaultMemcachedSpec()
		annotations = map[string]string{
			"glance.openstack.org/location-api": "true",
		}
	})

	When("Glance is created", func() {
		BeforeEach(func() {
			DeferCleanup(th.DeleteInstance, CreateDefaultGlance(glanceName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
		})
		It("initializes the status fields", func() {
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceName)
				g.Expect(glance.Status.Conditions).To(HaveLen(12))
				g.Expect(glance.Status.DatabaseHostname).To(Equal(""))
				g.Expect(glance.Status.APIEndpoints).To(BeEmpty())
				g.Expect(glance.Status.NotificationBusSecret).To(BeEmpty())
			}, timeout, interval).Should(Succeed())
		})
		It("reports InputReady False as secret is not found", func() {
			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.InputReadyCondition,
				corev1.ConditionFalse,
			)
		})
		It("initializes Spec fields", func() {
			Glance := GetGlance(glanceTest.Instance)
			Expect(Glance.Spec.DatabaseInstance).Should(Equal("openstack"))
			Expect(Glance.Spec.DatabaseAccount).Should(Equal(glanceTest.GlanceDatabaseAccount.Name))
			Expect(Glance.Spec.ServiceUser).Should(Equal(glanceTest.GlanceServiceUser))
			Expect(Glance.Spec.MemcachedInstance).Should(Equal(glanceTest.MemcachedInstance))
			// No Keystone Quota is present, check the default is 0
			Expect(Glance.Spec.Quotas.ImageCountUpload).To(Equal(int(0)))
			Expect(Glance.Spec.Quotas.ImageSizeTotal).To(Equal(int(0)))
			Expect(Glance.Spec.Quotas.ImageCountTotal).To(Equal(int(0)))
			Expect(Glance.Spec.Quotas.ImageStageTotal).To(Equal(int(0)))
		})
		It("should have a finalizer", func() {
			// the reconciler loop adds the finalizer so we have to wait for
			// it to run
			Eventually(func() []string {
				return GetGlance(glanceTest.Instance).Finalizers
			}, timeout, interval).Should(ContainElement("openstack.org/glance"))
		})
		It("should not create a config map", func() {
			Eventually(func() []corev1.ConfigMap {
				return th.ListConfigMaps(glanceTest.GlanceConfigMapData.Name).Items
			}, timeout, interval).Should(BeEmpty())
		})
		It("creates service account, role and rolebindig", func() {
			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.ServiceAccountReadyCondition,
				corev1.ConditionTrue,
			)
			sa := th.GetServiceAccount(glanceTest.GlanceSA)

			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.RoleReadyCondition,
				corev1.ConditionTrue,
			)
			role := th.GetRole(glanceTest.GlanceRole)
			Expect(role.Rules).To(HaveLen(1))
			Expect(role.Rules[0].Resources).To(Equal([]string{"securitycontextconstraints"}))

			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.RoleBindingReadyCondition,
				corev1.ConditionTrue,
			)
			binding := th.GetRoleBinding(glanceTest.GlanceRoleBinding)
			Expect(binding.RoleRef.Name).To(Equal(role.Name))
			Expect(binding.Subjects).To(HaveLen(1))
			Expect(binding.Subjects[0].Name).To(Equal(sa.Name))
		})
		It("defaults the containerImages", func() {
			glance := GetGlance(glanceName)
			// (Updates) We let the Glance webhooks override the top-level CR
			// ContainerImage, but we pass an override for each glanceAPI
			// instance, so we can manage them independently
			Expect(glance.Spec.ContainerImage).To(Equal(util.GetEnvVar("RELATED_IMAGE_GLANCE_API_IMAGE_URL_DEFAULT", glancev1.GlanceAPIContainerImage)))
		})
		It("should not have a pvc yet", func() {
			AssertPVCDoesNotExist(glanceTest.Instance)
		})
		It("dbPurge cronJob does not exist yet", func() {
			AssertCronJobDoesNotExist(glanceTest.Instance)
		})
	})
	When("Glance DB is created", func() {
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
		})
		It("Should set DBReady Condition and set DatabaseHostname Status when DB is Created", func() {
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			Glance := GetGlance(glanceTest.Instance)
			Expect(Glance.Status.DatabaseHostname).To(Equal(fmt.Sprintf("hostname-for-openstack.%s.svc", namespace)))

			secretDataMap := th.GetSecret(glanceTest.GlanceConfigMapData)
			Expect(secretDataMap).ShouldNot(BeNil())
			myCnf := secretDataMap.Data["my.cnf"]
			Expect(myCnf).To(
				ContainSubstring("[client]\nssl=0"))

			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.DBReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.DBSyncReadyCondition,
				corev1.ConditionFalse,
			)
		})
		It("Should fail if db-sync job fails when DB is Created", func() {
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobFailure(glanceTest.GlanceDBSync)
			th.ExpectCondition(
				glanceTest.Instance,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.DBReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(
				glanceTest.Instance,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.DBSyncReadyCondition,
				corev1.ConditionFalse,
			)
		})
		It("Does not create GlanceAPI", func() {
			GlanceAPINotExists(glanceTest.GlanceInternal)
		})
	})
	When("Glance DB is created and db-sync Job succeeded", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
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
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystoneAPI := keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPI)
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
		})
		It("Glance DB is Ready and db-sync reports ReadyCondition", func() {
			th.ExpectCondition(
				glanceTest.Instance,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.DBReadyCondition,
				corev1.ConditionTrue,
			)
			th.ExpectCondition(glanceTest.Instance,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.DBSyncReadyCondition,
				corev1.ConditionTrue,
			)
		})
	})
	When("Glance CR is created without container images defined", func() {
		BeforeEach(func() {
			// GlanceEmptySpec is used to provide a standard Glance CR where no
			// field is customized
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, GetGlanceEmptySpec(), annotations))
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
		})
		It("has a dummy backend set when and empty spec is passed", func() {
			glanceDefault := GetGlance(glanceTest.Instance)
			Expect(glanceDefault.Spec.CustomServiceConfig).To((ContainSubstring(GlanceDummyBackend)))
		})
	})
	When("Glance CR is created with an invalid password", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceInvalidSecret(glanceName.Namespace, glanceTest.GlanceInvalidSecretName))
			spec := GetGlanceEmptySpec()
			spec["secret"] = glanceTest.GlanceInvalidSecretName
			// Remove notificationBusInstance to avoid dependency on RabbitMQ setup
			delete(spec, "notificationBusInstance")
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
		})
		It("rejects the password and reports InputReadyCondition as False", func() {
			expectedErrMsg := "Input data error occurred password does not meet the requirements"
			th.ExpectConditionWithDetails(
				glanceName,
				ConditionGetterFunc(GlanceConditionGetter),
				condition.InputReadyCondition,
				corev1.ConditionFalse,
				condition.ErrorReason,
				expectedErrMsg,
			)
		})
	})
	When("All the Resources are ready", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, GetGlanceDefaultSpec(), annotations))
			// Get Default GlanceAPI
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("Creates glanceAPI", func() {
			GlanceAPIExists(glanceTest.GlanceSingle)
		})
		It("Assert Services are created", func() {
			// Both glance-public and glance-internal svc are created regardless
			// if we split behind the scenes
			th.AssertServiceExists(glanceTest.GlancePublicSvc)
			th.AssertServiceExists(glanceTest.GlanceInternalSvc)
		})
		It("should not have a cache pvc (no imageCacheSize provided)", func() {
			AssertPVCDoesNotExist(glanceTest.GlanceCache)
		})
		It("configures DB Purge job", func() {
			// No dbPurge block in the CR: the CRD schema default and the
			// webhook's Default() both supply these, so this asserts the
			// exported constants agree with them and reach the CronJob
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				g.Expect(glance.Spec.DBPurge.Schedule).To(Equal(glancev1.DBPurgeDefaultSchedule))
				g.Expect(glance.Spec.DBPurge.Age).To(Equal(glancev1.DBPurgeDefaultAge))
				cron := GetCronJob(glanceTest.DBPurgeCronJob)
				g.Expect(cron.Spec.Schedule).To(Equal(glancev1.DBPurgeDefaultSchedule))
				containers := cron.Spec.JobTemplate.Spec.Template.Spec.Containers
				g.Expect(containers).To(HaveLen(1))
				g.Expect(containers[0].Args).To(ContainElement(ContainSubstring(
					fmt.Sprintf("db purge %d", glancev1.DBPurgeDefaultAge))))
			}, timeout, interval).Should(Succeed())
		})
		It("labels the DB Purge cronjob with the db-purge component", func() {
			Eventually(func(g Gomega) {
				cron := GetCronJob(glanceTest.DBPurgeCronJob)
				g.Expect(cron.Labels[common.ComponentSelector]).To(Equal(glance.ComponentDBPurge))
				g.Expect(cron.Spec.JobTemplate.Labels[common.ComponentSelector]).To(Equal(glance.ComponentDBPurge))
				g.Expect(cron.Spec.JobTemplate.Spec.Template.Labels[common.ComponentSelector]).To(Equal(glance.ComponentDBPurge))
			}, timeout, interval).Should(Succeed())
		})
		// Assert against the literal instead of re-reading the CR, so the
		// spec can't pass by just mirroring whatever the CR holds
		It("update DB Purge job", func() {
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				glance.Spec.DBPurge.Schedule = "*/30 * * * *"
				g.Expect(k8sClient.Update(ctx, glance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				cron := GetCronJob(glanceTest.DBPurgeCronJob)
				g.Expect(cron.Spec.Schedule).To(Equal("*/30 * * * *"))
			}, timeout, interval).Should(Succeed())
		})
		It("update DB Purge job age", func() {
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				glance.Spec.DBPurge.Age = 14
				g.Expect(k8sClient.Update(ctx, glance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				cron := GetCronJob(glanceTest.DBPurgeCronJob)
				containers := cron.Spec.JobTemplate.Spec.Template.Spec.Containers
				g.Expect(containers).To(HaveLen(1))
				g.Expect(containers[0].Args).To(ContainElement(ContainSubstring("db purge 14")))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("GlanceCR is created with nodeSelector", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)

			spec := GetGlanceDefaultSpec()
			spec["nodeSelector"] = map[string]any{
				"foo": "bar",
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
			// Get Default GlanceAPI
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("sets nodeSelector in resource specs", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))

			}, timeout, interval).Should(Succeed())
		})
		It("updates nodeSelector in resource specs when changed", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))

			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				newNodeSelector := map[string]string{
					"foo2": "bar2",
				}
				glance.Spec.NodeSelector = &newNodeSelector
				g.Expect(k8sClient.Update(ctx, glance)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				th.SimulateJobSuccess(glanceTest.GlanceDBSync)
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo2": "bar2"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo2": "bar2"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo2": "bar2"}))

			}, timeout, interval).Should(Succeed())
		})
		It("removes nodeSelector from resource specs when cleared", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))

			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				emptyNodeSelector := map[string]string{}
				glance.Spec.NodeSelector = &emptyNodeSelector
				g.Expect(k8sClient.Update(ctx, glance)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				th.SimulateJobSuccess(glanceTest.GlanceDBSync)
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(BeNil())
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(BeNil())
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(BeNil())

			}, timeout, interval).Should(Succeed())
		})
		It("removes nodeSelector from resource specs when nilled", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))

			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				glance.Spec.NodeSelector = nil
				g.Expect(k8sClient.Update(ctx, glance)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				th.SimulateJobSuccess(glanceTest.GlanceDBSync)
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(BeNil())
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(BeNil())
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(BeNil())

			}, timeout, interval).Should(Succeed())
		})
		It("allows nodeSelector GlanceAPI override", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				apiNodeSelector := map[string]string{
					"foo": "api",
				}
				glanceAPI := glance.Spec.GlanceAPIs["default"]
				glanceAPI.NodeSelector = &apiNodeSelector
				glance.Spec.GlanceAPIs["default"] = glanceAPI
				g.Expect(k8sClient.Update(ctx, glance)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "api"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())
		})
		It("allows nodeSelector GlanceAPI override to empty", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				apiNodeSelector := map[string]string{}
				glanceAPI := glance.Spec.GlanceAPIs["default"]
				glanceAPI.NodeSelector = &apiNodeSelector
				glance.Spec.GlanceAPIs["default"] = glanceAPI
				g.Expect(k8sClient.Update(ctx, glance)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(th.GetJob(glanceTest.GlanceDBSync).Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
				g.Expect(th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.NodeSelector).To(BeNil())
				g.Expect(GetCronJob(glanceTest.DBPurgeCronJob).Spec.JobTemplate.Spec.Template.Spec.NodeSelector).To(Equal(map[string]string{"foo": "bar"}))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("Glance CR is deleted", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, GetGlanceDefaultSpec(), annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}},
					},
				),
			)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("removes the finalizers from the Glance DB", func() {
			mDB := mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName)
			Expect(mDB.Finalizers).To(ContainElement("openstack.org/glance"))
			th.DeleteInstance(GetGlance(glanceTest.Instance))
		})
	})
	When("Glance CR instance is built with NAD", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			nad := th.CreateNetworkAttachmentDefinition(glanceTest.InternalAPINAD)
			DeferCleanup(th.DeleteInstance, nad)

			serviceOverride := map[string]any{}
			serviceOverride["internal"] = map[string]any{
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
			rawSpec := map[string]any{
				"storage": map[string]any{
					"storageRequest": glanceTest.GlancePVCSize,
				},
				"storageRequest":      glanceTest.GlancePVCSize,
				"secret":              SecretName,
				"databaseInstance":    "openstack",
				"databaseAccount":     glanceTest.GlanceDatabaseAccount.Name,
				"keystoneEndpoint":    "default",
				"customServiceConfig": GlanceDummyBackend,
				"glanceAPIs": map[string]interface{}{
					"default": map[string]interface{}{
						"type":               "split",
						"containerImage":     glancev1.GlanceAPIContainerImage,
						"networkAttachments": []string{"internalapi"},
						"override": map[string]any{
							"service": serviceOverride,
						},
					},
				},
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, rawSpec, annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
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
			keystoneAPIName := keystone.GetKeystoneAPI(keystoneAPI)
			keystoneAPIName.Status.APIEndpoints["internal"] = "http://keystone-internal-openstack.testing"
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Status().Update(ctx, keystoneAPIName.DeepCopy())).Should(Succeed())
			}, timeout, interval).Should(Succeed())
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
			th.SimulateLoadBalancerServiceIP(glanceTest.GlanceInternalSvc)
		})
		It("Check the resulting endpoints of the generated sub-CRs", func() {
			th.SimulateStatefulSetReplicaReadyWithPods(
				glanceTest.GlanceInternalStatefulSet,
				map[string][]string{glanceName.Namespace + "/internalapi": {"10.0.0.1"}},
			)
			th.SimulateStatefulSetReplicaReadyWithPods(
				glanceTest.GlanceExternalStatefulSet,
				map[string][]string{glanceName.Namespace + "/internalapi": {"10.0.0.1"}},
			)
			// Retrieve the generated resources and the two internal/external
			// instances that are split behind the scenes
			glance := GetGlance(glanceTest.Instance)
			internalAPI := GetGlanceAPI(glanceTest.GlanceInternal)
			externalAPI := GetGlanceAPI(glanceTest.GlanceExternal)
			// Check GlanceAPI(s): we expect the two instances (internal/external)
			// to have the same NADs as we mirror the deployment

			for _, glanceAPI := range glance.Spec.GlanceAPIs {
				Expect(internalAPI.Spec.NetworkAttachments).To(Equal(glanceAPI.NetworkAttachments))
				Expect(externalAPI.Spec.NetworkAttachments).To(Equal(glanceAPI.NetworkAttachments))
			}
		})
	})
	When("Glance internal endpoint is a LoadBalancer that is then switched to ClusterIP", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			rawSpec := map[string]any{
				"storage": map[string]any{
					"storageRequest": glanceTest.GlancePVCSize,
				},
				"storageRequest":      glanceTest.GlancePVCSize,
				"secret":              SecretName,
				"databaseInstance":    "openstack",
				"databaseAccount":     glanceTest.GlanceDatabaseAccount.Name,
				"keystoneEndpoint":    "default",
				"customServiceConfig": GlanceDummyBackend,
				"glanceAPIs": map[string]any{
					"default": map[string]any{
						"type":           "split",
						"containerImage": glancev1.GlanceAPIContainerImage,
						"override": map[string]any{
							"service": map[string]any{
								"internal": map[string]any{
									"spec": map[string]any{"type": "LoadBalancer"},
								},
							},
						},
					},
				},
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, rawSpec, annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 3306}}},
				),
			)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystoneAPI := keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystoneAPI)
			keystoneAPIName := keystone.GetKeystoneAPI(keystoneAPI)
			keystoneAPIName.Status.APIEndpoints["internal"] = "http://keystone-internal-openstack.testing"
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Status().Update(ctx, keystoneAPIName.DeepCopy())).Should(Succeed())
			}, timeout, interval).Should(Succeed())
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
			th.SimulateLoadBalancerServiceIP(glanceTest.GlanceInternalSvc)
		})

		It("drops the dnsmasq hostname annotation", func() {
			Eventually(func(g Gomega) {
				g.Expect(th.GetService(glanceTest.GlanceInternalSvc).Annotations).To(HaveKey(commonservice.AnnotationHostnameKey))
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				instance := GetGlance(glanceTest.Instance)
				api := instance.Spec.GlanceAPIs["default"]
				override := api.Override.Service[commonservice.EndpointInternal]
				override.Spec = nil
				api.Override.Service[commonservice.EndpointInternal] = override
				instance.Spec.GlanceAPIs["default"] = api
				g.Expect(k8sClient.Update(ctx, instance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				svc := th.GetService(glanceTest.GlanceInternalSvc)
				g.Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
				g.Expect(svc.Annotations).NotTo(HaveKey(commonservice.AnnotationHostnameKey))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("Glance CR instance is built with location-api: false", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)

			spec := GetGlanceDefaultSpec()

			// Patch the spec to build the following scenario:
			// default.type: single (the default layout)
			// backend != File (s3 in this case)
			// location-api disabled (false)
			spec["customServiceConfig"] = GlanceS3Backend

			// Remove notificationBusInstance to avoid dependency on RabbitMQ setup
			delete(spec, "notificationBusInstance")

			// Add location-api annotation before creating the Glance CR
			annotations["glance.openstack.org/location-api"] = "false"

			DeferCleanup(
				th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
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
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("deploys a single API instance anyway", func() {
			// location-api: false is not a blocker: the single layout is still
			// deployed and the operator only logs a warning
			Eventually(func(_ Gomega) {
				GlanceAPIExists(glanceTest.GlanceSingle)
			}, timeout, interval).Should(Succeed())

			GlanceAPINotExists(glanceTest.GlanceInternal)

			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)

			Eventually(func(_ Gomega) {
				th.ExpectCondition(
					glanceName,
					ConditionGetterFunc(GlanceConditionGetter),
					glancev1.GlanceAPIReadyCondition,
					corev1.ConditionTrue,
				)
			}, timeout, interval).Should(Succeed())
		})
	})
	When("Glance CR instance is built with location-api: true", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)

			spec := GetGlanceDefaultSpec()

			// Patch the spec to build the following scenario:
			// default.type: single
			// backend != File (s3 in this case)
			// location-api enabled (true)
			spec["customServiceConfig"] = GlanceS3Backend

			// Remove notificationBusInstance to avoid dependency on RabbitMQ setup
			delete(spec, "notificationBusInstance")
			// Add location-api to the annotations before creating a Glance CR
			annotations["glance.openstack.org/location-api"] = "true"

			DeferCleanup(
				th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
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
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})
		It("deploys a single API instance", func() {
			// First ensure GlanceAPI exists before simulating it ready
			Eventually(func(_ Gomega) {
				GlanceAPIExists(glanceTest.GlanceSingle)
			}, timeout, interval).Should(Succeed())

			// Now simulate the StatefulSet ready
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)

			// Wait for GlanceAPI to be ready first
			Eventually(func(_ Gomega) {
				th.ExpectCondition(
					glanceTest.GlanceSingle,
					ConditionGetterFunc(GlanceAPIConditionGetter),
					condition.ReadyCondition,
					corev1.ConditionTrue,
				)
			}, timeout, interval).Should(Succeed())

			// Check the mirrored Glance condition
			Eventually(func(_ Gomega) {
				th.ExpectCondition(
					glanceName,
					ConditionGetterFunc(GlanceConditionGetter),
					glancev1.GlanceAPIReadyCondition,
					corev1.ConditionTrue,
				)
			}, timeout, interval).Should(Succeed())
		})
	})
	When("Glance CR instance is built with extraMounts", func() {
		BeforeEach(func() {
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)

			rawSpec := map[string]any{
				"storage": map[string]any{
					"storageRequest": glanceTest.GlancePVCSize,
				},
				"storageRequest":      glanceTest.GlancePVCSize,
				"secret":              SecretName,
				"databaseInstance":    glanceTest.GlanceDatabaseName.Name,
				"databaseAccount":     glanceTest.GlanceDatabaseAccount.Name,
				"customServiceConfig": GlanceDummyBackend,
				"extraMounts":         GetExtraMounts(),
				"glanceAPIs":          GetAPIList(),
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, rawSpec, annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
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
		})
		It("Check the extraMounts of the resulting StatefulSets", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			// Retrieve the generated resources and the glanceAPI StatefulSet
			ss := th.GetStatefulSet(glanceTest.GlanceSingle)
			// Check the resulting deployment fields
			Expect(ss.Spec.Template.Spec.Volumes).To(HaveLen(6))
			Expect(ss.Spec.Template.Spec.Containers).To(HaveLen(2))
			// Get the glance-httpd container
			container := ss.Spec.Template.Spec.Containers[1]
			// Fail if glance-httpd doesn't have the right number of VolumeMounts
			// entries
			Expect(container.VolumeMounts).To(HaveLen(13))
			// Inspect VolumeMounts and make sure we have the Ceph MountPath
			// provided through extraMounts
			th.AssertVolumeMountPathExists(GlanceCephExtraMountsSecretName,
				GlanceCephExtraMountsPath, "", container.VolumeMounts)
		})
	})
	When("Glance CR references a topology", func() {
		var topologyRef, topologyRefAlt *topologyv1.TopoRef
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			// Define the two topology references used in this test
			topologyRef = &topologyv1.TopoRef{
				Name:      glanceTest.GlanceAPITopologies[0].Name,
				Namespace: glanceTest.GlanceAPITopologies[0].Namespace,
			}
			topologyRefAlt = &topologyv1.TopoRef{
				Name:      glanceTest.GlanceAPITopologies[1].Name,
				Namespace: glanceTest.GlanceAPITopologies[1].Namespace,
			}

			for _, t := range glanceTest.GlanceAPITopologies {
				// Build the topology Spec
				topologySpec, _ := GetSampleTopologySpec(glanceTest.Instance.Name)
				// Create Test Topologies
				infra.CreateTopology(t, topologySpec)
			}
			rawSpec := GetGlanceEmptySpec()
			rawSpec["glanceAPIs"] = GetAPIList()
			// Reference a top-level topology
			rawSpec["topologyRef"] = map[string]any{
				"name": topologyRef.Name,
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, rawSpec, annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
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

		It("Check the topology has been applied to the resulting StatefulSets", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			Eventually(func(g Gomega) {
				tp := infra.GetTopology(types.NamespacedName{
					Name:      topologyRef.Name,
					Namespace: topologyRef.Namespace,
				})
				finalizers := tp.GetFinalizers()
				g.Expect(finalizers).To(HaveLen(1))
				glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(glanceAPI.Status.LastAppliedTopology).ToNot(BeNil())
				g.Expect(glanceAPI.Status.LastAppliedTopology).To(Equal(topologyRef))
				g.Expect(finalizers).To(ContainElement(
					fmt.Sprintf("openstack.org/glanceapi-%s", glanceAPI.APIName())))

			}, timeout, interval).Should(Succeed())
		})

		It("Updates the topology reference", func() {
			// Ensure original topology ref applied
			Eventually(func(g Gomega) {
				tp := infra.GetTopology(types.NamespacedName{
					Name:      topologyRef.Name,
					Namespace: topologyRef.Namespace,
				})
				finalizers := tp.GetFinalizers()
				g.Expect(finalizers).To(HaveLen(1))
				glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(glanceAPI.Status.LastAppliedTopology).ToNot(BeNil())
				g.Expect(glanceAPI.Status.LastAppliedTopology).To(Equal(topologyRef))
				g.Expect(finalizers).To(ContainElement(
					fmt.Sprintf("openstack.org/glanceapi-%s", glanceAPI.APIName())))
			}, timeout, interval).Should(Succeed())
			// Update topology ref
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				glance.Spec.TopologyRef.Name = topologyRefAlt.Name
				g.Expect(k8sClient.Update(ctx, glance)).To(Succeed())
			}, timeout, interval).Should(Succeed())
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			// Check the new applied topology
			Eventually(func(g Gomega) {
				tp := infra.GetTopology(types.NamespacedName{
					Name:      topologyRefAlt.Name,
					Namespace: topologyRefAlt.Namespace,
				})
				finalizers := tp.GetFinalizers()
				g.Expect(finalizers).To(HaveLen(1))

				glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(glanceAPI.Status.LastAppliedTopology).ToNot(BeNil())
				g.Expect(glanceAPI.Status.LastAppliedTopology).To(Equal(topologyRefAlt))
				g.Expect(finalizers).To(ContainElement(
					fmt.Sprintf("openstack.org/glanceapi-%s", glanceAPI.APIName())))
				// Verify the previous referenced topology has no finalizers
				tp = infra.GetTopology(types.NamespacedName{
					Name:      topologyRef.Name,
					Namespace: topologyRef.Namespace,
				})
				finalizers = tp.GetFinalizers()
				g.Expect(finalizers).To(BeEmpty())
			}, timeout, interval).Should(Succeed())
		})

		It("Remove topology reference", func() {
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				// Remove the TopologyRef from the existing Glance .Spec
				glance.Spec.TopologyRef = nil
				g.Expect(k8sClient.Update(ctx, glance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				glanceAPI := GetGlanceAPI(glanceTest.GlanceSingle)
				g.Expect(glanceAPI.Status.LastAppliedTopology).Should(BeNil())
			}, timeout, interval).Should(Succeed())

			// Check the statefulSet has a default Affinity and no TopologySpreadConstraints:
			// Affinity is applied by DistributePods function provided by lib-common, while
			// TopologySpreadConstraints is part of the sample Topology used to test Glance
			Eventually(func(g Gomega) {
				ss := th.GetStatefulSet(glanceTest.GlanceSingle)
				// Check the resulting deployment fields
				g.Expect(ss.Spec.Template.Spec.Affinity).ToNot(BeNil())
				g.Expect(ss.Spec.Template.Spec.TopologySpreadConstraints).To(BeNil())
			}, timeout, interval).Should(Succeed())

			// Verify the existing topologies have no finalizer anymore
			Eventually(func(g Gomega) {
				for _, topology := range glanceTest.GlanceAPITopologies {
					tp := infra.GetTopology(types.NamespacedName{
						Name:      topology.Name,
						Namespace: topology.Namespace,
					})
					finalizers := tp.GetFinalizers()
					g.Expect(finalizers).To(BeEmpty())
				}
			}, timeout, interval).Should(Succeed())
		})
	})
	When("Glance is created with RabbitMQ user and vhost", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			spec := GetGlanceDefaultSpec()
			spec["notificationBusInstance"] = glanceTest.NotificationsBusInstance
			spec["notificationsBus"] = map[string]interface{}{
				"cluster": "rabbitmq",
				"user":    "glance-user",
				"vhost":   "glance-vhost",
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
		})
		It("sets custom RabbitMQ user and vhost in TransportURL", func() {
			Eventually(func(g Gomega) {
				transportURL := infra.GetTransportURL(glanceTest.GlanceTransportURL)
				g.Expect(transportURL.Spec.Username).To(Equal("glance-user"))
				g.Expect(transportURL.Spec.Vhost).To(Equal("glance-vhost"))
			}, timeout, interval).Should(Succeed())
		})
	})
	When("Glance is created without custom RabbitMQ config", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			spec := GetGlanceDefaultSpec()
			spec["notificationBusInstance"] = glanceTest.NotificationsBusInstance
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
		})
		It("uses default RabbitMQ configuration in TransportURL", func() {
			Eventually(func(g Gomega) {
				transportURL := infra.GetTransportURL(glanceTest.GlanceTransportURL)
				g.Expect(transportURL.Spec.Username).To(BeEmpty())
				g.Expect(transportURL.Spec.Vhost).To(BeEmpty())
			}, timeout, interval).Should(Succeed())
		})
	})
	When("Glance starts with notifications enabled and then disables them", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			spec := GetGlanceDefaultSpec()
			spec["notificationBusInstance"] = glanceTest.NotificationsBusInstance
			spec["notificationsBus"] = map[string]interface{}{
				"cluster": "rabbitmq",
				"user":    "glance-notifications",
				"vhost":   "glance-notifications-vhost",
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
		})

		It("should initially have notifications enabled", func() {
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				g.Expect(glance.Status.NotificationBusSecret).ToNot(BeEmpty())
			}, timeout, interval).Should(Succeed())
		})

		It("should disable notifications when notificationBusInstance and notificationsBus are removed", func() {
			// Verify notifications are initially enabled
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				g.Expect(glance.Status.NotificationBusSecret).ToNot(BeEmpty())
			}, timeout, interval).Should(Succeed())

			// Drive the whole Glance workload to a Ready state so that the
			// deferred teardown of the notifications bus (which only runs once
			// allServicesReady is true) can actually take place.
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
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			Eventually(func(_ Gomega) {
				GlanceAPIExists(glanceTest.GlanceSingle)
			}, timeout, interval).Should(Succeed())
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)

			// Update the Glance spec to remove notifications
			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				glance.Spec.NotificationBusInstance = nil
				glance.Spec.NotificationsBus = nil
				g.Expect(k8sClient.Update(ctx, glance)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			// Disabling notifications changes the config hash and rolls the
			// StatefulSet. Teardown of the notifications bus secret is deferred
			// until that rollout completes (allServicesReady), so each
			// iteration we re-simulate the full readiness chain for the newly
			// rolled generation before asserting the secret ref is cleared.
			Eventually(func(g Gomega) {
				keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
				th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
				glance := GetGlance(glanceTest.Instance)
				g.Expect(glance.Status.NotificationBusSecret).To(BeEmpty())
			}, timeout, interval).Should(Succeed())
		})
	})
	// Run MariaDBAccount suite tests.  these are pre-packaged ginkgo tests
	// that exercise standard account create / update patterns that should be
	// common to all controllers that ensure MariaDBAccount CRs.
	mariadbSuite := &mariadb_test.MariaDBTestHarness{
		PopulateHarness: func(harness *mariadb_test.MariaDBTestHarness) {
			harness.Setup(
				"Glance",
				glanceName.Namespace,
				glance.DatabaseName,
				"openstack.org/glance",
				mariadb,
				timeout,
				interval,
			)
		},
		// Generate a fully running Glance service given an accountName
		// needs to make it all the way to the end where the mariadb finalizers
		// are removed from unused accounts since that's part of what we are testing
		SetupCR: func(accountName types.NamespacedName) {

			memcachedSpec = infra.GetDefaultMemcachedSpec()

			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)

			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))

			spec := GetGlanceDefaultSpec()
			spec["databaseAccount"] = accountName.Name

			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, spec, annotations))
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

			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))
			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBAccountCompleted(accountName)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			GlanceAPIExists(glanceTest.GlanceSingle)
		},
		// Change the account name in the service to a new name
		UpdateAccount: func(newAccountName types.NamespacedName) {

			Eventually(func(g Gomega) {
				glance := GetGlance(glanceTest.Instance)
				glance.Spec.DatabaseAccount = newAccountName.Name
				g.Expect(th.K8sClient.Update(ctx, glance)).Should(Succeed())
			}, timeout, interval).Should(Succeed())

		},
		// delete the service, allowing finalizer removal tests
		DeleteCR: func() {
			th.DeleteInstance(GetGlance(glanceTest.Instance))
		},
	}
	mariadbSuite.RunBasicSuite()

	When("Glance CR instance is built with custom probes", func() {
		stsOverride := GetProbeConfOverrides()
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx, CreateGlanceMessageBusSecret(glanceTest.Instance.Namespace, glanceTest.RabbitmqSecretName))
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			rawSpec := map[string]any{
				"secret":              SecretName,
				"databaseInstance":    "openstack",
				"databaseAccount":     glanceTest.GlanceDatabaseAccount.Name,
				"keystoneEndpoint":    "default",
				"customServiceConfig": GlanceDummyBackend,
				"glanceAPIs": map[string]any{
					"default": map[string]any{
						"override": map[string]any{
							"probes": map[string]any{
								"livenessProbes":  stsOverride,
								"readinessProbes": stsOverride,
							},
						},
					},
				},
			}
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, rawSpec, annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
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
		})
		It("Check the resulting probes generated in the statefulSet", func() {
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceSingle)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
			// Check GlanceAPI
			Eventually(func(g Gomega) {
				ssExternal := th.GetStatefulSet(glanceTest.GlanceSingle).Spec.Template.Spec.Containers[1]
				g.Expect(ssExternal.LivenessProbe).ToNot(BeNil())
				g.Expect(ssExternal.StartupProbe).To(BeNil())
				g.Expect(ssExternal.LivenessProbe.HTTPGet.Path).To(Equal(stsOverride["path"]))
				g.Expect(ssExternal.LivenessProbe.InitialDelaySeconds).To(Equal(stsOverride["initialDelaySeconds"]))
				g.Expect(ssExternal.LivenessProbe.TimeoutSeconds).To(Equal(stsOverride["timeoutSeconds"]))
				g.Expect(ssExternal.LivenessProbe.PeriodSeconds).To(Equal(stsOverride["periodSeconds"]))
				g.Expect(ssExternal.ReadinessProbe.InitialDelaySeconds).To(Equal(stsOverride["initialDelaySeconds"]))
				g.Expect(ssExternal.ReadinessProbe.TimeoutSeconds).To(Equal(stsOverride["timeoutSeconds"]))
				g.Expect(ssExternal.ReadinessProbe.PeriodSeconds).To(Equal(stsOverride["periodSeconds"]))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("Multiple GlanceAPI instances share the same AC secret", func() {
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
			acc, accSecret := mariadb.CreateMariaDBAccountAndSecret(glanceTest.GlanceDatabaseAccount, mariadbv1.MariaDBAccountSpec{})
			DeferCleanup(k8sClient.Delete, ctx, accSecret)
			DeferCleanup(k8sClient.Delete, ctx, acc)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))

			acSecretName = "ac-glance-shared-secret" //nolint:gosec // G101
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				},
				Data: map[string][]byte{
					keystonev1.ACIDSecretKey:     []byte("shared-ac-id"),
					keystonev1.ACSecretSecretKey: []byte("shared-ac-secret"),
				},
			}
			DeferCleanup(k8sClient.Delete, ctx, secret)
			Expect(k8sClient.Create(ctx, secret)).To(Succeed())

			// Create internal GlanceAPI with AC
			spec := GetGlanceAPISpecWithAC(GlanceAPITypeInternal, acSecretName)
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceInternal, spec))
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceInternalStatefulSet)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceInternal)

			// Create external GlanceAPI with the same AC secret
			specExt := GetGlanceAPISpecWithAC(GlanceAPITypeExternal, acSecretName)
			DeferCleanup(th.DeleteInstance, CreateGlanceAPI(glanceTest.GlanceExternal, specExt))
			th.SimulateStatefulSetReplicaReady(glanceTest.GlanceExternalStatefulSet)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceExternal)
		})

		It("should add distinct per-instance finalizers to the shared secret", func() {
			internalFinalizer := glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"
			externalFinalizer := glancev1.ACConsumerFinalizerPrefix + "default-external-ac-consumer"

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(ContainElement(internalFinalizer))
				g.Expect(secret.Finalizers).To(ContainElement(externalFinalizer))
			}, timeout, interval).Should(Succeed())
		})

		It("should only remove the deleted instance's finalizer while the other stays", func() {
			internalFinalizer := glancev1.ACConsumerFinalizerPrefix + "default-internal-ac-consumer"
			externalFinalizer := glancev1.ACConsumerFinalizerPrefix + "default-external-ac-consumer"

			// Verify both finalizers are present
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).To(ContainElement(internalFinalizer))
				g.Expect(secret.Finalizers).To(ContainElement(externalFinalizer))
			}, timeout, interval).Should(Succeed())

			// Delete the internal instance
			th.DeleteInstance(GetGlanceAPI(glanceTest.GlanceInternal))

			// Internal finalizer should be removed, external should remain
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      acSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(ContainElement(internalFinalizer))
				g.Expect(secret.Finalizers).To(ContainElement(externalFinalizer))
			}, timeout, interval).Should(Succeed())
		})
	})

	When("TransportURL consumer finalizer is managed", func() {
		BeforeEach(func() {
			DeferCleanup(k8sClient.Delete, ctx,
				CreateGlanceMessageBusSecret(
					glanceTest.Instance.Namespace,
					glanceTest.RabbitmqSecretName,
				),
			)
			DeferCleanup(infra.DeleteMemcached, infra.CreateMemcached(namespace, glanceTest.MemcachedInstance, memcachedSpec))
			infra.SimulateMemcachedReady(glanceTest.GlanceMemcached)
			DeferCleanup(th.DeleteInstance, CreateGlance(glanceTest.Instance, GetGlanceDefaultSpec(), annotations))
			DeferCleanup(
				mariadb.DeleteDBService,
				mariadb.CreateDBService(
					glanceTest.Instance.Namespace,
					GetGlance(glanceTest.Instance).Spec.DatabaseInstance,
					corev1.ServiceSpec{
						Ports: []corev1.ServicePort{{Port: 3306}}}))

			mariadb.CreateMariaDBDatabase(glanceTest.GlanceDatabaseName.Namespace, glanceTest.GlanceDatabaseName.Name, mariadbv1.MariaDBDatabaseSpec{})
			DeferCleanup(k8sClient.Delete, ctx, mariadb.GetMariaDBDatabase(glanceTest.GlanceDatabaseName))
			acc, accSecret := mariadb.CreateMariaDBAccountAndSecret(glanceTest.GlanceDatabaseAccount, mariadbv1.MariaDBAccountSpec{})
			DeferCleanup(k8sClient.Delete, ctx, acc)
			DeferCleanup(k8sClient.Delete, ctx, accSecret)

			DeferCleanup(keystone.DeleteKeystoneAPI, keystone.CreateKeystoneAPI(glanceTest.Instance.Namespace))

			infra.SimulateTransportURLReady(glanceTest.GlanceTransportURL)
			mariadb.SimulateMariaDBAccountCompleted(glanceTest.GlanceDatabaseAccount)
			mariadb.SimulateMariaDBDatabaseCompleted(glanceTest.GlanceDatabaseName)
			th.SimulateJobSuccess(glanceTest.GlanceDBSync)
			keystone.SimulateKeystoneServiceReady(glanceTest.KeystoneService)
			keystone.SimulateKeystoneEndpointReady(glanceTest.GlanceSingle)
		})

		It("should add the consumer finalizer to the transport secret", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      glanceTest.RabbitmqSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glance.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())
		})

		It("should remove the consumer finalizer from transport secret on CR deletion", func() {
			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      glanceTest.RabbitmqSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glance.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			th.DeleteInstance(GetGlance(glanceTest.Instance))

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      glanceTest.RabbitmqSecretName,
				})
				g.Expect(secret.Finalizers).NotTo(
					ContainElement(glance.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())
		})

		It("should move the finalizer from the old to the new secret on transport rotation", func() {
			oldSecretName := glanceTest.RabbitmqSecretName
			newSecretName := "rabbitmq-secret-rotated"

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      oldSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glance.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())

			newSecret := th.CreateSecret(
				types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      newSecretName,
				},
				map[string][]byte{
					"transport_url": []byte("rabbit://rotated-user:rotated-pass@rabbitmq/fake"),
				},
			)
			DeferCleanup(k8sClient.Delete, ctx, newSecret)

			Eventually(func(g Gomega) {
				transport := infra.GetTransportURL(glanceTest.GlanceTransportURL)
				transport.Status.SecretName = newSecretName
				g.Expect(k8sClient.Status().Update(ctx, transport)).To(Succeed())
			}, timeout, interval).Should(Succeed())

			Eventually(func(g Gomega) {
				secret := th.GetSecret(types.NamespacedName{
					Namespace: glanceTest.Instance.Namespace,
					Name:      newSecretName,
				})
				g.Expect(secret.Finalizers).To(
					ContainElement(glance.TransportConsumerFinalizer))
			}, timeout, interval).Should(Succeed())
		})
	})
})
