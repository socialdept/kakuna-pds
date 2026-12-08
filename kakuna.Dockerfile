# kakuna's production image. Build it from the repo root with `docker build -f kakuna.Dockerfile -t kakuna .`, or let
# compose.yaml build it. The Dockerfile at the root is Cocoon's and is kept as upstream has it.

### Compile stage
FROM golang:1.26.10-bookworm AS build-env

WORKDIR /dockerbuild
ADD . .

# go.mod and go.sum are used as committed, so the same commit always builds the same modules.
RUN GIT_VERSION=$(git describe --tags --long --always || echo "dev-local") && \
    go build -mod=readonly -ldflags "-X main.Version=$GIT_VERSION" -o cocoon ./cmd/cocoon

### Run stage
FROM debian:bookworm-slim AS run

RUN apt-get update && apt-get install -y dumb-init runit ca-certificates curl && rm -rf /var/lib/apt/lists/*
ENTRYPOINT ["dumb-init", "--"]

WORKDIR /
RUN mkdir -p data/cocoon
COPY --from=build-env /dockerbuild/cocoon /

COPY ./init-keys.sh /
COPY ./create-initial-invite.sh /

CMD ["/cocoon", "run"]

LABEL org.opencontainers.image.title=kakuna
LABEL org.opencontainers.image.description="kakuna, an AT Protocol PDS built on Cocoon"
LABEL org.opencontainers.image.licenses=MIT
