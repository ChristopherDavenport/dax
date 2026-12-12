# The workspace images a box runs. See README.md.

BASE_IMAGE ?= dax-workspace-base:latest
GO_IMAGE ?= dax-workspace-go:latest
GO_VERSION ?= 1.26.12
# The build's architecture is the host's: BuildKit sets TARGETARCH.
RUNTIMES ?= runc runsc kata
IMAGE ?= dax-workspace-go:latest

.PHONY: all base go parity

all: base go

# The directories are named base and go, so these are phony.
base:
	docker build -t $(BASE_IMAGE) base

go: base
	docker build --build-arg BASE=$(BASE_IMAGE) --build-arg GO_VERSION=$(GO_VERSION) -t $(GO_IMAGE) go

parity:
	./parity.sh $(IMAGE) $(RUNTIMES)
