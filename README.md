# forever-bis

This project computes best-in-slot gear for WoW Forever using the simulator pinned in `go.mod`.

## Running the tests

Install Git, Python 3, `protoc` (the protobuf compiler), and the Go toolchain named in `go.mod`. From the repository root, run

```sh
python scripts/with_upstream.py test -tags=with_db -count=1 ./...
```

The helper checks out the exact simulator commit into a temporary directory, generates its Go bindings from the pinned schemas, and points a temporary Go workspace at that build. The `with_db` tag loads the embedded item data into the simulator. The helper also accepts other Go commands, such as `build -tags=with_db ./...`.

To bump upstream, update the module pseudo-version and adjacent full commit in `go.mod`, match the upstream Go toolchain, then run the contract suite.
