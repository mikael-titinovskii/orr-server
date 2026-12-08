# orr-server

![orr routing dashboard](docs/assets/routing.png)

An OpenRouter routing proxy with a web dashboard: a Go API in `app/` and a React +
TypeScript + Tailwind frontend in `web/`, shipped together as one Docker image.

It keeps the model selected by your client and applies provider preferences to
generation requests: per-key tenancy, provider routing with manual pins, measured
performance, spend tracking, a request log, and an in-process guardrail engine.
Prompts, response bodies, and API keys are not recorded.

> A valid OpenRouter API key is required. `orr` does not support keyless use.

## Layout

```text
app/               Go service: cmd/, internal/, docs/ and the management API
web/               React app (Vite + TypeScript + Tailwind v4)
docker/            Dockerfiles for the compose stack and cross-platform binaries
Dockerfile         deployable image (Go API + built UI in one container)
compose.yaml       app + PostgreSQL
compose.lean.yaml  production-shaped local stack: adds the nginx-served UI
```

## Quick start

Requires Docker. Put your OpenRouter key in `app/.env`, then build the
production-shaped stack:

```sh
git clone https://github.com/mikael-titinovskii/orr-server.git
cd orr-server
cp app/.env.example app/.env        # set OPENROUTER_API_KEY
make lean-api-ui
```

The dashboard is at `http://127.0.0.1:5173`, the API at
`http://127.0.0.1:8788`. `make up` starts the API and PostgreSQL without the UI;
`make down` stops either stack.

Point any OpenAI-compatible client at:

```text
http://127.0.0.1:8788/v1
```

## Configuration

Runtime options live in `app/.env`, which is ignored by Git. `app/.env.example`
documents every variable: listen address, PostgreSQL connection, sign-in mode
(`password` or Dex), loop detection, degradation recovery, and guardrails.

Accounts are created with the CLI:

```sh
docker compose exec app orr user add you@example.com
```

`app/.env.example` documents every runtime option. The running API serves its
management reference at `/api/docs` and the OpenAPI schema at
`/api/openapi.json`.

## Development

With Go and pnpm installed:

```sh
make install      # pnpm install + build the API binary
make api-test     # hermetic Go tests, no database needed
make web-test     # vitest
make build        # both sides
make dev          # API + Vite dev server, hot reload
```

The Go tests use local mocks and need neither a database nor network access.
Database behaviour is exercised through the compose stack.

## License

Apache License 2.0. See [`LICENSE`](LICENSE).
