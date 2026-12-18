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
verify_binary() (
    # The Hub reads plugin.json separately. Check the executable in the live container.
    cid=$(plugin ps -q notify)
    test -n "$cid" || { echo 'Notify 未运行，请检查 notify.sh logs。' >&2; exit 1; }
    work=$(mktemp -d)
    trap 'rm -f "$work/notify"; rmdir "$work"' EXIT
    docker cp "$cid:/notify" "$work/notify"
    digest=$(sha256sum "$work/notify")
    grep -Eq "^${digest%% *}  notify-linux-(amd64|arm64)$" plugins/notify/SHA256SUMS || {
        echo '容器中的 Notify 与安装包不一致，请重新覆盖解压并执行 up。' >&2
        exit 1
    }
    echo 'Notify 运行程序校验通过。'
)
case "${1:-status}" in
    up)
        test -f data/dashboard.json || { echo 'Start Hub first' >&2; exit 1; }
        (cd plugins/notify && sha256sum -c SHA256SUMS)
        umask 077
        dir=plugins/notify/data
        install -d -m 0700 -o 10001 -g 10001 "$dir"
        tmp=$(mktemp "$dir/.token.XXXXXX")
        trap 'rm -f "$tmp"' EXIT
        docker compose exec -T hub /hub token > "$tmp"
        grep -Eq '^[0-9a-f]{64}$' "$tmp" || { echo 'Cannot read Hub token' >&2; exit 1; }
        chown 10001:10001 "$tmp"
        mv -f "$tmp" "$dir/hub.token"
        # Refresh metadata even for upgrades from ZIPs with identical file times and sizes.
        touch plugins/notify/notify-linux-amd64 plugins/notify/notify-linux-arm64
        plugin build --no-cache notify
        plugin up -d --no-build --force-recreate notify
        plugin ps
        verify_binary
        ;;
    verify) verify_binary ;;
    down) plugin down ;;
    status) plugin ps ;;
    logs) plugin logs --tail 40 notify ;;
    *) echo 'Usage: notify.sh up|down|status|verify|logs' >&2; exit 2 ;;
esac
