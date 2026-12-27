#!/usr/bin/env bash
# Runs kakuna-frontend's conformance suite against kakuna's image: the starter kit's pages, at the tag the image builds
# them from, through every flow the suite has. Everything runs in Docker, the suite included, so the same run works on
# any machine with Docker.
#
#   kakuna-dev/conformance/conformance.sh [frontend checkout]
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
version=$(sed -n 's/^ARG FRONTEND_VERSION=//p' "$repo/kakuna.Dockerfile")
export CONFORMANCE_FRONTEND="${1:-${RUNNER_TEMP:-/tmp}/kakuna-frontend-$version}"

compose() { docker compose -f "$here/compose.yml" "$@"; }
cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		echo "kakuna's log:"
		compose logs --no-color --tail 200 kakuna || true
	fi
	compose --profile suite down -v >/dev/null 2>&1 || true
}
trap cleanup EXIT

if [ ! -d "$CONFORMANCE_FRONTEND/.git" ]; then
	echo "Checking out kakuna-frontend $version"
	git clone -q --depth 1 --branch "$version" https://github.com/socialdept/kakuna-frontend.git "$CONFORMANCE_FRONTEND"
fi

echo "Starting kakuna"
compose up -d --build --wait plc mail kakuna caddy

echo "Running the suite"
compose --profile suite run --rm suite
