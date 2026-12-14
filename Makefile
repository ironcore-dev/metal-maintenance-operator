# Image URL to use all building/pushing image targets
IMG ?= controller:latest
METALPROBE_IMG ?= metalprobe:latest
# YEAR defines the year value used for substituting the YEAR placeholder in the boilerplate header.
YEAR ?= $(shell date +%Y)

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	GOWORK=off "$(CONTROLLER_GEN)" rbac:roleName=manager-role crd webhook paths="./api/..." paths="./internal/..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	GOWORK=off "$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt" paths="./api/..."

.PHONY: fmt
fmt: goimports ## Run goimports against code.
	$(GOIMPORTS) -w .

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: envtest-use
envtest-use: setup-envtest # Run envtest use to set up k8s bin dir
	$(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN)

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run tests.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test $$(go list ./... | grep -v /e2e) -coverprofile cover.out

# TODO(user): To use a different vendor for e2e tests, modify the setup under 'tests/e2e'.
# The default setup assumes Kind is pre-installed and builds/loads the Manager Docker image locally.
# kubectl kuberc is disabled by default for test isolation; enable with:
# - KUBECTL_KUBERC=true
# CertManager is installed by default; skip with:
# - CERT_MANAGER_INSTALL_SKIP=true
KIND_CLUSTER ?= metal-maintenance-operator-test-e2e

.PHONY: setup-test-e2e
setup-test-e2e: ## Set up a Kind cluster for e2e tests if it does not exist
	@command -v $(KIND) >/dev/null 2>&1 || { \
		echo "Kind is not installed. Please install Kind manually."; \
		exit 1; \
	}
	@case "$$($(KIND) get clusters)" in \
		*"$(KIND_CLUSTER)"*) \
			echo "Kind cluster '$(KIND_CLUSTER)' already exists. Skipping creation." ;; \
		*) \
			echo "Creating Kind cluster '$(KIND_CLUSTER)'..."; \
			$(KIND) create cluster --name $(KIND_CLUSTER) ;; \
	esac
	$(MAKE) docker-build IMG=$(IMG)
	$(KIND) load docker-image $(IMG) --name $(KIND_CLUSTER)
	@echo "Installing metal-operator CRDs from module cache..."
	$(KUBECTL) apply -f "$$(go list -mod=mod -m -f '{{.Dir}}' github.com/ironcore-dev/metal-operator)/config/crd/bases/"

.PHONY: test-e2e
test-e2e: setup-test-e2e manifests generate fmt vet ## Run the e2e tests. Expected an isolated environment using Kind.
	KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) go test -tags=e2e ./test/e2e/ -v -ginkgo.v
	$(MAKE) cleanup-test-e2e

.PHONY: cleanup-test-e2e
cleanup-test-e2e: ## Tear down the Kind cluster used for e2e tests
	@$(KIND) delete cluster --name $(KIND_CLUSTER)

.PHONY: lint
lint: golangci-lint ## Run golangci-lint linter
	"$(GOLANGCI_LINT)" run

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	"$(GOLANGCI_LINT)" run --fix

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

.PHONY: add-license
add-license: addlicense ## Add license headers to all go files.
	find . -name '*.go' -exec $(ADDLICENSE) -f hack/license-header.txt {} +

.PHONY: check-license
check-license: addlicense ## Check that every file has a license header present.
	find . -name '*.go' -exec $(ADDLICENSE) -check -c 'IronCore authors' {} +

.PHONY: check
check: check-gen lint test # Generate manifests, code, lint, add licenses, test

.PHONY: check-gen
check-gen: generate manifests docs helm add-license fmt ## Check that generated code and manifests are up to date.

##@ Build

