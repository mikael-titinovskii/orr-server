# syntax=docker/dockerfile:1
#
# The deployable image: the Go API serving the built React bundle from /web, so
# the dashboard and the API share one origin.
#
# `build-prod` is the artifact. `build-test` is the same image on purpose: a
# merge request validates exactly what a release will run.

ARG GO_IMAGE=golang:1.26
ARG NODE_IMAGE=node:24-alpine

# hadolint ignore=DL3006
FROM ${NODE_IMAGE} AS web
WORKDIR /src
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile --config.strict-dep-builds=false
COPY web/index.html web/tsconfig.json web/vite.config.ts ./
COPY web/public ./public
COPY web/src ./src
RUN pnpm build

# hadolint ignore=DL3006
FROM ${GO_IMAGE} AS binary
WORKDIR /go/app/source
COPY app/go.mod app/go.sum ./
RUN go mod download
COPY app/cmd ./cmd
COPY app/internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/orr ./cmd/orr

FROM alpine:3 AS build-prod
# hadolint ignore=DL3018
RUN apk add --no-cache ca-certificates && mkdir -p /data /web
COPY --from=binary /out/orr /usr/local/bin/orr
COPY --from=web /src/dist /web

ENV ORR_LISTEN=0.0.0.0:8080 \
    ORR_DATA_DIR=/data \
    ORR_WEB_DIR=/web
VOLUME ["/data"]
EXPOSE 8080
ENTRYPOINT ["orr"]
CMD ["serve"]

# The Docker component builds this stage in merge requests and `build-prod` on
# release tags. They are the same image on purpose: a merge request validates
# exactly what a release will run, not a separate test stage.
FROM build-prod AS build-test
