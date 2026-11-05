# Linux binary architecture; override at build time with `just arch=amd64 build`.
arch := `go env GOHOSTARCH`

# Build the native launcher and its Linux companion from the same source.
build:
    mkdir -p bin
    CGO_ENABLED=0 GOOS="$(go env GOHOSTOS)" GOARCH="$(go env GOHOSTARCH)" go build -trimpath -o bin/tau ./cmd/tau
    CGO_ENABLED=0 GOOS=linux GOARCH="{{arch}}" go build -trimpath -o bin/tau-linux ./cmd/tau

# Build only the container's toolchain and tools, not tau.
sandbox-image:
    podman build --build-arg GO_VERSION="$(awk '$1 == "go" {print $2}' go.mod)" -t localhost/tau:latest -f Containerfile .

# Unit tests; real Podman isolation tests remain opt-in.
test:
    go test ./...

# Static analysis with golangci-lint (https://golangci-lint.run/welcome/install/).
lint:
    golangci-lint run --max-same-issues=0 --max-issues-per-linter=0 ./...

check: lint
    test -z "$(gofmt -l .)"
    go vet ./...
    go test -race ./...
