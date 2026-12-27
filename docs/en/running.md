# Running a task

[简体中文](../zh-CN/running.md) · [Home](../../README.md)

Set `FW_HOME` to a private absolute path for local orders, check results and
client state. Give `FW_REX` the absolute path of the installed Rex CLI. Set
`REX_SERVER` to the explicit address of the intended server. Never commit this
directory. Use the official interactive sign-in for each client. When connecting
Codex through `fw connect codex`, inspect the hook commands before trusting them.

## Review the proposed work

```bash
fw prepare T1 --repo . --project project.toml --page task.md --developer claude
fw approve T1 --revision "$revision"
fw ctl state T1
```

Review the returned order and baseline before setting `revision` to the returned
`Revision`. Address each entry in `Order.Before.Questions` with a separate
`--fix A1` or an eligible `--leave A0`. A changed branch or page requires a
fresh preparation. See [the protocol](../files.md) (Chinese) for the page format.

## Use the panel

The right-hand terminal block is the status of the whole task. The other block
is the development client's own terminal. You can type there during independent
checks. Numbers select an option and Enter submits it. Use `0` for a written
answer when available. Escape cancels. Press `p` to pause or continue, `y` to
focus development, `z` to toggle zoom and `?` for all actions. Use the mouse or
Page Up and Page Down to navigate. `x` requires confirmation before stopping.
A changed page invalidates an outstanding confirmation.

Set `FW_REDUCE_MOTION=1` in the panel process environment for a static display.
The panel reports waiting for permission when a candidate is ready for delivery.
A completed turn in a client does not establish delivery. Use `fw ctl find T1`
to recover a missing panel or `fw ctl stop T1` to stop the task.

The usage summary counts observed development turns once and includes replies
recorded in accepted stage receipts. It cannot measure retries internal to a
provider. Time is elapsed wall time split by task state, with quota waits
tracked separately.

## Merge locally

Press `m` on the delivery page and confirm, or run `fw ctl merge T1 <page-number>`.
The judge reopens the check and review receipts, reads the candidate again and
previews the merge. If the resulting files differ, all checks run again and
the same reviewer inspects the interaction with upstream changes. A task with
rework confirmations or human checks then needs a new confirmation. A long
review can outlive the command's wait. Follow the panel before retrying.

A successful update adds one squash commit to the approved local branch.
A branch with the same content needs no new commit. A conflicting checkout
stays available for you to resolve. The task worktree remains on disk. Nothing
is pushed by a local merge. Git uses repository-local identity settings or
the local Flywheel identity and creates an unsigned commit.
