#!/bin/sh
set -eu

# Exercise workspace generation with cached fixtures and the real Go toolchain.
fixture=$(mktemp -d .build/test-prepare-XXXXXXXX)
trap 'rm -rf "$fixture"' EXIT
cp scripts/prepare.sh "$fixture/"
fixture_path="${GOWORK%/*}/${fixture##*/}"
(
    cd "$fixture"
    export GOWORK="$fixture_path/.build/go.work"
    export GOCACHE="$fixture_path/cache"
    module=github.com/wowsims/forever
    go_version=$(GOWORK=off go env GOVERSION)
    for pin in 1 2 3; do
        short=$(printf '%012d' "$pin")
        commit=$(printf '%s%028d' "$short" 0)
        version="v1.0.0-20261206000000-$short"
        printf 'module example.com/workspace-test\n\ngo 1.26.0\n\ntoolchain %s\n\nrequire (\n\t%s %s // %s\n)\n' \
            "$go_version" "$module" "$version" "$commit" > go.mod
        mkdir -p "$GOCACHE/forever-bis/$commit"
        sh prepare.sh
        if ! awk -v go_version="${go_version#go}" -v module="$module" -v version="$version" '
            $1 == "go" && $2 == go_version { current_go = 1 }
            $1 == "replace" || $1 == module { replacements++ }
            $1 == "replace" && $2 == module && $3 == version { current_pin = 1 }
            END { exit !(current_go && replacements == 1 && current_pin) }
        ' "$GOWORK"; then
            printf 'Unexpected workspace for pin %s:\n' "$version" >&2
            cat "$GOWORK" >&2
            exit 1
        fi
        # Simulate the workspace left by a developer using an older toolchain.
        go work edit -go=1.26.0
    done
)
