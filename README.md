# Flywheel

[简体中文](README.zh-CN.md)

Flywheel runs a task in Rex on macOS. You approve what to build and how to check it.
The development client works in its own Git worktree. A Go process checks each
candidate, asks a different client for a review and returns unresolved findings to
the developer. The panel in Rex shows the current decision and the evidence.

This branch is under validation. A successful build alone does not establish
compatibility with your installed client versions, accounts or terminal.

## Build and verify

Use Go 1.27 or newer, Python 3 and Git on macOS. Use an isolated Rex server
for live terminal tests. Point `REX_SERVER` at that server explicitly. Never
run the test suite against a personal session.

```bash
go build -o bin/fw ./cmd/fw
go vet ./...
FW_HOST=none FW_E2E_HOST=none go test -race -timeout 180m ./...
```

Read [the operator guide](docs/en/running.md) before starting a task.
The [file and command reference](docs/files.md) and [validation records](docs/steps/)
are in Chinese.
