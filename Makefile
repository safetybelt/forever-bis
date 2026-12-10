.PHONY: setup prepare check-fast check

export GOWORK := $(abspath .build/go.work)

setup: prepare
	go tool golangci-lint version
	git config --local core.hooksPath .githooks

prepare:
	sh scripts/prepare.sh

check-fast: prepare
	sh scripts/check-format.sh
	go vet -tags=with_db ./...
	go tool golangci-lint run --build-tags=with_db ./...

check: check-fast
	sh scripts/test-prepare.sh
	go test -tags=with_db -count=1 ./...
	node --test scripts/dps-segment.test.mjs
	@sh -c "echo All checks passed."
