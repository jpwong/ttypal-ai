BINARY   := ttypal
PREFIX   ?= /usr/local
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//')
LDFLAGS  := -s -w -X gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version.Version=$(VERSION)
GORELEASER ?= goreleaser

.PHONY: all build vet test fmt install clean snapshot release version dist macapp desktop

all: build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/$(BINARY) ./cmd/ttypal
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-launcher ./cmd/ttypal-launcher

vet:
	go vet ./...

test: vet
	go test ./...

test-race:
	go test -race ./...

fmt:
	gofmt -w $$(git ls-files '*.go')

install: build
	install -d $(DESTDIR)$(PREFIX)/bin
	install -m0755 dist/$(BINARY) $(DESTDIR)$(PREFIX)/bin/$(BINARY)
	install -m0755 dist/$(BINARY)-launcher $(DESTDIR)$(PREFIX)/bin/$(BINARY)-launcher

clean:
	rm -rf dist build

# macOS desktop bundle: build/macos/<arch>/ttypal.app plus release zips.
# Cross-compiles from any host; see scripts/build-macos-app.sh --help.
macapp:
	./scripts/build-macos-app.sh

# Every desktop platform, packaged the way the portal publishes it.
desktop:
	./scripts/build-desktop.sh

# Local dry run of the release pipeline, no upload.
snapshot:
	$(GORELEASER) release --snapshot --clean

# Needs a clean tree and a pushed tag.
release:
	@test -z "$$(git status --porcelain)" || (echo "working tree is not clean; commit first"; exit 1)
	@git describe --tags --exact-match >/dev/null 2>&1 || (echo "HEAD is not tagged; tag the release first"; exit 1)
	$(GORELEASER) release --clean

version:
	@echo $(VERSION)
