#!/usr/bin/env bash
set -eu
admit=$1
hard=$2
shift 2
now=$(date -u +%s%3N)
if ((now >= admit)); then exit 75; fi
# Round down and reserve one second for launch. GNU timeout owns the process
# group independently of the Node orchestrator and its checkpoint verification.
seconds=$(((hard - now) / 1000 - 2))
if ((seconds < 1)); then exit 75; fi
exec /usr/bin/timeout --signal=TERM --kill-after=1s "${seconds}s" "$@"
