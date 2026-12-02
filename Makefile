VERSION ?= $(shell git describe --tags --exact-match HEAD 2>/dev/null || echo dev)
BUILD_FLAGS = -trimpath -ldflags="-X main.version=$(VERSION)"

.PHONY: build release

build:
	go build $(BUILD_FLAGS) -o p5 .

release:
	mkdir -p dist/.staging
	rm -f dist/p5_linux_amd64 dist/p5_linux_arm64
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(BUILD_FLAGS) -o dist/.staging/p5 .
	chmod 755 dist/.staging/p5
	tar -C dist/.staging -czf dist/p5_linux_amd64.tar.gz p5
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(BUILD_FLAGS) -o dist/.staging/p5 .
	chmod 755 dist/.staging/p5
	tar -C dist/.staging -czf dist/p5_linux_arm64.tar.gz p5
	rm -rf dist/.staging
