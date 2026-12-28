# Build and check squirrel. Uses the local Go toolchain if present, otherwise Docker (scripts/go).
GO      := scripts/go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/wymp/squirrel/internal/version.Version=$(VERSION)
CMDS    := squirrel-manager squirrel-helper squirrel-provision

.PHONY: all check fmt vet lint test build build-arm64 clean

all: check build

check: fmt vet lint test

fmt:
	@out="$$($(GO) fmt ./...)"; if [ -n "$$out" ]; then echo "gofmt changed:"; echo "$$out"; exit 1; fi

vet:
	$(GO) vet ./...

# The same linter CI runs.
lint:
	$(GO) run honnef.co/go/tools/cmd/staticcheck@latest ./...

test:
	$(GO) test ./...

build:
	@for c in $(CMDS); do $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/$$c ./cmd/$$c || exit 1; done

build-arm64:
	@for c in $(CMDS); do GOOS=linux GOARCH=arm64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/linux-arm64/$$c ./cmd/$$c || exit 1; done

clean:
	rm -rf bin build dist

# squirrel-provision on its own, for the computers that provision units (a factory's, a self-builder's): archives for
# Linux, macOS and Windows in dist/provision/, with SHA256SUMS.
PROVISION_TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64
.PHONY: provision-dist
provision-dist:
	rm -rf dist/provision && mkdir -p dist/provision
	@for t in $(PROVISION_TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		name=squirrel-provision_$(DEB_VERSION)_$${os}_$${arch}; dir=build/provision/$$name; \
		rm -rf $$dir && mkdir -p $$dir && \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $$dir/squirrel-provision$$ext ./cmd/squirrel-provision && \
		cp LICENSE packaging/provision/README.txt $$dir/ || exit 1; \
		if [ $$os = windows ]; then (cd build/provision && zip -qr ../../dist/provision/$$name.zip $$name) || exit 1; \
		else tar -C build/provision -czf dist/provision/$$name.tar.gz $$name || exit 1; fi; \
	done
	cd dist/provision && sha256sum squirrel-provision_* > SHA256SUMS && cat SHA256SUMS

# Debian package: make deb ARCH=arm64 (default) or ARCH=amd64. Uses Docker's goreleaser/nfpm image. nfpm doesn't
# expand variables in file paths, so the config is rendered per architecture first.
ARCH ?= arm64
DEB_VERSION ?= $(shell v=$$(git describe --tags --match 'v[0-9]*' 2>/dev/null) && echo "$${v\#v}" | sed 's/-/~/g' || echo "0.0.0~git$$(git rev-parse --short HEAD 2>/dev/null || echo dev)")
.PHONY: deb
deb:
	@for c in $(CMDS); do GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/linux-$(ARCH)/$$c ./cmd/$$c || exit 1; done
	@mkdir -p dist
	sed 's/$${ARCH}/$(ARCH)/g' packaging/nfpm.yaml > dist/nfpm-$(ARCH).yaml
	docker run --rm --user "$$(id -u):$$(id -g)" -v "$(CURDIR):/src" -w /src -e VERSION=$(DEB_VERSION) -e ARCH=$(ARCH) \
		goreleaser/nfpm:latest package --config dist/nfpm-$(ARCH).yaml --packager deb --target dist/

# The keyring package: merges every key in $(KEYS_DIR) into one armored keyring. Its version and timestamps come from
# the last commit that changed the keys, so every release builds a byte-identical package until the keys change.
KEYS_DIR ?= packaging/keyring/keys
KEYS_EPOCH := $(shell git log -1 --format=%ct -- $(KEYS_DIR) 2>/dev/null)
KEYS_EPOCH := $(if $(KEYS_EPOCH),$(KEYS_EPOCH),$(shell date -u +%s))
KEYRING_VERSION ?= $(shell date -u -d @$(KEYS_EPOCH) +%Y.%m.%d.%H%M)
.PHONY: deb-keyring
deb-keyring:
	@ls $(KEYS_DIR)/*.asc >/dev/null 2>&1 || { echo "no keys in $(KEYS_DIR); see docs/maintainers/apt-signing.md"; exit 1; }
	@mkdir -p dist/keyring
	@h="$$(mktemp -d)"; trap 'rm -rf "$$h"' EXIT; \
		gpg --homedir "$$h" --batch --quiet --import $(KEYS_DIR)/*.asc && \
		gpg --homedir "$$h" --batch --armor --export > dist/keyring/squirrel-archive-keyring.asc
	docker run --rm --user "$$(id -u):$$(id -g)" -v "$(CURDIR):/src" -w /src -e KEYRING_VERSION=$(KEYRING_VERSION) -e SOURCE_DATE_EPOCH=$(KEYS_EPOCH) \
		goreleaser/nfpm:latest package --config packaging/keyring/nfpm.yaml --packager deb --target dist/

# The bundled tools (squirrel-syncthing, -restic, -rest-server, -caddy) at the versions in packaging/tools/.
TOOLS := syncthing restic rest-server caddy
.PHONY: deb-tools
deb-tools:
	@for t in $(TOOLS); do scripts/package-tool $$t $(ARCH) || exit 1; done