.PHONY: docs
docs: crd-ref-docs ## Run go generate to generate API reference documentation.
	$(eval WORKTREE_GOWORK := $(shell \
		GOWORK_SRC=$$(realpath "$$(git rev-parse --git-common-dir)/../go.work" 2>/dev/null); \
		if [ -f "$$GOWORK_SRC" ] && [ "$$(realpath .)" != "$$(dirname $$GOWORK_SRC)" ]; then \
			TMPFILE=$$(mktemp /tmp/go.work.XXXXXX); \
			REPODIR=$$(realpath "$$(dirname $$GOWORK_SRC)"); \
			GOVERS=$$(awk '/^go /{print $$2; exit}' "$$GOWORK_SRC"); \
			GOVERS=$${GOVERS:-1.24.0}; \
			WORKTREE_REAL=$$(realpath .); \
			printf 'go %s\n\nuse (\n' "$$GOVERS" > $$TMPFILE; \
			printf '\t%s\n' "$$WORKTREE_REAL" >> $$TMPFILE; \
			awk '/^\s*use\s*\(/{f=1;next} f && /^\s*\)\s*$$/{f=0;next} f && /^\s*\.\.\//{ sub(/^\s*\.\.\//, "\t'"$$REPODIR"'/../"); print }' $$GOWORK_SRC \
				| while IFS= read -r line; do \
					entry=$$(echo "$$line" | sed 's/^[[:space:]]*//'); \
					resolved=$$(realpath "$$entry" 2>/dev/null) || continue; \
					[ "$$resolved" = "$$WORKTREE_REAL" ] && continue; \
					echo "$$line"; \
				done | sort -u >> $$TMPFILE; \
			printf ')\n' >> $$TMPFILE; \
			echo $$TMPFILE; \
		else echo off; fi))
	GOWORK=$(WORKTREE_GOWORK) "$(CRD_REF_DOCS)" --source-path=./api --config=./hack/api-reference/config.yaml --renderer=markdown --output-path=./docs/api-reference/api.md
	$(if $(filter-out off,$(WORKTREE_GOWORK)), rm -f $(WORKTREE_GOWORK))

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager cmd/main.go

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/main.go

# If you wish to build the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# Override BASE_IMAGE to build from another registry, e.g.
# make docker-build IMG=<img> BASE_IMAGE=docker.io/library/golang:1.26
.PHONY: docker-build
docker-build: ## Build docker image with the manager.
	$(CONTAINER_TOOL) build --target manager $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) -t ${IMG} .

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	$(CONTAINER_TOOL) push ${IMG}

.PHONY: docker-build-metalprobe
docker-build-metalprobe: ## Build the metalprobe image (discovery boot agent).
	$(CONTAINER_TOOL) build --target probe -t ${METALPROBE_IMG} .

.PHONY: docker-push-metalprobe
docker-push-metalprobe: ## Push the metalprobe image.
	$(CONTAINER_TOOL) push ${METALPROBE_IMG}

# PLATFORMS defines the target platforms for the manager image be built to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - be able to use docker buildx. More info: https://docs.docker.com/build/buildx/
# - have enabled BuildKit. More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image to your registry (i.e. if you do not set a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To adequately provide solutions that are compatible with multiple platforms, you should consider using this option.
PLATFORMS ?= linux/arm64,linux/amd64,linux/s390x,linux/ppc64le
.PHONY: docker-buildx
docker-buildx: ## Build and push docker image for the manager for cross-platform support
	# copy existing Dockerfile and insert --platform=${BUILDPLATFORM} into Dockerfile.cross, and preserve the original Dockerfile
	sed -e '1 s/\(^FROM\)/FROM --platform=\$$\{BUILDPLATFORM\}/; t' -e ' 1,// s//FROM --platform=\$$\{BUILDPLATFORM\}/' Dockerfile > Dockerfile.cross
	- $(CONTAINER_TOOL) buildx create --name metal-maintenance-operator-builder
	$(CONTAINER_TOOL) buildx use metal-maintenance-operator-builder
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) --target manager $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) --tag ${IMG} -f Dockerfile.cross .
	- $(CONTAINER_TOOL) buildx rm metal-maintenance-operator-builder
	rm Dockerfile.cross

.PHONY: build-installer
build-installer: manifests generate kustomize ## Generate a consolidated YAML with CRDs and deployment.
	mkdir -p dist
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default > dist/install.yaml

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd )"; rc=$$?; \
	[ $$rc -eq 0 ] || exit $$rc; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" apply -f -; else echo "No CRDs to install; skipping."; fi

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	@out="$$( "$(KUSTOMIZE)" build config/crd )"; rc=$$?; \
	[ $$rc -eq 0 ] || exit $$rc; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -; else echo "No CRDs to delete; skipping."; fi

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" apply -f -

.PHONY: undeploy
undeploy: kustomize ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint
KUBEBUILDER ?= $(LOCALBIN)/kubebuilder
GOIMPORTS ?= $(LOCALBIN)/goimports
ADDLICENSE ?= $(LOCALBIN)/addlicense
CRD_REF_DOCS ?= $(LOCALBIN)/crd-ref-docs
PERCLI ?= $(LOCALBIN)/percli
PERSES_SERVER ?= $(LOCALBIN)/perses

