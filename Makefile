BIN := bin/megrez
GO  ?= go
VERSION ?= $(shell git describe --tags --always 2>/dev/null || echo dev)

.PHONY: build build-all test bench clean fmt vet

build:
	$(GO) build -trimpath -ldflags "-s -w" -o $(BIN) ./cmd/megrez

build-all:
	mkdir -p bin
	GOOS=darwin  GOARCH=arm64 $(GO) build -trimpath -ldflags "-s -w" -o bin/megrez-darwin-arm64 ./cmd/megrez
	GOOS=darwin  GOARCH=amd64 $(GO) build -trimpath -ldflags "-s -w" -o bin/megrez-darwin-amd64 ./cmd/megrez
	GOOS=windows GOARCH=amd64 $(GO) build -trimpath -ldflags "-s -w" -o bin/megrez-windows-amd64.exe ./cmd/megrez
	GOOS=linux   GOARCH=amd64 $(GO) build -trimpath -ldflags "-s -w" -o bin/megrez-linux-amd64 ./cmd/megrez
	@cp platform/darwin/megrez-vision.swift bin/ 2>/dev/null || true
	@cp platform/windows/megrez-winocr.ps1 bin/ 2>/dev/null || true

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
