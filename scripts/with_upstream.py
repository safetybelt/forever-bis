"""Run a Go command with the pinned simulator's generated protobuf bindings."""

import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[1]
MODULE = "github.com/wowsims/forever"


def main(args):
    if not args:
        sys.exit("usage: python scripts/with_upstream.py test -tags=with_db ./...")
    pin = re.search(
        rf"^\s*{re.escape(MODULE)} (\S+) // ([0-9a-f]{{40}})$",
        (ROOT / "go.mod").read_text(), re.MULTILINE,
    )
    if not pin or not pin[1].endswith("-" + pin[2][:12]):
        sys.exit("go.mod must pin forever to a pseudo-version and its matching full commit")
    version, commit = pin.groups()

    with tempfile.TemporaryDirectory(prefix="forever-bis-") as temp:
        work = Path(temp)
        source = work / "forever"
        subprocess.run(["git", "init", "--quiet", source], check=True)
        subprocess.run(["git", "fetch", "--quiet", "--depth=1", "--no-tags",
                        f"https://{MODULE}.git", commit], cwd=source, check=True)
        subprocess.run(["git", "checkout", "--quiet", "--detach", commit], cwd=source, check=True)

        # The schema and the generator version both belong to this checkout.
        env = dict(os.environ, GOWORK="off", GOBIN=str(work))
        subprocess.run(["go", "install", "google.golang.org/protobuf/cmd/protoc-gen-go"],
                       cwd=source, env=env, check=True)
        env["PATH"] = str(work) + os.pathsep + env["PATH"]
        schemas = sorted(path.name for path in (source / "proto").glob("*.proto"))
        subprocess.run(["protoc", "-I=proto", "--go_out=sim/core",
                        "--go_opt=Mgoogle/protobuf/descriptor.proto=google.golang.org/protobuf/types/descriptorpb",
                        *schemas], cwd=source, env=env, check=True)

        # A version-specific replacement only applies to the revision we prepared.
        env["GOWORK"] = str(work / "go.work")
        subprocess.run(["go", "work", "init", ROOT], cwd=work, env=env, check=True)
        subprocess.run(["go", "work", "edit", f"-replace={MODULE}@{version}={source}"],
                       cwd=work, env=env, check=True)
        return subprocess.run(["go", *args], cwd=ROOT, env=env).returncode


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
