#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-or-later
# Copyright (C) 2026 techgaud
#
# courier integration test harness: the first real delivery tests for every
# courier channel. It starts three throwaway, self-hostable servers (ntfy,
# gotify, mailpit), runs `go test -tags=integration` against them and
# against an in-process HTTP catcher, and tears everything down after.
#
# Tier 1 (delivery-proven): ntfy, gotify, and smtp send a real Notification
# through courier and then read it back via that server's own API.
#
# Tier 2 (request-shape-verified): discord, slack, mattermost, webhook,
# telegram, pushover, matrix, and the gatus sink point at an in-process HTTP
# catcher the test binary itself runs, since those channels need a real
# third-party account or instance this harness cannot obtain. These tests
# only prove the outbound request is shaped correctly. See ../../docs/TESTING.md.
#
# Every Docker object this script creates is named with the prefix
# "courier-itest-". It never touches any other container or network. Cleanup
# runs on exit (success, failure, or interrupt) via the trap below, so a
# failed run does not leave test objects behind.
#
# Usage: test/integration/run.sh [--keep] [--go-image IMAGE]
#   --keep             skip cleanup at the end (for debugging a failure)
#   --go-image IMAGE   golang image to run the tests in (default golang:1.26.11, by digest)

set -euo pipefail

HARNESS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$HARNESS_DIR/../.." && pwd)"

KEEP=0
# Pinned to golang:1.26.11 by digest, the patched toolchain the suite builds on.
# go.mod's floor stays go 1.25.0, which the 1.26 toolchain satisfies without a
# download.
GO_IMAGE="golang:1.26.11@sha256:dd1390438221f8eeb6ac8d2c298a22a55a7212a09d2e66bee100f6103e036d62"
while [ $# -gt 0 ]; do
  case "$1" in
    --keep) KEEP=1; shift ;;
    --go-image) GO_IMAGE="$2"; shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

NET=courier-itest-net
NTFY=courier-itest-ntfy
GOTIFY=courier-itest-gotify
MAILPIT=courier-itest-mailpit
RUNNER=courier-itest-runner

log() { printf '\n=== %s ===\n' "$1"; }

cleanup() {
  if [ "$KEEP" -eq 1 ]; then
    log "skipping cleanup (--keep); remove courier-itest-* by hand when done"
    return
  fi
  log "cleanup"
  docker rm -f "$RUNNER" >/dev/null 2>&1 || true
  docker rm -f "$NTFY" "$GOTIFY" "$MAILPIT" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# --- start clean, in case a previous run was interrupted --------------------

log "clearing any leftover courier-itest-* objects"
docker rm -f "$RUNNER" "$NTFY" "$GOTIFY" "$MAILPIT" >/dev/null 2>&1 || true
docker network rm "$NET" >/dev/null 2>&1 || true

# --- network ------------------------------------------------------------

log "creating $NET"
docker network create "$NET" >/dev/null

# --- tier 1 servers ----------------------------------------------------

log "starting $NTFY (binwiederhier/ntfy)"
docker run -d --name "$NTFY" --network "$NET" \
  binwiederhier/ntfy serve >/dev/null

log "starting $GOTIFY (gotify/server)"
docker run -d --name "$GOTIFY" --network "$NET" \
  gotify/server >/dev/null

log "starting $MAILPIT (axllent/mailpit)"
docker run -d --name "$MAILPIT" --network "$NET" \
  axllent/mailpit >/dev/null

wait_ready() {
  local name="$1" url="$2"
  log "waiting for $name to answer $url"
  docker run --rm --name "courier-itest-wait-$name" --network "$NET" \
    curlimages/curl:latest \
    -sf --retry 30 --retry-delay 1 --retry-connrefused --retry-all-errors "$url" >/dev/null
  echo "$name is ready"
}

wait_ready ntfy "http://$NTFY:80/v1/health"
wait_ready gotify "http://$GOTIFY:80/version"
wait_ready mailpit "http://$MAILPIT:8025/api/v1/info"

# --- run the integration tests ------------------------------------------

log "running go test -tags=integration against $NET (image $GO_IMAGE)"
set +e
docker run --rm --name "$RUNNER" --network "$NET" \
  -v "$REPO_ROOT":/src:ro \
  -w /src \
  -e NTFY_URL="http://$NTFY:80" \
  -e GOTIFY_URL="http://$GOTIFY:80" \
  -e MAILPIT_SMTP_HOST="$MAILPIT" \
  -e MAILPIT_SMTP_PORT="1025" \
  -e MAILPIT_HTTP_URL="http://$MAILPIT:8025" \
  -e GOCACHE=/tmp/gocache \
  "$GO_IMAGE" \
  go test -tags=integration -count=1 -v ./test/integration/...
STATUS=$?
set -e

if [ $STATUS -ne 0 ]; then
  log "FAIL: integration tests exited $STATUS"
  echo "--- $NTFY logs (tail) ---"
  docker logs --tail 40 "$NTFY" 2>&1 || true
  echo "--- $GOTIFY logs (tail) ---"
  docker logs --tail 40 "$GOTIFY" 2>&1 || true
  echo "--- $MAILPIT logs (tail) ---"
  docker logs --tail 40 "$MAILPIT" 2>&1 || true
  exit $STATUS
fi

log "PASS"
