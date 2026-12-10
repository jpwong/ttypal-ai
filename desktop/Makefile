SHELL := /bin/sh
GO ?= go
BIN := build/bin
CORE := cmd/ttypal

.PHONY: all core build dev test clean

all: build

# The shell is released with the matching core binary next to it.
core:
	mkdir -p $(BIN)
	cd .. && $(GO) build -o desktop/$(BIN)/ttypal ./$(CORE)

# Release build: Wails' purego backend with GTK3 + WebKit2GTK 4.1. No cgo and no
# development headers are needed at build time: the GTK/WebKit libraries are
# opened with dlopen at startup, so the same binary runs on every distribution
# that still ships libgtk-3.so.0 and libwebkit2gtk-4.1.so.0 (Ubuntu 20.04+,
# Debian 11+, RHEL 9, Arch).
build: core
	CGO_ENABLED=0 $(GO) build -tags purego,gtk3 -trimpath -ldflags "-s -w" -o $(BIN)/ttypal-desktop .

# Same backend, unstripped, for local debugging.
dev: core
	CGO_ENABLED=0 $(GO) build -tags purego,gtk3 -o $(BIN)/ttypal-desktop .

test:
	CGO_ENABLED=0 $(GO) test -tags purego,gtk3 ./...

clean:
	rm -rf build
