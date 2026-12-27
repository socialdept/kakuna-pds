#!/usr/bin/env bash
# Runs kakuna-frontend's conformance suite against kakuna's image: the starter kit's pages, at the tag the image builds
# them from, through every flow the suite has. Needs Docker with host networking (Linux), Bun, and
# pds.conformance.test pointing at 127.0.0.2.
#
#   kakuna-dev/conformance/conformance.sh [frontend checkout]
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
frontend="${1:-$RUNNER_TEMP/kakuna-frontend}"
version=$(sed -n 's/^ARG FRONTEND_VERSION=//p' "$repo/kakuna.Dockerfile")

compose() { docker compose -f "$here/compose.yml" "$@"; }
cleanup() {
	status=$?
	if [ "$status" -ne 0 ]; then
		echo "kakuna's log:"
		compose logs --no-color --tail 200 kakuna || true
	fi
	compose down -v >/dev/null 2>&1 || true
}
trap cleanup EXIT

getent hosts pds.conformance.test >/dev/null || { echo "pds.conformance.test does not resolve" >&2; exit 1; }

echo "Checking out kakuna-frontend $version"
if [ ! -d "$frontend/.git" ]; then
	git clone -q --depth 1 --branch "$version" https://github.com/socialdept/kakuna-frontend.git "$frontend"
fi

echo "Starting kakuna"
compose up -d --build --wait

for _ in $(seq 1 30); do
	curl -skf https://pds.conformance.test/xrpc/_health >/dev/null && break
	sleep 1
done

cd "$frontend"
bun install --frozen-lockfile
bunx playwright install --with-deps chromium
KAKUNA_E2E_URL=https://pds.conformance.test \
	KAKUNA_CONFORMANCE_MAIL=http://127.0.0.1:2590/codes \
	KAKUNA_CONFORMANCE_ADMIN_PASSWORD=conformance-admin \
	bun run conformance
