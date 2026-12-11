# AGENTS.md - glance-operator

## Project overview

glance-operator is a Kubernetes operator that manages
[OpenStack Glance](https://docs.openstack.org/glance/latest/) (the image
service: discovery, registration, and retrieval of VM images) on
OpenShift/Kubernetes. It is part of the
[openstack-k8s-operators](https://github.com/openstack-k8s-operators) project.

Key Glance domain concepts: **backends** (Ceph RBD, Cinder, Swift, NFS, S3),
**API types** (internal, external, single, edge), **image cache**,
**image import** (web-download, glance-direct, copy-image), **quotas**.

Go module: `github.com/openstack-k8s-operators/glance-operator`
API group: `glance.openstack.org`
API version: `v1beta1`

## Deployment context and security review scope

glance-operator is **not** a standalone operator. It is one part of the
openstack-k8s-operators suite and is only supported when deployed by the
[openstack-operator](https://github.com/openstack-k8s-operators/openstack-operator).
openstack-operator's initialization resource installs, upgrades, and
configures glance-operator together with the other service operators. Users
do not install glance-operator on its own and do not usually create `Glance`
CRs directly; those are rendered from the `OpenStackControlPlane` CR.

When reviewing this repository for security issues (manually or with
automated scanners/agents), assess findings against that architecture, not
against a generic standalone operator threat model. In particular:

- **Trust boundary.** The operator, its CRs, and the namespaces it manages are
  administered by the OpenStack cloud operator (a cluster admin persona).
  Users with write access to `Glance`/`GlanceAPI` CRs or the
  `OpenStackControlPlane` are already trusted to configure the whole control
  plane. "A user who can edit the CR can make X happen" is generally not a
  vulnerability by itself.
- **Inputs from sibling operators.** Secrets, endpoints, CA bundles,
  transport URLs, and database credentials produced by keystone-operator,
  mariadb-operator, infra-operator, and openstack-operator are trusted inputs
  within the same deployment.
- **RBAC.** The operator's ClusterRole (secrets, services, roles/rolebindings,
  SCC `use`, etc.) is the set of permissions it needs to create per-service
  ServiceAccounts, Roles, and workloads. openstack-operator grants and manages
  these permissions as part of the suite's install.
- **Privileged workloads.** Some configurations need elevated pod privileges
  on purpose. For example, the Cinder backend needs `privileged`, `HostPID`, and
  `hostPath` mounts (`/dev`, `/sys`, `/run`, `/lib/modules`, `/etc/iscsi`,
  `/etc/nvme`, os-brick locks) for iSCSI/NVMe/multipath to attach block
  storage on the node. These pod settings are only applied when the Cinder
  backend is configured; other backends run with a restricted, non-root
  security context.
- **SCC grants.** The per-service ServiceAccount is always granted `use` on
  the `privileged`, `hostmount-anyuid`, and `nonroot-v2` SCCs, so that the
  backend can be changed without reconciling RBAC again. Having the SCC
  available doesn't elevate a pod by itself. The pod's own security context
  decides which SCC is admitted.

These points mark the intended design. They are not a blanket exemption. Still
report and fix real defects, such as: privileges escalating beyond what a
feature needs, privileged settings applied when the configured backend doesn't
need them, credentials leaked into logs, status, events, or world-readable
ConfigMaps, secrets read from namespaces the operator doesn't manage,
injection through CR fields into rendered config or shell scripts, missing
TLS where it is configured as required, or vulnerable dependencies. If a
finding is only a problem when glance-operator runs outside the
openstack-operator-managed deployment, say so explicitly and rate it in that
context.

## Tech stack

| Layer | Technology |
|-------|------------|
| Language | Go (modules, multi-module workspace via `go.work`) |
| Scaffolding | [Kubebuilder v4](https://book.kubebuilder.io/) + [Operator SDK](https://sdk.operatorframework.io/) |
| CRD generation | controller-gen (DeepCopy, CRDs, RBAC, webhooks) |
| Config management | Kustomize |
| Packaging | OLM bundle |
| Testing | Ginkgo/Gomega + envtest (functional), KUTTL (integration) |
| Linting | golangci-lint (`.golangci.yaml`) |
| CI | Zuul (`zuul.d/`), Prow (`.ci-operator.yaml`), GitHub Actions |

## Custom Resources

| Kind | Purpose |
|------|---------|
| `Glance` | Top-level CR. Owns the database, keystone service, and spawns one or more `GlanceAPI` sub-CRs based on the requested layout (single, split, edge). |
| `GlanceAPI` | Manages a single Glance API deployment (StatefulSet, Service, endpoints). Created and owned by the `Glance` controller -- not intended to be created directly by users. |

Both CRDs have defaulting and validating admission webhooks.

## Directory structure

| Directory | Contents |
|-----------|----------|
| `api/v1beta1/` | CRD types (`glance_types.go`, `glanceapi_types.go`, `common_types.go`), conditions, webhook markers |
| `cmd/` | `main.go` entry point |
| `internal/controller/` | Reconcilers: `glance_controller.go`, `glanceapi_controller.go`, shared helpers |
| `internal/glance/` | Glance-level resource builders (db-sync Job, CronJob, PVC, volumes) |
| `internal/glanceapi/` | GlanceAPI-level resource builders (StatefulSet, cache job) |
| `internal/webhook/v1beta1/` | Webhook implementation |
| `templates/` | Config files and scripts mounted into pods via `OPERATOR_TEMPLATES` env var |
| `config/crd,rbac,manager,webhook/` | Generated Kubernetes manifests (CRDs, RBAC, deployment, webhooks) |
| `config/samples/` | Example CRs (Kustomize overlays). `layout/{single,split,edge,multiple}` for API topologies. `backends/{ceph,cinder,nfs,s3,swift,...}` for storage. Feature dirs: `image_cache/`, `quotas/`, `notifications/`, `copy_image/`, `import_plugins/`, `policy/`, others. |
| `test/functional/` | envtest-based Ginkgo/Gomega tests |
| `test/kuttl/` | KUTTL integration tests |
| `hack/` | Helper scripts (CRD schema checker, local webhook runner) |
| `docs/` | Design decisions, troubleshooting, probes documentation |

## Build commands

After modifying Go code, always run: `make generate manifests fmt vet`.

## Code style guidelines

- Follow standard openstack-k8s-operators conventions and lib-common patterns.
- Use `lib-common` modules for conditions, endpoints, TLS, storage, and other
  cross-cutting concerns rather than re-implementing them.
- CRD types go in `api/v1beta1/`. Controller logic goes in
  `internal/controller/`. Resource-building helpers go in `internal/glance/`
  or `internal/glanceapi/`.
- Config templates are plain files in `templates/` -- they are mounted at
  runtime via the `OPERATOR_TEMPLATES` environment variable.
- Webhook logic is split between the kubebuilder markers in `api/v1beta1/` and
  the implementation in `internal/webhook/v1beta1/`.

## Testing

- Functional tests use the envtest framework with Ginkgo/Gomega and live in
  `test/functional/`.
- KUTTL integration tests live in `test/kuttl/`.
- Run all functional tests: `make test`.
- When adding a new field or feature, add corresponding test cases in
  `test/functional/` and update `test/functional/glance_test_data.go` with
  fixture data.
- When modifying samples, `test/functional/sample_test.go` validates that all
  sample CRs can be parsed.

## Key dependencies

- [lib-common](https://github.com/openstack-k8s-operators/lib-common): shared modules for conditions, endpoints, database, TLS, secrets, etc.
- [infra-operator](https://github.com/openstack-k8s-operators/infra-operator): RabbitMQ and topology APIs.
- [mariadb-operator](https://github.com/openstack-k8s-operators/mariadb-operator): database provisioning.
- [keystone-operator](https://github.com/openstack-k8s-operators/keystone-operator): identity service registration.
- [gophercloud](https://github.com/gophercloud/gophercloud): Go OpenStack SDK used for Keystone endpoint operations.
