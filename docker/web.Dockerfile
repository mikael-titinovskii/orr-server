# The production UI image: build the bundle once, serve it with nginx.
#
# Unlike compose.override.yaml's web service (Vite dev server with HMR), this
# image runs no Node process at rest — nginx serves static files and proxies
# /api (and /v1) to the app container, so the browser is same-origin.

FROM node:22-alpine AS build
WORKDIR /app
RUN corepack enable
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
RUN --mount=type=cache,target=/root/.local/share/pnpm/store \
    pnpm install --frozen-lockfile --config.strict-dep-builds=false
COPY . .
RUN pnpm build

FROM nginx:alpine
COPY --from=build /app/dist /usr/share/nginx/html
COPY nginx.conf /etc/nginx/conf.d/default.conf
EXPOSE 80
