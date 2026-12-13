# The workspace images a box runs. See README.md.

BASE_IMAGE ?= dax-workspace-base:latest

# Each toolchain's version is the host's unless given. A fragment whose
# version is empty fails its build and names the argument to pass.
GO_VERSION ?= $(shell go env GOVERSION 2>/dev/null | sed 's/^go//')
NODE_VERSION ?= $(shell node --version 2>/dev/null | sed 's/^v//')
PNPM_VERSION ?= $(shell pnpm --version 2>/dev/null)
RUST_VERSION ?= $(shell rustc --version 2>/dev/null | awk '{print $$2}')
UV_VERSION ?= $(shell uv --version 2>/dev/null | awk '{print $$2}')
# The Python versions uv has installed for itself, unique and in order.
UV_PYTHONS ?= $(shell uv python list --only-installed --python-preference only-managed 2>/dev/null | awk '{print $$1}' | sed -n 's/^cpython-\([0-9.]*\)-.*/\1/p' | sort -uV | paste -sd ' ' -)

# The fragments to stack on the base, in order: each is a directory under
# toolchains/.
TOOLCHAINS ?= go
# The build's architecture is the host's: BuildKit sets TARGETARCH.
RUNTIMES ?= runc runsc kata
IMAGE ?= dax-workspace-go:latest

# Every version is passed to every fragment's build; a fragment reads the
# ones it names.
VERSION_ARGS = \
  --build-arg GO_VERSION='$(GO_VERSION)' \
  --build-arg NODE_VERSION='$(NODE_VERSION)' \
  --build-arg PNPM_VERSION='$(PNPM_VERSION)' \
  --build-arg RUST_VERSION='$(RUST_VERSION)' \
  --build-arg UV_VERSION='$(UV_VERSION)' \
  --build-arg UV_PYTHONS='$(UV_PYTHONS)'

.PHONY: all base go toolchains versions parity

all: base go

# The directory is named base, so this is phony.
base:
	docker build -t $(BASE_IMAGE) base

# Each named fragment builds on the image before it. The tags are cumulative
# (dax-workspace-go, then dax-workspace-go-node, ...), so the last one holds
# the whole stack, and its name is printed.
toolchains: base
	@set -e; \
	prev=$(BASE_IMAGE); \
	tag=dax-workspace; \
	for name in $(TOOLCHAINS); do \
	  test -f toolchains/$$name/Dockerfile || { echo "no toolchain '$$name': see toolchains/" >&2; exit 1; }; \
	  tag="$$tag-$$name"; \
	  echo "==> $$tag:latest"; \
	  docker build --build-arg BASE=$$prev $(VERSION_ARGS) -t $$tag:latest toolchains/$$name; \
	  prev=$$tag:latest; \
	done; \
	echo "built $$prev"

go:
	$(MAKE) toolchains TOOLCHAINS=go

# The versions a toolchain build will use, so a person can see them first.
versions:
	@printf '%-14s %s\n' \
	  GO_VERSION "$(or $(GO_VERSION),(none))" \
	  NODE_VERSION "$(or $(NODE_VERSION),(none))" \
	  PNPM_VERSION "$(or $(PNPM_VERSION),(none))" \
	  RUST_VERSION "$(or $(RUST_VERSION),(none))" \
	  UV_VERSION "$(or $(UV_VERSION),(none))" \
	  UV_PYTHONS "$(or $(UV_PYTHONS),(none))"

parity:
	./parity.sh $(IMAGE) $(RUNTIMES)
