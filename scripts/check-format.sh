#!/bin/sh
set -eu
files=$(gofmt -l .)
if test -n "$files"; then
    printf 'Run gofmt on these files:\n%s\n' "$files" >&2
    exit 1
fi
