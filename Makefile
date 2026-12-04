VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/dyeyyyccc/tracelet/cmd.Version=$(VERSION)

.PHONY: build test install clean

build:
	go build -ldflags "$(LDFLAGS)" -o bin/tracelet .

test:
	go test ./...

install:
	go install -ldflags "$(LDFLAGS)" .

clean:
	rm -rf bin dist
