# Build tau. The binary sandboxes itself with macOS Seatbelt, so there is no
# companion binary or image to build beside it.
build:
    mkdir -p bin
    CGO_ENABLED=0 go build -trimpath -o bin/tau .

# Install tau into GOBIN (or $GOPATH/bin) with the standard Go install path.
install:
    go install .

# Unit tests, plus a real Seatbelt probe when this machine can run one.
test:
    go test ./...

# Static analysis with golangci-lint (https://golangci-lint.run/welcome/install/).
lint:
    golangci-lint run --max-same-issues=0 --max-issues-per-linter=0 ./...

check: lint
    test -z "$(gofmt -l .)"
    go vet ./...
    go test -race ./...

# Fuzz the parsers that read untrusted bytes: the provider's SSE stream, image
# detection and the LaTeX in an answer.
fuzz time="30s":
    go test ./internal/openai -run '^$' -fuzz '^FuzzSSEParser$' -fuzztime {{time}}
    go test ./internal/tool -run '^$' -fuzz '^FuzzImageDetection$' -fuzztime {{time}}
    go test ./internal/latex -run '^$' -fuzz '^FuzzDisplay$' -fuzztime {{time}}
