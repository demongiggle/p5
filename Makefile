VERSION ?= $(shell git describe --tags --exact-match HEAD 2>/dev/null || echo dev)
BUILD_FLAGS = -trimpath -ldflags="-X main.version=$(VERSION)"

.PHONY: build release

build:
	go build $(BUILD_FLAGS) -o p5 .

release:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(BUILD_FLAGS) -o dist/p5_linux_amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(BUILD_FLAGS) -o dist/p5_linux_arm64 .
