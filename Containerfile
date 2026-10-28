# Image for taububble. Built by `taububble --build`. The image carries the
# toolchain and tools the agent uses; tau itself is compiled on the host and
# bind-mounted read-only by the launcher, so source edits never need a rebuild.
#
# Reproducibility: for fully reproducible builds, replace the FROM tag with a
# digest, e.g.
#   FROM golang:1.27.2-bookworm@sha256:<paste from `podman image inspect golang:1.27.2-bookworm`>

ARG GO_VERSION=1.27.2
FROM golang:${GO_VERSION}-bookworm

LABEL org.opencontainers.image.title="taububble" \
      org.opencontainers.image.description="tau agent sandbox image"

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
        bubblewrap git ripgrep fd-find jq curl ca-certificates less \
 && ln -s "$(command -v fdfind)" /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/*

# The Go toolchain stays in the image so the agent can build and test the
# project it is working in. Caches point at /tmp, where the wrapper mounts
# named volumes that outlive --rm (see taububble).
ENV PATH=/usr/local/go/bin:$PATH \
    GOPATH=/tmp/go \
    GOCACHE=/tmp/go-cache \
    GOTOOLCHAIN=local \
    LANG=C.UTF-8

# /usr/local/bin/tau is a bind mount, not an image layer.
ENTRYPOINT ["tau"]
