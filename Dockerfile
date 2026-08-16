# syntax=docker/dockerfile:1

# Build stage: compile a static binary. The builder runs natively on the build
# host (--platform=$BUILDPLATFORM) and cross-compiles to the target arch.
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS builder
WORKDIR /src
COPY . .
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/energyops ./cmd/server

# Runtime stage: a minimal image containing only the compiled binary.
FROM scratch
COPY --from=builder /out/energyops /energyops
EXPOSE 51914
ENTRYPOINT ["/energyops"]
