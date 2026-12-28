# Flywheel

[简体中文](README.zh-CN.md)

Flywheel runs a task in Rex on macOS. You approve what to build and how to check it.
The development client works in its own Git worktree. A Go process checks each
candidate, asks a different client for a review and returns unresolved findings to
the developer. The panel in Rex shows the current decision and the evidence.

## First run

Use macOS, Go 1.27 or newer, Git, Python 3 and Rex with server API revision 64
or later. The standard build and review loop uses the official Claude Code
and Codex CLIs. Some workflows also use Antigravity (`agy`). This checkout
builds a standalone executable. Earlier npm and DSH installations are separate.

```bash
go build -o bin/fw ./cmd/fw
export PATH="$PWD/bin:$PATH"
fw --help
```

Keep this executable in a stable location. Set `FW_HOME` to a private directory
outside your project, `FW_REX` to the absolute Rex CLI path and `REX_SERVER` to
the address of the intended server. Follow the [setup guide](docs/en/running.md)
to sign in and check the four hooks in `fw connect codex`. Check local setup with
`fw doctor claude` and `fw doctor codex`. Preview the optional command palette actions
with `fw rex install`.

In a **trusted project** with a local commit, run `fw project --repo .`.
Review the proposed checks and follow the printed confirmation command
if needed. Starting a task uses your client subscriptions.

```bash
fw start T1 --repo . --request "Show a hint when the list is empty"
```

Review the draft in Rex. Press `s` to request review, `a` to approve the
reviewed plan and `?` for available actions. Local merge is a separate decision.
Use `fw ctl find T1` to recover the panel.

## Verify a checkout

```bash
go vet ./...
env -u REX_SERVER -u REX_BLOCK -u FW_HOME FW_HOST=none FW_E2E_HOST=none go test -race -timeout 180m ./...
```

This suite uses test clients and may take hours. For the separate terminal
suite set `FW_REX` and run `bash .github/fw-full/rex.sh "$(mktemp -d)"`. Tests use private
servers. The terminal suite also checks subtests that need Rex, including
stop, missing receipts and restart. Never target an existing personal session. See the
[file and command reference](docs/files.md) and [validation records](docs/steps/)
in Chinese for the scope of each check.
