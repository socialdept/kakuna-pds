#!/usr/bin/env bash
# Checks kakuna's import and export against the reference PDS, in two passes.
#
# 1. It fills a new reference PDS, imports its data directory into kakuna, exports kakuna's data to a new data
#    directory and starts the reference on it. Snapshots of kakuna and of the second reference must match the first.
# 2. It fills a new kakuna PDS through its API, exports it and starts the reference on the export. The reference's
#    snapshot must match kakuna's.
#
# After each check the PDS must also take a write.
#
#   kakuna-dev/roundtrip/roundtrip.sh [work directory]
#
# Needs Docker, Bun, Go and a checkout of ditto (github.com/socialdept/ditto) with its packages installed, at DITTO_DIR or
# ../ditto beside this repo. ditto's snapshot command reads what each PDS holds. Everything it starts is removed at the
# end. The work directory, a new temporary one by default, keeps the data directories, the kakuna database and the
# snapshots.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
work="${1:-$(mktemp -d -t kakuna-roundtrip)}"
mkdir -p "$work"
export ROUNDTRIP_DATA="$work/original"
host=pds.roundtrip.test
admin=admin-pass
ref_url=http://127.0.0.1:${ROUNDTRIP_REFERENCE_PORT:-2583}
kakuna_port=${ROUNDTRIP_KAKUNA_PORT:-2584}
kakuna_url=http://127.0.0.1:$kakuna_port
plc_url=http://127.0.0.1:${ROUNDTRIP_PLC_PORT:-2582}
kakuna_pid=
ditto="${DITTO_DIR:-$repo/../ditto}"
[ -f "$ditto/src/cli.ts" ] || { echo "No ditto checkout at $ditto. Set DITTO_DIR." >&2; exit 1; }
snapshot() { bun "$ditto/src/cli.ts" snapshot "$1" "$2" --admin-password "$admin"; }

compose() { docker compose -f "$here/compose.yml" "$@" >/dev/null 2>&1; }
cleanup() {
	[ -n "$kakuna_pid" ] && kill "$kakuna_pid" 2>/dev/null || true
	compose --profile reference down -v || true
}
trap cleanup EXIT

wait_for() {
	for _ in $(seq 1 60); do
		curl -sf "$1/xrpc/_health" >/dev/null && return 0
		sleep 1
	done
	echo "$1 did not start" >&2
	return 1
}

reference_on() {
	export ROUNDTRIP_DATA="$1" ROUNDTRIP_UID="$(id -u)" ROUNDTRIP_GID="$(id -g)"
	compose --profile reference up -d --force-recreate reference
	wait_for "$ref_url"
}

reference_off() { compose --profile reference rm -sf reference; }

# same <expected> <actual>
same() {
	if diff -u "$1" "$2"; then
		echo "  matches $(basename "$1")"
	else
		echo "$2 differs from $1" >&2
		exit 1
	fi
}

# kakuna_on <database>: the account pages' templates are read from the working directory, so it runs from the repo.
kakuna_on() {
	(cd "$repo" && exec env KAKUNA_DEV_MODE=true "$work/kakuna" --addr "127.0.0.1:$kakuna_port" --db-name "$1" \
		--hostname "$host" --did "did:web:$host" --rotation-key-path "$work/rotation.key" --jwk-path "$work/jwk.key" \
		--admin-password "$admin" --plc-url "$plc_url" --require-invite=false --session-secret "$(openssl rand -hex 16)" \
		--contact-email admin@roundtrip.invalid run >>"$work/kakuna.log" 2>&1) &
	kakuna_pid=$!
	wait_for "$kakuna_url"
}

kakuna_off() {
	kill "$kakuna_pid"
	wait "$kakuna_pid" 2>/dev/null || true
	kakuna_pid=
}

echo "Building kakuna"
(cd "$repo" && go build -o "$work/kakuna" ./cmd/cocoon)

echo "Starting the PLC directory"
compose up -d --wait plc

echo "Pass 1: reference to kakuna to reference"
echo "Filling a new reference PDS"
mkdir -p "$work/original"
rotation_hex=$(openssl rand -hex 32)
cat >"$work/original/pds.env" <<EOF
PDS_HOSTNAME=$host
PDS_SERVICE_DID=did:web:$host
PDS_JWT_SECRET=$(openssl rand -hex 16)
PDS_ADMIN_PASSWORD=$admin
PDS_PLC_ROTATION_KEY_K256_PRIVATE_KEY_HEX=$rotation_hex
EOF
reference_on "$work/original"
bun "$here/populate.ts" "$ref_url" "$admin" "$host" >"$work/accounts.json"
snapshot "$ref_url" "$work/accounts.json" >"$work/snapshot-original.json"
reference_off

echo "Importing it into kakuna"
echo -n "$rotation_hex" | xxd -r -p >"$work/rotation.key"
"$work/kakuna" create-private-jwk --out "$work/jwk.key" >/dev/null
rm -f "$work/kakuna.db"
kakuna_flags=(--db-name "$work/kakuna.db" --hostname "$host" --did "did:web:$host" --rotation-key-path "$work/rotation.key"
	--admin-password "$admin" --plc-url "$plc_url" --require-invite=false)
"$work/kakuna" "${kakuna_flags[@]}" import --from "$work/original" | sed 's/^/  /'

echo "Checking kakuna"
cp "$work/kakuna.db" "$work/kakuna-run.db"
kakuna_on "$work/kakuna-run.db"
snapshot "$kakuna_url" "$work/accounts.json" >"$work/snapshot-kakuna.json"
same "$work/snapshot-original.json" "$work/snapshot-kakuna.json"
bun "$here/write.ts" "$kakuna_url" "$work/accounts.json" | sed 's/^/  /'
kakuna_off

echo "Exporting kakuna's data"
rm -rf "$work/exported"
# The reference reaches the PLC inside the compose network.
"$work/kakuna" "${kakuna_flags[@]}" --plc-url http://plc:2582 export --out "$work/exported" | sed 's/^/  /'

echo "Checking the reference on the export"
reference_on "$work/exported"
snapshot "$ref_url" "$work/accounts.json" >"$work/snapshot-exported.json"
same "$work/snapshot-original.json" "$work/snapshot-exported.json"
bun "$here/write.ts" "$ref_url" "$work/accounts.json" | sed 's/^/  /'
reference_off

echo "Pass 2: kakuna to reference"
echo "Filling a new kakuna PDS"
rm -f "$work/native.db"
kakuna_on "$work/native.db"
bun "$here/populate.ts" "$kakuna_url" "$admin" "$host" >"$work/native-accounts.json"
snapshot "$kakuna_url" "$work/native-accounts.json" >"$work/snapshot-native.json"
kakuna_off

echo "Exporting it"
rm -rf "$work/native-exported"
"$work/kakuna" --db-name "$work/native.db" --hostname "$host" --did "did:web:$host" --rotation-key-path "$work/rotation.key" \
	--admin-password "$admin" --plc-url http://plc:2582 --require-invite=false export --out "$work/native-exported" | sed 's/^/  /'

echo "Checking the reference on the export"
reference_on "$work/native-exported"
snapshot "$ref_url" "$work/native-accounts.json" >"$work/snapshot-native-exported.json"
same "$work/snapshot-native.json" "$work/snapshot-native-exported.json"
bun "$here/write.ts" "$ref_url" "$work/native-accounts.json" | sed 's/^/  /'
reference_off

echo "The round trip holds. The files are in $work."
