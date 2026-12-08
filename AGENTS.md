# AGENTS.md — orr-server

OpenRouter routing proxy: Go API in `app/`, React + TypeScript + Tailwind v4
frontend in `web/`, one Docker image from the root `Dockerfile`.

## Layout

- `app/cmd/orr`: executable entry point; keep it thin.
- `app/internal/app`: CLI, configuration, proxy, routing, metrics and the
  management API.
- `app/internal/guardrail`: the in-process guardrail engine and its rule data.
- `app/internal/loop`, `app/internal/sse`: streaming loop detection and the SSE
  primitives it shares with the proxy.
- `app/internal/store`: the PostgreSQL database — migrations and row types.
- `web/`: the dashboard; `src/api/client.ts` is the one snake_case → camelCase
  mapping, and `src/api/types.ts` holds the shapes.
- `docker/`: the compose-stack Dockerfiles and the cross-platform binary build.

## Working conventions

- Run `gofmt` on changed Go files; `make api-test` and `make api-vet` must pass.
- Tests are hermetic: no test may open a real database, hit the network, or
  touch the live filesystem. Database behaviour belongs in the compose stack.
- Keep API keys, prompts, and request/response bodies out of logs and persisted
  stats. The one exception is a guardrail verdict's bounded sample (the first
  8 KiB judged), kept with its retained record.
- Never rewrite `.env` from the dashboard.
- The database schema is versioned by goose migrations under
  `app/internal/store/migrations`; add a new numbered migration instead of
  editing an applied one.
- Leave missing data blank in dashboards and tables — never `0`, `-` or `—`.
- Maintain macOS, Linux, and Windows compatibility; the build stays CGO-free.
- The frontend has no mock data: it reads the API only.

See `app/AGENTS.md` for the Go-side detail and `web/` conventions.
