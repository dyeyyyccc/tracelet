VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/dyeyyyccc/tracelet/cmd.Version=$(VERSION)

.PHONY: build test install clean web web-check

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

clean:
	rm -rf bin dist
