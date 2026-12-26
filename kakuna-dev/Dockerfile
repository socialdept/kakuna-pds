# The development image ditto runs: kakuna.Dockerfile plus a movable wall clock (kakuna_clock.go). Build it
# from the repo root with `docker build -f kakuna-dev/Dockerfile -t kakuna:dev .`. Never deploy it.

### Compile stage
FROM golang:1.27.5-bookworm AS build-env

# time.Now gets one added line. The build stops here if Go's source no longer has the line the call goes after.
COPY kakuna-dev/kakuna_clock.go /tmp/kakuna_clock.go
RUN cd "$(go env GOROOT)/src/time" && \
    grep -c '^	sec, nsec, mono := runtimeNow()$' time.go | grep -qx 1 && \
    sed -i 's/^	sec, nsec, mono := runtimeNow()$/&\n	sec += kakunaClockOffset.Load()/' time.go && \
    sed '1d' /tmp/kakuna_clock.go > kakuna_clock.go

WORKDIR /dockerbuild
ADD . .

# SQLite syncs files with fdatasync, as in Cocoon's Dockerfile. See db.Fdatasync.
ENV CGO_CFLAGS="-g -O2 -DHAVE_FDATASYNC=1"
RUN GIT_VERSION=$(git describe --tags --always || echo "dev-local") && \
    go build -mod=readonly -ldflags "-X main.Version=$GIT_VERSION" -o cocoon ./cmd/cocoon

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
ENTRYPOINT ["dumb-init", "--"]

WORKDIR /
RUN mkdir -p data/cocoon
COPY --from=build-env /dockerbuild/cocoon /
COPY --from=reference-ui /out/oauth-provider-ui /opt/kakuna/oauth-provider-ui
COPY --from=frontend /frontend/dist /opt/kakuna/frontend
# The same pages as the release image.
ENV KAKUNA_FRONTEND=kakuna

COPY ./init-keys.sh /
COPY ./create-initial-invite.sh /
# ditto reads the expectations and OAuth sign-in for this build from here.
COPY ./.ditto.yml /

# ditto writes the clock offset here, on the volume its network mounts at /clock, and the label tells it so.
ENV KAKUNA_CLOCK_FILE=/clock/candidate
LABEL ditto.clock=/clock/candidate

# ditto's persistence scenarios back the PDS up and restore it with kakuna's own commands, through /ditto-backup.
LABEL ditto.backup="/cocoon backup --out /ditto-backup/backup.zip"
LABEL ditto.restore="/cocoon import --from /ditto-backup/backup.zip"

CMD ["/cocoon", "run"]
