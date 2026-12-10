#!/bin/sh
# update-jackui-port.sh — integrates jackui into gluetun's port forwarding.
#
# Called via VPN_PORT_FORWARDING_UP_COMMAND when ProtonVPN (re)assigns the
# forwarded port. JackUI uses a PULL model — it reads the port from gluetun's
# control server and restarts gracefully to rebind (anacrolix pins the port at
# boot). This script just FORCES an immediate refresh instead of waiting for the
# internal watcher's ~2min poll. It is idempotent: jackui only restarts if the
# port actually changed.
#
# Requires:
#   - TORRENT_PORT_FORWARD_TARGET=jackui (dispatches here in update-torrent-port.sh)
#   - JACKUI_CONTROL_TOKEN set BOTH in gluetun (this script) and in jackui (handler)
#   - jackui in the SAME netns as gluetun (network_mode: container/service:gluetun),
#     reachable at localhost:8989
#
# Token rotation: JACKUI_CONTROL_TOKEN must be changed on BOTH sides together
# (gluetun env and jackui env, then recreate both containers). A token that
# differs on one side makes the endpoint answer 401, and this script stops at
# once (exit 2) instead of retrying a request that can never succeed — only
# jackui's ~2min internal watcher keeps rebinding until the tokens match again.
#
# Exit codes: 0 refreshed (or token unset here: nothing to do); 1 jackui never
# became reachable / kept failing with 5xx; 2 401 token mismatch; 3 503 token
# not configured in jackui; 4 another non-retryable HTTP status (4xx).
#
# Retries (connection errors and 5xx other than 503, i.e. jackui restarting)
# are tunable for tests: JACKUI_REFRESH_URL, JACKUI_REFRESH_RETRIES,
# JACKUI_REFRESH_DELAY. Works with busybox wget (gluetun image) and GNU wget.

JACKUI_URL="${JACKUI_REFRESH_URL:-http://localhost:8989/api/stream/peer-port/refresh}"
TOKEN="${JACKUI_CONTROL_TOKEN:-}"
MAX_RETRIES="${JACKUI_REFRESH_RETRIES:-18}"
RETRY_DELAY="${JACKUI_REFRESH_DELAY:-10}"

if [ -z "$TOKEN" ]; then
    echo "JACKUI_CONTROL_TOKEN not set; skipping jackui refresh" >&2
    exit 0
fi

# wget's stderr carries the HTTP status. Without a writable temp dir the
# script still refreshes; it just cannot tell 401/503 apart (plain retries).
if ERR_FILE=$(mktemp 2>/dev/null); then
    trap 'rm -f "$ERR_FILE"' EXIT
else
    ERR_FILE=/dev/null
fi

# http_status prints the last HTTP status code wget reported on stderr (-S
# server headers, or busybox's "server returned error: HTTP/1.1 401 ..."), or
# nothing when no response arrived (connection refused, timeout, DNS).
http_status() {
    sed -n 's/.*HTTP\/[0-9.]* \([0-9][0-9][0-9]\).*/\1/p' "$ERR_FILE" | tail -n 1
}

attempt=0
while [ "$attempt" -lt "$MAX_RETRIES" ]; do
    attempt=$((attempt + 1))
    rc=0
    RESP=$(wget -q -S -O- --post-data='' --header="Authorization: Bearer $TOKEN" "$JACKUI_URL" 2>"$ERR_FILE") || rc=$?
    if [ "$rc" -eq 0 ]; then
        echo "jackui peer-port refresh: $RESP"
        exit 0
    fi
    status=$(http_status)
    # GNU wget reports an authentication failure as exit 6 even when -S
    # output is missing; busybox always exits 1 and relies on the status line.
    if [ -z "$status" ] && [ "$rc" -eq 6 ]; then
        status=401
    fi
    case "$status" in
    401)
        echo "jackui refused the control token (HTTP 401): JACKUI_CONTROL_TOKEN differs between gluetun and jackui; update it on both sides together. Not retrying." >&2
        exit 2
        ;;
    503)
        echo "jackui has no control token configured (HTTP 503): set JACKUI_CONTROL_TOKEN in jackui too. Not retrying." >&2
        exit 3
        ;;
    4[0-9][0-9])
        echo "jackui peer-port refresh rejected with HTTP $status; not retrying." >&2
        exit 4
        ;;
    esac
    reason="unavailable"
    [ -n "$status" ] && reason="answered HTTP $status"
    echo "jackui $reason (attempt $attempt/$MAX_RETRIES); waiting ${RETRY_DELAY}s..."
    sleep "$RETRY_DELAY"
done

echo "Could not reach the jackui refresh endpoint after $MAX_RETRIES attempts" >&2
exit 1
