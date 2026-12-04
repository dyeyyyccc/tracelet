VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/dyeyyyccc/tracelet/cmd.Version=$(VERSION)

.PHONY: build test install clean web web-check release-snapshot site site-dev docs-ref

build:
	go build -ldflags "$(LDFLAGS)" -o bin/tracelet .

test:
	go test ./...

install:
	go install -ldflags "$(LDFLAGS)" .

# The web UI for `tracelet view`. Its build output in internal/web/dist is
# committed, so only run this after changing web/.
web:
	cd web && npm ci && npm run check && npm test && npm run build

web-check:
	cd web && npm run check && npm test

# The landing page (Next.js). CI builds and publishes it; this builds it
# locally into site/out.
site:
	cd site && npm ci && npm run check && npm run build

site-dev:
	cd site && npm run dev

# The website's command reference (site/content/commands.json) comes from the
# CLI itself. Run this after changing a command, a flag or help text; a test
# fails until you do.
docs-ref:
	go test ./cmd -run TestReference -update

# Builds every release target into dist/ without publishing anything.
release-snapshot:
	goreleaser release --snapshot --clean

clean:
	rm -rf bin dist site/out site/.next
