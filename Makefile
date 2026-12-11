BIN := bin/docv
GO  ?= go
VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo dev)

.PHONY: build build-all test bench clean fmt vet

build:
	$(GO) build -trimpath -ldflags "-s -w" -o $(BIN) ./cmd/docv

build-all:
	mkdir -p bin
	GOOS=darwin  GOARCH=arm64 $(GO) build -trimpath -ldflags "-s -w" -o bin/docv-darwin-arm64 ./cmd/docv
	GOOS=darwin  GOARCH=amd64 $(GO) build -trimpath -ldflags "-s -w" -o bin/docv-darwin-amd64 ./cmd/docv
	GOOS=windows GOARCH=amd64 $(GO) build -trimpath -ldflags "-s -w" -o bin/docv-windows-amd64.exe ./cmd/docv
	GOOS=linux   GOARCH=amd64 $(GO) build -trimpath -ldflags "-s -w" -o bin/docv-linux-amd64 ./cmd/docv
	@cp platform/darwin/docv-vision.swift bin/ 2>/dev/null || true
	@cp platform/windows/docv-winocr.ps1 bin/ 2>/dev/null || true

test:
	$(GO) test ./...

bench: build
	./tests/bench.sh

fmt:
	$(GO) fmt ./...

vet:
	$(GO) vet ./...

clean:
	rm -rf bin
