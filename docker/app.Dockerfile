# v2 API image for the compose stack.
#
# Kept separate from app/Dockerfile, which produces a scratch binary for
# cross-platform builds. This one targets the long-running serve process;
# guardrails run in-process, so no sidecar assets are needed.

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY app/go.mod app/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY app/cmd ./cmd
COPY app/internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/orr ./cmd/orr

# Debian rather than scratch: this image needs no Python (the engine is Go), but a
# shell and CA certificates make debugging it possible.
FROM debian:stable-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/orr /usr/local/bin/orr

ENV ORR_LISTEN=0.0.0.0:8788 \
    ORR_DATA_DIR=/data

RUN mkdir -p /data
VOLUME ["/data"]
EXPOSE 8788

ENTRYPOINT ["orr"]
CMD ["serve"]