## Tool Versions
KUSTOMIZE_VERSION ?= v5.8.1
CONTROLLER_TOOLS_VERSION ?= v0.22.0

#ENVTEST_VERSION is the controller-runtime version to use for setup-envtest, derived from go.mod
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v")


#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

GOLANGCI_LINT_VERSION ?= v2.13.1
KUBEBUILDER_VERSION ?= v4.16.0
GOIMPORTS_VERSION ?= v0.45.0
ADDLICENSE_VERSION ?= v1.1.1
CRD_REF_DOCS_VERSION ?= v0.2.0
PERSES_VERSION ?= v0.55.0-beta.1

.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
$(KUSTOMIZE): $(LOCALBIN)
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.

# $(wildcard) ensures Make tracks changes to the config file if it exists
$(GOLANGCI_LINT): $(LOCALBIN) $(wildcard .custom-gcl.yml)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
	@test -f .custom-gcl.yml && { \
		echo "Building custom golangci-lint with plugins..." && \
		$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
		mv -f $(LOCALBIN)/golangci-lint-custom $(GOLANGCI_LINT); \
	} || true

.PHONY: kubebuilder
kubebuilder: $(KUBEBUILDER) ## Download kubebuilder locally if necessary.
$(KUBEBUILDER): $(LOCALBIN)
	$(call go-install-tool,$(KUBEBUILDER),sigs.k8s.io/kubebuilder/v4,$(KUBEBUILDER_VERSION))

.PHONY: goimports
goimports: $(GOIMPORTS) ## Download goimports locally if necessary.
$(GOIMPORTS): $(LOCALBIN)
	$(call go-install-tool,$(GOIMPORTS),golang.org/x/tools/cmd/goimports,$(GOIMPORTS_VERSION))

.PHONY: crd-ref-docs
crd-ref-docs: $(CRD_REF_DOCS) ## Download crd-ref-docs locally if necessary.
$(CRD_REF_DOCS): $(LOCALBIN)
	$(call go-install-tool,$(CRD_REF_DOCS),github.com/elastic/crd-ref-docs,$(CRD_REF_DOCS_VERSION))

.PHONY: addlicense
addlicense: $(ADDLICENSE) ## Download addlicense locally if necessary.
$(ADDLICENSE): $(LOCALBIN)
	$(call go-install-tool,$(ADDLICENSE),github.com/google/addlicense,$(ADDLICENSE_VERSION))

.PHONY: percli
percli: $(PERCLI) ## Download percli locally if necessary.

.PHONY: perses-server
perses-server: $(PERSES_SERVER) ## Download perses server locally if necessary.

# Both binaries are bundled in the same Perses release tarball; a single stamp file
# serialises the download so 'make -j' cannot trigger two concurrent extractions.
PERSES_STAMP := $(LOCALBIN)/.perses-$(PERSES_VERSION)

$(PERSES_STAMP): $(LOCALBIN)
	@[ -f "$(PERCLI)-$(PERSES_VERSION)" ] && [ -f "$(PERSES_SERVER)-$(PERSES_VERSION)" ] || { \
		set -e; \
		OS=$$(go env GOOS); \
		ARCH=$$(go env GOARCH); \
		VERSION_BARE=$$(echo "$(PERSES_VERSION)" | sed 's/^v//'); \
		TARBALL="perses_$${VERSION_BARE}_$${OS}_$${ARCH}.tar.gz"; \
		CHECKSUMS="perses_$${VERSION_BARE}_checksums.txt"; \
		BASE_URL="https://github.com/perses/perses/releases/download/$(PERSES_VERSION)"; \
		TMPDIR=$$(mktemp -d); \
		echo "Downloading Perses $(PERSES_VERSION)..."; \
		curl -fsSL "$${BASE_URL}/$${TARBALL}" -o "$${TMPDIR}/$${TARBALL}"; \
		curl -fsSL "$${BASE_URL}/$${CHECKSUMS}" -o "$${TMPDIR}/$${CHECKSUMS}"; \
		(cd "$${TMPDIR}" && grep "[[:space:]]$${TARBALL}$$" "$${CHECKSUMS}" | sha256sum --check); \
		tar -xzf "$${TMPDIR}/$${TARBALL}" -C "$${TMPDIR}" percli perses plugins-archive; \
		mv "$${TMPDIR}/percli" "$(PERCLI)-$(PERSES_VERSION)"; \
		mv "$${TMPDIR}/perses" "$(PERSES_SERVER)-$(PERSES_VERSION)"; \
		rm -rf "$(LOCALBIN)/plugins-archive"; \
		mv "$${TMPDIR}/plugins-archive" "$(LOCALBIN)/plugins-archive"; \
		rm -rf "$${TMPDIR}"; \
	}
	@ln -sfn "$$(realpath "$(LOCALBIN)/plugins-archive")" "plugins-archive"
	@touch "$@"

