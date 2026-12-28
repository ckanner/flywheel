#!/usr/bin/env python3
"""Run the real Rex loader against disposable versions of existing configs."""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


def check(fw, rex):
    actions = sorted("flywheel_" + name for name in ("start", "decide", "pause", "quota"))
    for index, body in enumerate((
        'rex.action{name="existing",title="local",run=function() end}',
        'return {}',
        'do return end',
        '--[[\nrequire("flywheel")\n]]',
        'if false then\nrequire("flywheel")\nend',
    )):
        with tempfile.TemporaryDirectory(prefix="fw-rex-install-") as root:
            home = Path(root).resolve()
            entry = home / ("init.lua" if not index else "custom.lua")
            original = "-- private contents\n" + body
            entry.write_text(original)
            env = {"PATH": "/usr/bin:/bin", "HOME": str(home), "FW_REX": rex,
                   "FW_HOME": str(home / "store"), "REX_SERVER": str(home / "no.sock"),
                   "REX_CONFIG": str(entry), "TMPDIR": str(home)}

            def run(*args):
                return subprocess.check_output(args, env=env, text=True, cwd=home, timeout=15)

            command = [fw, "rex", "install"]
            if not index:
                # An explicit directory overrides the otherwise active config.
                env["REX_CONFIG"] = str(home / "other.lua")
                command += ["--dir", str(home)]
            preview = run(*command)
            match = re.search(r"--apply ([0-9a-f]{64})", preview)
            if not match or "private contents" in preview or entry.read_text() != original:
                raise SystemExit("unsafe or incomplete preview")
            run(*command, "--apply", match[1])
            if "--apply " in run(*command) or not entry.read_text().endswith(body):
                raise SystemExit("installation is not idempotent")
            report = json.loads(run(rex, "--autostart=false", "config", "check", str(entry), "--json"))
            expected = actions if index else ["existing"] + actions
            got = sorted(a["name"] for a in report["actions"] or [])
            if got != expected or report["bindings"] != 0:
                raise SystemExit(f"unexpected actions or bindings: {got}")
            if not index:
                script = Path(__file__).with_name("preview.lua").read_text()
                source = (home / "flywheel.lua").read_text()
                fixture = home / "preview.lua"
                fixture.write_text(script.replace("-- installed module", source))
                try:
                    run(rex, "--autostart=false", "config", "check", str(fixture))
                except subprocess.CalledProcessError as error:
                    print(error.output, file=sys.stderr)
                    raise
                print("prompts: folder warning, preview, cancellation and confirmed save")
            if any((home / p).exists() for p in (".config", "other.lua", "no.sock")):
                raise SystemExit("left the selected configuration or contacted a server")
            print(f"config {index+1}: four Flywheel actions, no new bindings")


if __name__ == "__main__":
    if len(sys.argv) == 2:
        check(str(Path(sys.argv[1]).resolve()), os.environ["FW_REX"])
    else:
        with tempfile.TemporaryDirectory(prefix="fw-verify-") as root:
            fw = str(Path(root).resolve() / "fw")
            subprocess.run(["go", "build", "-o", fw, "./cmd/fw"], check=True)
            check(fw, os.environ["FW_REX"])
