# The development image ditto runs: the Dockerfile at the root, plus a movable wall clock (kakuna_clock.go). Build it
# from the repo root with `docker build -f kakuna-dev/Dockerfile -t kakuna:dev .`. Never deploy it.

### Compile stage
FROM golang:1.26.10-bookworm AS build-env

# time.Now gets one added line. The build stops here if Go's source no longer has the line the call goes after.
COPY kakuna-dev/kakuna_clock.go /tmp/kakuna_clock.go
RUN cd "$(go env GOROOT)/src/time" && \
    grep -c '^	sec, nsec, mono := runtimeNow()$' time.go | grep -qx 1 && \
    sed -i 's/^	sec, nsec, mono := runtimeNow()$/&\n	sec += kakunaClockOffset.Load()/' time.go && \
    sed '1d' /tmp/kakuna_clock.go > kakuna_clock.go

WORKDIR /dockerbuild
ADD . .

RUN GIT_VERSION=$(git describe --tags --long --always || echo "dev-local") && \
    go mod tidy && \
    go build -ldflags "-X main.Version=$GIT_VERSION" -o cocoon ./cmd/cocoon

### Run stage
FROM debian:bookworm-slim AS run

RUN apt-get update && apt-get install -y dumb-init runit ca-certificates curl && rm -rf /var/lib/apt/lists/*
ENTRYPOINT ["dumb-init", "--"]

WORKDIR /
RUN mkdir -p data/cocoon
COPY --from=build-env /dockerbuild/cocoon /

COPY ./init-keys.sh /
COPY ./create-initial-invite.sh /
# ditto reads the expectations and OAuth sign-in for this build from here.
COPY ./.ditto.yml /

# ditto writes the clock offset here, on the volume its network mounts at /clock, and the label tells it so.
ENV KAKUNA_CLOCK_FILE=/clock/candidate
LABEL ditto.clock=/clock/candidate

CMD ["/cocoon", "run"]
