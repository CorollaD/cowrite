# Go comes from PATH; go.mod's `go` line makes it fetch the right
# toolchain itself (GOTOOLCHAIN=auto). Where the PATH install is broken,
# point GO at a working binary: `make GO=/path/to/go build`, or export it.
# If GO is unset and a toolchain Go already downloaded for this platform
# sits in the module cache, that one is used.
HOST_OS   := $(shell uname -s | tr A-Z a-z)
HOST_ARCH := $(shell uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')
CACHED_GO := $(shell ls -d $(HOME)/go/pkg/mod/golang.org/toolchain@*-go1.26.*.$(HOST_OS)-$(HOST_ARCH)/bin/go 2>/dev/null | sort -V | tail -1)
GO ?= $(if $(CACHED_GO),$(CACHED_GO),go)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test fmt run tidy vet release clean desktop desktop-dev desktop-test

build:
	CGO_ENABLED=1 $(GO) build -ldflags "$(LDFLAGS)" -o bin/cowrite ./cmd/cowrite

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

run: build
	./bin/cowrite

tidy:
	GOFLAGS=-mod=mod $(GO) mod tidy

# Cross-compiles for the platforms people actually run this on. CGO is off
# throughout (modernc sqlite is pure Go), so these need no C toolchain.
release:
	@mkdir -p dist
	@for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64; do \
		os=$${target%/*}; arch=$${target#*/}; \
		ext=""; [ "$$os" = "windows" ] && ext=".exe"; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch \
			$(GO) build -ldflags "$(LDFLAGS)" \
			-o dist/cowrite-$$os-$$arch$$ext ./cmd/cowrite || exit 1; \
	done
	@echo "built:" && ls -lh dist/

# The desktop app (Electron, needs Node 22+). The Go server is built by
# desktop/scripts/build-server.js, which reads GO from the environment.
#
# npm writes node_modules/.package-lock.json only once an install finishes, so
# an interrupted `npm ci` is run again rather than taken for a complete one.
DESKTOP_DEPS := desktop/node_modules/.package-lock.json
$(DESKTOP_DEPS): desktop/package.json desktop/package-lock.json
	cd desktop && npm ci
	@touch $@

desktop-dev: $(DESKTOP_DEPS)
	cd desktop && GO="$(GO)" npm start

desktop-test: $(DESKTOP_DEPS)
	cd desktop && GO="$(GO)" node scripts/build-server.js && npm test

# Installers for this platform, in dist/desktop. For another architecture:
# make desktop DESKTOP_ARGS=--arm64
desktop: $(DESKTOP_DEPS)
	cd desktop && GO="$(GO)" npm run dist -- $(DESKTOP_ARGS)

clean:
	rm -rf bin dist desktop/build
