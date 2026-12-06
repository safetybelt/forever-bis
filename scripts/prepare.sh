#!/bin/sh
set -eu

# Bootstrap the workspace before any Go command tries to load it.
workspace=$GOWORK
export GOWORK=off
module=github.com/wowsims/forever
version=$(awk -v m="$module" '$1 == m {print $2}' go.mod)
commit=$(awk -v m="$module" '$1 == m {print $4}' go.mod)
short=$(printf '%.12s' "$commit")
case "$version" in
    *-"$short") ;;
    *) echo "upstream commit and pseudo-version in go.mod disagree" >&2; exit 1 ;;
esac
test "${#commit}" = 40

# Keep the checkout and generated files outside the project and the Go module cache.
cache="$(go env GOCACHE)/forever-bis"
mkdir -p "$cache"
source="$cache/$commit"
if ! test -d "$source"; then
    stage=$(mktemp -d "$cache/build-XXXXXXXX")
    trap 'rm -rf "$stage"' EXIT
    git -C "$stage" init -q
    git -C "$stage" fetch -q --depth=1 --no-tags "https://$module.git" "$commit"
    git -C "$stage" checkout -q --detach "$commit"
    go run ./scripts/genproto "$stage" "$source"
fi

mkdir -p .build
if ! test -f "$workspace"; then
    (cd .build && go work init ..)
fi
GOWORK="$workspace" go work edit "-replace=$module@$version=$source"
