VERSION ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
.PHONY: build
build:
	mkdir -p build
	go build -ldflags="-X github.com/dragonflydb/benchmarking/internal/build.Version=$(VERSION)" -o build/dfbench .
.PHONY: test
test:
	go test ./...
.PHONY: fmt
fmt:
	gofmt -w .
.PHONY: tidy
tidy:
	go mod tidy
