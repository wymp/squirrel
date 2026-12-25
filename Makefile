# Build and check squirrel. Uses the local Go toolchain if present, otherwise Docker (scripts/go).
GO      := scripts/go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/wymp/squirrel/internal/version.Version=$(VERSION)
CMDS    := squirrel-manager squirrel-helper squirrel-provision

.PHONY: all check fmt vet test build build-arm64 clean

all: check build

check: fmt vet test

fmt:
	@out="$$($(GO) fmt ./...)"; if [ -n "$$out" ]; then echo "gofmt changed:"; echo "$$out"; exit 1; fi

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

build:
	@for c in $(CMDS); do $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/$$c ./cmd/$$c || exit 1; done

build-arm64:
	@for c in $(CMDS); do GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/linux-arm64/$$c ./cmd/$$c || exit 1; done

clean:
	rm -rf bin