$(PERCLI): $(PERSES_STAMP)
	@ln -sf "$$(realpath "$(PERCLI)-$(PERSES_VERSION)")" "$(PERCLI)"

$(PERSES_SERVER): $(PERSES_STAMP)
	@ln -sf "$$(realpath "$(PERSES_SERVER)-$(PERSES_VERSION)")" "$(PERSES_SERVER)"

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef

##@ Helm Deployment

## Helm binary to use for deploying the chart
HELM ?= helm
## Namespace to deploy the Helm release
HELM_NAMESPACE ?= metal-maintenance-operator-system
## Name of the Helm release
HELM_RELEASE ?= metal-maintenance-operator
## Path to the Helm chart directory
HELM_CHART_DIR ?= dist/chart
## Additional arguments to pass to helm commands
HELM_EXTRA_ARGS ?=

.PHONY: helm
helm: build-installer kubebuilder ## Regenerate dist/chart/ from dist/install.yaml (use --force for v4.16.0 breaking changes).
	"$(KUBEBUILDER)" edit --plugins=helm/v2-alpha

.PHONY: helm-force
helm-force: build-installer kubebuilder ## Regenerate dist/chart/ from dist/install.yaml (use --force for v4.16.0 breaking changes).
	"$(KUBEBUILDER)" edit --plugins=helm/v2-alpha --force

