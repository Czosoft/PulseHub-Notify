#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
test -f .env && test -f compose.yaml || { echo 'Run inside the Hub-Docker installation' >&2; exit 1; }
parent=$(docker compose config --format json | sed -n 's/^ *"name": *"\([a-z0-9_.-]*\)",* *$/\1/p' | head -n 1)
test -n "$parent" || { echo 'Cannot determine Hub project name' >&2; exit 1; }
export NOTIFY_NETWORK="${parent}_default"
plugin() {
    docker compose --env-file .env -p "${parent}-notify" -f plugins/notify/compose.yaml "$@"
}
case "${1:-status}" in
    up)
        test -f data/dashboard.json || { echo 'Start Hub first' >&2; exit 1; }
        umask 077
        dir=plugins/notify/data
        install -d -m 0700 -o 10001 -g 10001 "$dir"
        tmp=$(mktemp "$dir/.token.XXXXXX")
        trap 'rm -f "$tmp"' EXIT
        docker compose exec -T hub /hub token > "$tmp"
        grep -Eq '^[0-9a-f]{64}$' "$tmp" || { echo 'Cannot read Hub token' >&2; exit 1; }
        chown 10001:10001 "$tmp"
        mv -f "$tmp" "$dir/hub.token"
        plugin build notify
        plugin up -d --no-build --force-recreate notify
        plugin ps
        ;;
    down) plugin down ;;
    status) plugin ps ;;
    logs) plugin logs --tail 40 notify ;;
    *) echo 'Usage: notify.sh up|down|status|logs' >&2; exit 2 ;;
esac
