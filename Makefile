.PHONY: setup prepare check-fast check

export GOWORK := $(abspath .build/go.work)

setup: prepare
	npm ci --prefix site
	go tool golangci-lint version
	git config --local core.hooksPath .githooks

prepare:
	sh scripts/prepare.sh

site/node_modules/.package-lock.json: site/package.json site/package-lock.json
	npm ci --prefix site

check-fast: prepare site/node_modules/.package-lock.json
	npm --prefix site run lint
	npm --prefix site run format:check
	sh scripts/check-format.sh
	go vet -tags=with_db ./...
	go tool golangci-lint run --build-tags=with_db ./...

check: check-fast
	sh scripts/test-prepare.sh
	go test -tags=with_db -count=1 ./...
	node --test scripts/dps-segment.test.mjs
	npm --prefix site test
	npm --prefix site run build:fixture
	@sh -c "echo All checks passed."
