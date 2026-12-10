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

# Release build: GTK4 + WebKitGTK 6.0 (cgo). Baseline Ubuntu 24.04+.
# The symbols and DWARF tables are what make an unstripped build ~40% larger;
# releases ship stripped.
build: core
	CGO_ENABLED=1 $(GO) build -trimpath -ldflags "-s -w" -o $(BIN)/ttypal-desktop .

# Local build for hosts that only ship GTK3 + WebKit2GTK 4.1. Wails' purego
# backend needs no cgo and no development headers at build time.
dev: core
	CGO_ENABLED=0 $(GO) build -tags purego,gtk3 -o $(BIN)/ttypal-desktop .

test:
	CGO_ENABLED=0 $(GO) test -tags purego,gtk3 ./...

clean:
	rm -rf build