.PHONY: install-helm
install-helm: ## Install the latest version of Helm with checksum verification.
	@command -v $(HELM) >/dev/null 2>&1 || { \
		echo "Installing Helm..." && \
		OS=$$(go env GOOS) && ARCH=$$(go env GOARCH) && \
		VERSION=$$(curl -fsSL https://api.github.com/repos/helm/helm/releases/latest | grep '"tag_name"' | cut -d'"' -f4) && \
		TARBALL="helm-$${VERSION}-$${OS}-$${ARCH}.tar.gz" && \
		TMPDIR=$$(mktemp -d) && \
		curl -fsSL "https://get.helm.sh/$${TARBALL}" -o "$${TMPDIR}/$${TARBALL}" && \
		curl -fsSL "https://get.helm.sh/$${TARBALL}.sha256sum" -o "$${TMPDIR}/$${TARBALL}.sha256sum" && \
		(cd "$${TMPDIR}" && sha256sum --check "$${TARBALL}.sha256sum") && \
		tar -xzf "$${TMPDIR}/$${TARBALL}" -C "$${TMPDIR}" "$${OS}-$${ARCH}/helm" && \
		sudo mv "$${TMPDIR}/$${OS}-$${ARCH}/helm" /usr/local/bin/helm && \
		rm -rf "$${TMPDIR}"; \
	}

.PHONY: helm-deploy
helm-deploy: install-helm ## Deploy manager to the K8s cluster via Helm. Specify an image with IMG.
	IMG="$(IMG)"; $(HELM) upgrade --install $(HELM_RELEASE) $(HELM_CHART_DIR) \
		--namespace $(HELM_NAMESPACE) \
		--create-namespace \
		--set manager.image.repository=$${IMG%:*} \
		--set manager.image.tag=$${IMG##*:} \
		--wait \
		--timeout 5m \
		$(HELM_EXTRA_ARGS)

.PHONY: helm-uninstall
helm-uninstall: ## Uninstall the Helm release from the K8s cluster.
	$(HELM) uninstall $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

.PHONY: helm-test
helm-test: ## Run Helm unit tests (requires helm-unittest plugin).
	$(HELM) unittest "$(HELM_CHART_DIR)" $(HELM_EXTRA_ARGS)

.PHONY: helm-status
helm-status: ## Show Helm release status.
	$(HELM) status $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

.PHONY: helm-history
helm-history: ## Show Helm release history.
	$(HELM) history $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

.PHONY: helm-rollback
helm-rollback: ## Rollback to previous Helm release.
	$(HELM) rollback $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

##@ Dashboards

## Paths for dashboard source and generated JSON output
DASHBOARDS_SRC   ?= dashboards
DASHBOARDS_BUILT ?= dashboards/built
## Optional path to a topology config YAML (overrides the embedded dashboards/common/config.yaml).
## Relative paths are resolved from the repo root.
## Example: make dashboard-build DASHBOARD_CONFIG=dashboards/common/sci-config.yaml
## Note: only firmware-version-compliance uses this; firmware-upgrade-fleet-status ignores it.
DASHBOARD_CONFIG ?=
## Perses project name — must match the shared instance
PERSES_PROJECT   ?= metal-maintenance-operator
## Perses server endpoint (override to target the shared instance)
PERSES_PORT      ?= 8088
PERSES_URL       ?= http://localhost:$(PERSES_PORT)

.PHONY: dashboard-build
dashboard-build: percli ## Build all dashboards from Go source to JSON.
	@mkdir -p "$(DASHBOARDS_BUILT)"
	@for json in "$(DASHBOARDS_BUILT)"/*.json; do \
		[ -f "$${json}" ] || continue; \
		name=$$(basename "$${json}" .json); \
		[ -f "$(DASHBOARDS_SRC)/$${name}/main.go" ] || { echo "Removing orphaned: $${name}.json"; rm -f "$${json}"; }; \
	done
	@for dir in $(DASHBOARDS_SRC)/*/; do \
		[ -f "$${dir}main.go" ] || continue; \
		name=$$(basename "$${dir}"); \
		echo "Building dashboard: $${name}"; \
		tmp="$(DASHBOARDS_BUILT)/$${name}.json.tmp"; \
		(cd "$(DASHBOARDS_SRC)" && "$(PERCLI)" dac build -f "$${name}/main.go" -ojson -m stdout $(if $(DASHBOARD_CONFIG),-- -config "$(abspath $(DASHBOARD_CONFIG))")) > "$${tmp}" \
			|| { rm -f "$${tmp}"; exit 1; }; \
		mv "$${tmp}" "$(DASHBOARDS_BUILT)/$${name}.json"; \
	done

.PHONY: dashboard-lint
dashboard-lint: dashboard-build ## Lint all built dashboards.
	"$(PERCLI)" lint -d "$(DASHBOARDS_BUILT)"

.PHONY: dashboard-apply
dashboard-apply: dashboard-build ## Apply built dashboards to a running Perses instance.
	"$(PERCLI)" login $(if $(PERSES_TOKEN),--token "$(PERSES_TOKEN)") "$(PERSES_URL)"
	"$(PERCLI)" apply -d "$(DASHBOARDS_BUILT)"

.PHONY: dashboard-clean
dashboard-clean: percli ## Delete all dashboards in the Perses project and remove built JSON files.
	"$(PERCLI)" login $(if $(PERSES_TOKEN),--token "$(PERSES_TOKEN)") "$(PERSES_URL)"
	"$(PERCLI)" delete Dashboard --all --project "$(PERSES_PROJECT)"
	find "$(DASHBOARDS_BUILT)" -name '*.json' -delete

.PHONY: dashboard-reset
dashboard-reset: ## Delete all dashboards then reapply from source.
	$(MAKE) dashboard-clean
	$(MAKE) dashboard-apply

.PHONY: perses-start
perses-start: perses-server ## Start a local Perses server for dashboard development.
	@echo "Starting local Perses at $(PERSES_URL) (plugin loading takes ~15s)..."
	"$(PERSES_SERVER)" -config "$(DASHBOARDS_SRC)/dev-config.yaml" -web.listen-address "127.0.0.1:$(PERSES_PORT)"

.PHONY: dashboard-watch
dashboard-watch: percli ## Watch dashboard source for changes and rebuild JSON (run alongside perses-start).
	@echo "Watching $(DASHBOARDS_SRC) for changes (Ctrl+C to stop). Run 'make perses-start' in a separate terminal first."
	(cd "$(DASHBOARDS_SRC)" && "$(PERCLI)" dac watch . -ojson)
