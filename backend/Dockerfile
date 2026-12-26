FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=0
RUN --mount=type=cache,target=/root/.cache/go-build go build -trimpath -ldflags="-s -w" -o /out/traceagent-server ./cmd/server \
 && go build -trimpath -ldflags="-s -w" -o /out/traceagent-replay ./cmd/replay
RUN --mount=type=cache,target=/root/.cache/go-build set -e; for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do \
      os=${t%/*}; arch=${t#*/}; ext=; [ "$os" = windows ] && ext=.exe; \
      GOOS=$os GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "/out/downloads/traceagent-collector-$os-$arch$ext" ./cmd/collector; \
    done

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/traceagent-server /out/traceagent-replay /usr/local/bin/
COPY --from=build /out/downloads /downloads
ENV DOWNLOADS_DIR=/downloads
EXPOSE 8080 9090
HEALTHCHECK --interval=10s --timeout=4s --start-period=30s --retries=5 CMD ["/usr/local/bin/traceagent-server", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/traceagent-server"]
