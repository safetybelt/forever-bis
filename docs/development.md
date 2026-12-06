# Local development

Use the Go toolchain specified in `go.mod`. The Node version in `.nvmrc` is for site development. The foundation checks run on Go alone. Run the make targets from a Git checkout in a POSIX shell or Git Bash on Windows.

- `make setup` prepares the pinned simulator, installs the project’s Go tools in the Go build cache, and configures the checkout to use the versioned pre-commit hook.
- `make check` verifies gofmt, runs go vet and golangci-lint, then runs every unit and adapter contract test with the embedded item database. CI invokes this target on every push. The hook runs the formatting, vet, and lint steps on the staged sources.

Upstream ships its protobuf schemas and omits generated Go bindings. Setup fetches the exact commit into a separate build directory, generates the bindings with pinned Go tools, and selects the resulting module with a local Go workspace. To update the simulator, change its pseudo-version and adjacent full commit in `go.mod`, match its Go toolchain, and run `make check`.
