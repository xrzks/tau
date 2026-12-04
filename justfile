version := `git describe --tags --always --dirty 2>/dev/null || echo "(devel)"`

# Build tau into bin/, stamped with the git version. The binary sandboxes itself
# with macOS Seatbelt, so there is no companion binary or image to build beside it.
build:
    CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version={{version}}" -o bin/tau .

# Install tau into GOBIN (or $GOPATH/bin) with the standard Go install path.
install:
    go install .

# Unit tests, plus a real Seatbelt probe when this machine can run one.
test:
    go test ./...

# Lint and format with golangci-lint (gofmt, go vet and more).
lint:
    golangci-lint run --max-same-issues=0 --max-issues-per-linter=0 ./...

# Format Go (gofmt via golangci-lint) and Markdown (rumdl).
fmt:
    golangci-lint fmt ./...
    rumdl fmt .

# Everything that must pass before a commit.
check: lint
    rumdl check .
    go test -race ./...

# Fuzz the parsers that read untrusted bytes: the provider's SSE stream, image
# detection and the LaTeX in an answer.
fuzz time="30s":
    go test ./internal/openai -run '^$' -fuzz '^FuzzSSEParser$' -fuzztime {{time}}
    go test ./internal/tool -run '^$' -fuzz '^FuzzImageDetection$' -fuzztime {{time}}
    go test ./internal/latex -run '^$' -fuzz '^FuzzDisplay$' -fuzztime {{time}}
