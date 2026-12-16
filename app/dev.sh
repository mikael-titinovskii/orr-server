#!/bin/sh
# Hot-reloading API for development: rebuild and restart `orr serve` whenever a
# Go file (or a store migration) changes. No extra tooling — plain POSIX sh plus
# the find in Git Bash/macOS/Linux, so `make dev` works out of the box.
#
# The server still binds ORR_LISTEN (8788 by default), which the Docker app
# container also publishes. Stop that container first (`make down`) or this will
# exit with "address already in use".
set -eu
cd "$(dirname "$0")"

BIN=bin/orr.exe
# The change-detection stamp lives outside the tree so it never shows up in a
# diff; a fresh run gets a fresh stamp.
STAMP="${TMPDIR:-/tmp}/orr-dev-watch.$$.stamp"
APP_PID=""

start() {
	./"$BIN" serve &
	APP_PID=$!
}

shutdown() {
	if [ -n "$APP_PID" ] && kill -0 "$APP_PID" 2>/dev/null; then
		kill "$APP_PID" 2>/dev/null || true
		wait "$APP_PID" 2>/dev/null || true
	fi
	APP_PID=""
}

# Ctrl-C stops the server too, and the EXIT trap covers a build error or a clean
# return.
trap 'shutdown; [ -n "$STAMP" ] && rm -f "$STAMP"; exit 0' INT TERM EXIT

echo "building…"
go build -o "$BIN" ./cmd/orr
: > "$STAMP"
start
# A taken port (another `make dev`, `make api` or the container stack) makes orr
# exit at once; say so instead of falling into the restart loop below.
sleep 1
if ! kill -0 "$APP_PID" 2>/dev/null; then
	echo "orr exited immediately - is another server already on ORR_LISTEN (8788)?"
	echo "Stop it first (make down, or Ctrl-C in the other make dev)."
	exit 1
fi
echo "watching cmd/ and internal/ for changes (Ctrl-C to stop)…"

while true; do
	sleep 1
	changed=$(find cmd internal \( -name '*.go' -o -name '*.sql' \) -newer "$STAMP" -print -quit 2>/dev/null || true)
	if [ -n "$changed" ]; then
		echo "change: $changed — rebuilding…"
		if go build -o "$BIN" ./cmd/orr; then
			shutdown
			start
			echo "restarted ($(date '+%H:%M:%S'))."
		else
			echo "build failed; keeping the running server."
		fi
		: > "$STAMP"
	elif ! kill -0 "$APP_PID" 2>/dev/null; then
		# The server exited on its own — a bind race with a container releasing
		# the port, or a crash. Bring it back rather than leaving the watcher up
		# with nothing serving.
		sleep 2
		echo "server not running; restarting…"
		start
	fi
done
