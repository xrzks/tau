# Toolchain image only. Build with `just sandbox-image`.
# The launcher always mounts its prebuilt tau-linux at /usr/local/bin/tau.
# Pin FROM to a digest if fully reproducible image builds are needed.
ARG GO_VERSION
FROM golang:${GO_VERSION}-bookworm

LABEL org.opencontainers.image.title="tau" \
      org.opencontainers.image.description="tau agent sandbox toolchain"

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
        bubblewrap git ripgrep fd-find jq curl ca-certificates less \
 && ln -s "$(command -v fdfind)" /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/*

# Named volumes at runtime preserve the Go caches between sessions.
ENV PATH=/usr/local/go/bin:$PATH \
    GOPATH=/tmp/go \
    GOCACHE=/tmp/go-cache \
    GOTOOLCHAIN=local \
    LANG=C.UTF-8

ENTRYPOINT ["/usr/local/bin/tau"]
