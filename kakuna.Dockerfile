# kakuna's production image. Build it from the repo root with `docker build -f kakuna.Dockerfile -t kakuna .`, or let
# compose.yaml build it. The Dockerfile at the root is Cocoon's and is kept as upstream has it.

### Compile stage
FROM golang:1.27.5-bookworm AS build-env

WORKDIR /dockerbuild
ADD . .

# SQLite syncs files with fdatasync, as in Cocoon's Dockerfile. See db.Fdatasync.
ENV CGO_CFLAGS="-g -O2 -DHAVE_FDATASYNC=1"
# go.mod and go.sum are used as committed, so the same commit always builds the same modules.
RUN GIT_VERSION=$(git describe --tags --always || echo "dev-local") && \
    go build -mod=readonly -ldflags "-X main.Version=$GIT_VERSION" -o cocoon ./cmd/cocoon

# The frontend contract this build speaks, for the garden.kakuna.frontend-contract label. The image workflow reads it
# from kakunaFrontendContract and passes it in. The build stops if it differs from what the binary says.
ARG FRONTEND_CONTRACT
RUN if [ -n "$FRONTEND_CONTRACT" ] && [ "$FRONTEND_CONTRACT" != "$(./cocoon frontend contract)" ]; then \
      echo "FRONTEND_CONTRACT is $FRONTEND_CONTRACT, and this build speaks contract $(./cocoon frontend contract)" >&2; exit 1; \
    fi

### The reference PDS's account and OAuth pages, served with KAKUNA_FRONTEND=reference. They come from npm at the
### version the reference PDS kakuna is held to ships, and the build stops if the file differs from npm's integrity hash.
FROM golang:1.27.5-bookworm AS reference-ui

ARG REFERENCE_UI_VERSION=0.11.7
ARG REFERENCE_UI_INTEGRITY=sha512-dg9NOvQYvB7u/LsSwEu1xpRnp2dYAOaRPPzJLpJg6+vKcfrXHuD8YxzcOFh+5tkj6yGvo2xCcuOg1TyOVgs0xA==
RUN curl -fsSL -o /tmp/ui.tgz "https://registry.npmjs.org/@atproto/oauth-provider-ui/-/oauth-provider-ui-${REFERENCE_UI_VERSION}.tgz" && \
    echo "$(echo "${REFERENCE_UI_INTEGRITY#sha512-}" | base64 -d | od -An -v -tx1 | tr -d ' \n')  /tmp/ui.tgz" | sha512sum -c - && \
    mkdir -p /tmp/ui /out && tar -xzf /tmp/ui.tgz -C /tmp/ui && \
    cp -r /tmp/ui/package/dist /out/oauth-provider-ui && cp /tmp/ui/package/LICENSE.txt /out/oauth-provider-ui/

### The starter kit's sources, socialdept/kakuna-frontend at the tag kakuna ships. To build a local checkout or a fork
### instead, pass --build-context frontend-src=<folder>, which replaces this stage.
FROM scratch AS frontend-src
ARG FRONTEND_VERSION=v0.1.3
ADD https://github.com/socialdept/kakuna-frontend.git#${FRONTEND_VERSION} /

### The starter kit's pages, served with KAKUNA_FRONTEND=kakuna. Only the sources are copied, so a node_modules folder
### in a local checkout never reaches the build.
FROM oven/bun:1.3.14-alpine AS frontend

WORKDIR /frontend
COPY --from=frontend-src package.json bun.lock ./
RUN bun install --frozen-lockfile
COPY --from=frontend-src src ./src
COPY --from=frontend-src vite.config.ts svelte.config.js tsconfig.json tsconfig.app.json tsconfig.node.json \
  po-catalog.ts LICENSE-oauth-provider-ui.txt ./
RUN bun run build && cp LICENSE-oauth-provider-ui.txt dist/

### Run stage
FROM debian:bookworm-slim AS run

RUN apt-get update && apt-get install -y dumb-init runit ca-certificates curl && rm -rf /var/lib/apt/lists/*

# pg_dump and pg_restore for PostgreSQL backups, from the PostgreSQL project's apt repository, one for each supported
# major version. A backup is made with the server's own version (server/kakuna_backup_postgres.go).
RUN apt-get update && apt-get install -y --no-install-recommends postgresql-common && \
    /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y && \
    apt-get install -y --no-install-recommends postgresql-client-14 postgresql-client-15 postgresql-client-16 \
      postgresql-client-17 postgresql-client-18 postgresql-client-19 && \
    rm -rf /var/lib/apt/lists/*
ENTRYPOINT ["dumb-init", "--"]

WORKDIR /
RUN mkdir -p data/cocoon
COPY --from=build-env /dockerbuild/cocoon /
COPY --from=reference-ui /out/oauth-provider-ui /opt/kakuna/oauth-provider-ui
COPY --from=frontend /frontend/dist /opt/kakuna/frontend
# The starter kit answers /oauth/authorize and /account. KAKUNA_FRONTEND=cocoon, reference or a path switches it.
ENV KAKUNA_FRONTEND=kakuna

COPY ./init-keys.sh /
COPY ./create-initial-invite.sh /

CMD ["/cocoon", "run"]

LABEL org.opencontainers.image.title=kakuna
LABEL org.opencontainers.image.description="kakuna, an AT Protocol PDS built on Cocoon"
LABEL org.opencontainers.image.licenses=MIT
# The frontend contract version, readable from the registry without running the image. Empty on a build that did not
# pass FRONTEND_CONTRACT.
ARG FRONTEND_CONTRACT
LABEL garden.kakuna.frontend-contract=${FRONTEND_CONTRACT}
