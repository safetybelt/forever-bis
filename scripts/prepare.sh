#!/bin/sh
set -eu

# Bootstrap the workspace before any Go command tries to load it.
workspace=$GOWORK
export GOWORK=off
module=github.com/wowsims/forever
version=$(awk -v m="$module" '$1 == m {print $2}' go.mod)
commit=$(awk -v m="$module" '$1 == m {print $4}' go.mod)
short=$(printf '%.12s' "$commit")
test "${#commit}" = 40
ref=$commit
case "$version" in
    *-"$short") ;;
    *-*) echo "upstream commit and pseudo-version in go.mod disagree" >&2; exit 1 ;;
    *) ref="refs/tags/$version" ;;
esac

# Keep the checkout and generated files outside the project and the Go module cache.
cache="$(go env GOCACHE)/forever-bis"
mkdir -p "$cache"
source="$cache/$commit"
if ! test -d "$source"; then
    stage=$(mktemp -d "$cache/build-XXXXXXXX")
    trap 'rm -rf "$stage"' EXIT
    git -C "$stage" init -q
    git -C "$stage" fetch -q --depth=1 --no-tags "https://$module.git" "$ref"
    test "$(git -C "$stage" rev-parse 'FETCH_HEAD^{commit}')" = "$commit"
    git -C "$stage" checkout -q --detach "$commit"
    if test "$ref" != "$commit"; then
        printf '%s\n' "$version" > "$stage/.forever-bis-tag"
    fi
    go run ./scripts/genproto "$stage" "$source"
fi
if test "$ref" != "$commit"; then
    test "$(cat "$source/.forever-bis-tag")" = "$version"
fi

mkdir -p .build
rm -f "$workspace"
(cd .build && go work init ..)
GOWORK="$workspace" go work edit "-replace=$module@$version=$source"
