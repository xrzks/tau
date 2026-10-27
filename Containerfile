# Image for taububble. Built by `taububble --build`; relaunching does not
# rebuild, so rerun with --build after editing the sources or this file.
#
# Reproducibility: for fully reproducible builds, replace the FROM tag with a
# digest, e.g.
#   FROM golang:1.27.2-bookworm@sha256:<paste from `podman image inspect golang:1.27.2-bookworm`>

ARG GO_VERSION=1.27.2
FROM golang:${GO_VERSION}-bookworm

LABEL org.opencontainers.image.title="taububble" \
      org.opencontainers.image.description="tau agent sandbox image"

# Layer 1: OS packages. Kept separate so source bumps don't reinstall them.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
        git ripgrep fd-find jq curl ca-certificates less \
 && ln -s "$(command -v fdfind)" /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/*

# Layer 2: modules, cached independently of the sources so edits only recompile.
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

# Layer 3: tau itself, built from the tree the wrapper passes as context.
COPY . .
RUN go build -trimpath -o /usr/local/bin/tau ./cmd/tau

# The Go toolchain stays in the image so the agent can build and test the
# project it is working in. Caches point at /tmp, where the wrapper mounts
# named volumes that outlive --rm (see taububble).
ENV PATH=/usr/local/go/bin:$PATH \
    GOPATH=/tmp/go \
    GOCACHE=/tmp/go-cache \
    GOTOOLCHAIN=local \
    LANG=C.UTF-8

ENTRYPOINT ["tau"]
