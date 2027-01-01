# Running a task

[简体中文](../zh-CN/running.md) · [Home](../../README.md)

- **First task** — [Check your setup](#check-your-setup), [start in Rex](#start-in-rex), [use the panel](#use-the-panel) and [inspect a delivery](#inspect-a-delivery).
- **Long tasks** — [Handle interruptions](#limits-and-interruptions), [split the work into sessions](#one-delivery-across-multiple-sessions) or [deliver in parts](#deliver-in-separate-parts).
- **Read-only work** — [Review a branch](#review-a-branch-without-starting-a-build), [investigate a question](#investigate-a-question) or [check a GitHub issue](#investigate-a-github-issue).
- **Channels** — [Reminders](#optional-one-way-reminders), [automatic intake](#automatic-intake-in-rex) and [Feishu tasks](#receive-tasks-from-feishu) are optional. [Incident handling](#turn-incident-handling-on-or-off) is off by default.

## Before you connect

Run `fw --help` for the list of common actions before connecting any client.
Set `FW_HOME` to a private absolute path for local orders, check results and
client state. Give `FW_REX` the absolute path of the installed Rex CLI. Set
`REX_SERVER` to the explicit address of the intended server. Never commit this
directory. Use the official interactive sign-in for each client. When connecting
Codex through `fw connect codex`, inspect the hook commands before trusting them.

Check `REX_SERVER` in the target Rex terminal. For a local service use an
absolute socket path or a `unix:///` address. This example keeps the current
server, respects existing settings and uses the default data directory if
`FW_HOME` is unset.

```bash
export FW_HOME="${FW_HOME:-$HOME/.flywheel/rex}"
export FW_REX="${FW_REX:-$(command -v rex)}"
printf '%s\n' "$FW_HOME" "$FW_REX" "$REX_SERVER"
```

Check all three values. If the server address is empty or points elsewhere,
set `REX_SERVER` before continuing. Set `FW_REX` to the absolute CLI path
if `rex` is missing from PATH.

Use the same installation of `fw` for setup and tasks. To select a specific
Codex binary, set `program` under `[clients.codex]` in `$FW_HOME/config.toml` to
its absolute path. The connection, diagnostics and tasks use that binary.
If omitted, they look up `codex` on PATH. The client records consent under
`$FW_HOME/clients/codex`. Review the four `fw hook codex` commands there.
Use `/hooks` if needed. Exit the client after approval.

## Check your setup

Run `fw doctor` after installation or an update to check all three clients.
With just Claude Code and Codex installed, run `fw doctor claude` and
`fw doctor codex` separately. The command checks the selected
Rex server's API revision and required methods, the configured programs
and the local Codex hook registration.
It makes no model requests and does not grant trust. Run `fw connect codex`
from the same installed binary if the official client still needs approval.

For a live exercise run `fw doctor --live codex`. You can also choose `claude`
or `agy`. Omit the name to check all three. Each selected client gets up to
three requests at the routine tier. This consumes subscription quota. The
official clients may keep exercise sessions and profiles. The diagnostic
uses an empty temporary directory and sends no project files. It requires
the same session to return a first answer, a correction and a final result
in the prescribed format. Run an interactive task to check actual hook
delivery, trust dialogs and the Rex panel.

## Start in Rex

Use a trusted project and a reviewed `project.toml`. The configuration can also
live outside the repository. Omit `--request` to read the request from stdin.

Run `fw project --repo .` to preview checks and test globs inferred from the
current commit. Confirm with `--apply <digest>` to save a new configuration under
`$FW_HOME/projects/`. Existing files are preserved. Without `--project` an
in-repository `project.toml` takes precedence. Its contents must match the
starting commit. If the repository has no configuration, the command finds
the one saved in the private directory above. Use `--project path` to select
a different file. The Rex action shows the proposed settings line by line.
Select a row to see the full line, then return to the preview. Only the last
row saves the configuration. Cancelling the preview leaves it unsaved.

```bash
fw start T2 --repo . --request "Show a label for an empty list"
```

The first tab holds the planning client and the panel. Discuss the draft there.
Use `s` to submit the displayed revision for review by another provider.
Editing the draft invalidates the approval page. Use `r` to request a change.
Select each baseline question by number, use the arrows to choose and press
Enter. Only an eligible pre-existing failure unrelated to the request can be
left unresolved. Use `t` for development difficulty and `a` to approve.
The panel moves next to development and the original chat stays available.

`--planner codex` and `--developer codex` select clients explicitly. The default
planner is Claude. Difficulty determines the default developer.
`--unattended` lets the planner submit a ready draft and lets the judge
start development after review. It applies to a low-risk first version of a
small or medium code task with no design, outstanding choices or unexplained
baseline failures. It never authorizes a merge. A client's first project trust
prompt and interactive sign-in still require attention.

## Work in an ordinary folder

In Rex, choose the folder option outside a Git checkout. On the command line,
use `--folder` instead of `--repo` with `project`, `start` or `prepare`.

```bash
fw project --folder ./notes
# Review the preview first. Supply its digest with --apply to save the settings.
fw start T4 --folder ./notes --request "Show a label for an empty list"
```

Use a dedicated, trusted folder. Check **all** files before the preview.
The private Git snapshot in `$FW_HOME/folders/` includes ignored files. Clients
working on the task can see their contents. Keep credentials and unrelated data
out. The folder must be separate from the data directory. Only your regular
files and directories are supported, with up to 20,000 entries including the
root, 16 MiB per file and 64 MiB total. Links, special files, client settings,
common secret paths, `node_modules` and `.venv` are refused. Both branches in
`[git]` must be `main`. Leave `paths.bring` empty. No remote is configured.

Close editors and leave the folder before confirming `m`. Review the paths on
the page. For a change, Flywheel stages the checked result on the same volume,
rechecks the original and swaps the two directories atomically on supported
macOS filesystems. Reopen the folder afterwards. An existing process can still
write to the old directory in the sibling `.fw-backup-…/original`. Keep that
backup until you have compared both copies. If confirmation is interrupted,
check the panel and both directories before making further changes.

## Start with a hand-written agreement

```bash
fw prepare T1 --repo . --page task.md --developer claude
```

Review the returned order and baseline before setting `revision` to the returned
`Revision`. Address each entry in `Order.Before.Questions` with a separate
`--fix A1` or an eligible `--leave A0`. A changed branch or page requires a
fresh preparation. See [the protocol](../files.md) (Chinese) for the page format.

```bash
fw approve T1 --revision "$revision"
fw ctl state T1
```

## Measure a result or score examples

Set a target in the project's existing `project.toml`. A measurement command runs 2 to 100 times and prints one finite number. Use `relation = "<="` for lower values such as latency. A numeric command with named test cases should also write a JUnit report via the project's `report` setting. Choose the target before approving the work. The panel shows the target, initial average and range.

To grade text examples, keep the source outside both the repository and the working copies. Import through standard input under the same `FW_HOME` as the task. Use synthetic data and keep the original out of clients' reach.

```sh
fw samples import <<'EOF'
{"cases":[
  {"id":"C1","input":"red\n","expect":"RED\n","private":false,"required":false},
  {"id":"C2","input":"blue\n","expect":"BLUE\n","private":true,"required":true}
]}
EOF
```

Copy the returned `id` into the following example. Use a real command from the project.

```toml
[check.case]
run = "/bin/sh upper.sh"
timeout = 60
[check.case.metric]
relation = ">="
threshold = 2.0
samples = 3
suite = "replace-with-the-returned-id"
```

Write `- A1 [检查，量数值] /bin/sh upper.sh （R1）` in the agreement. Describe the public example under it as `A1.1`. Map it to `suite#C1` in `.fw/cases.json`. The developer reads the signed targets and public examples in `.fw/agreement/metrics-1.json` for version 1. Only the judge loads the full set.

Each input goes to a fresh copy on standard input. On success, combined standard output and error must match the expected text byte for byte, including newlines. Each match earns one point. The average must meet the target and every required case must pass every time. A nonzero exit is a check failure. A changed set, a timeout or an incomplete baseline prevents approval or delivery. Use the set for evaluation, never to store credentials.

## Use the panel

The panel uses the terminal background to select the light or dark palette.
It rechecks on focus and about every two seconds. If the terminal does not
report a background it keeps the basic palette. Set `FW_REDUCE_MOTION=1`
before opening a task to disable animation. The layout adapts as you resize.

The right-hand terminal block is the status of the whole task. The other block
is the development client's own terminal. You can type there during independent
checks. Numbers select an option and Enter submits it. Use `0` for a written
answer when available. Escape cancels. Press `p` to pause or continue, `y` to
focus development, `z` to toggle zoom and `?` for all actions. Use the mouse or
Page Up and Page Down to navigate. `x` requires confirmation before stopping.
A changed page invalidates an outstanding confirmation.

The panel reports waiting for permission when a candidate is ready for delivery.
Only the Claude development session starts with
`CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1` to suppress its own terminal status
and automatic title updates. Planning keeps native prompts. Codex can
report completion while the panel is still checking the code. Follow the
panel for delivery. Use `fw ctl find T1`
to recover a missing panel or `fw ctl stop T1` to stop the task.
After recovery confirms the old check processes are gone, `find` lifts
a pause caused by that cleanup, even if the judge restarted. It waits for
the judge to acknowledge this request after a successful sweep. A manual
pause or an earlier check failure that paused the task stays in effect.

A client can switch transcript files within a session. If Flywheel has
paused because earlier text changed, check the session in Rex before
resuming. A new turn can still appear as busy during that pause. Flywheel
rejects delivery actions while paused. Submit them again after resuming
and reviewing the current page.

The usage summary counts observed planning and development turns once and includes replies
recorded in accepted stage receipts. It cannot measure retries internal to a
provider. Time is elapsed wall time split by task state, with quota waits
tracked separately.

If a second notification arrives while Flywheel is processing a question or dispute from the same turn, the inbox message tells the developer to stop and wait. Leave the files and receipt untouched. Flywheel keeps the pending work and restores the original instructions if another attempt is needed.

If two turns end without a receipt for the same work, Flywheel voids the letter and asks for your decision. Ignore any queued notification that points to the void letter. The work stays on the list until you decide how to continue.

### Inspect a delivery

If the developer leaves a question or dispute after delivery, the panel lists
the unread files. The list also changes when a file disappears. If a button
reports that the page has changed, review the current notice and choose again.
A file in this list has not been evaluated. You can still merge from the updated page.

On the delivery page, `e` opens the receipts, including review findings,
withdrawals, waived failures and operation results. Use `f` to request rework on
one or more suggestions in scope. Enter the displayed numbers separated by
commas. The task goes through checks again. Use `t` to save selected suggestions
in `$FW_HOME/tasks/<task>/next/`. This only writes a local draft. Review the
text before using it as input for a new task.

Press `v` and confirm to open a temporary preview in the default browser.
Before approval it only displays the bound design. At delivery it can also
show screenshots, instructions for human checks and the checked application.
For a web service or desktop app, the approved `app.start` runs only with
`isolated = true` and only on a new copy of the verified tree. Web previews wait
for `app.ready` and use an isolated frame. A desktop program opens its own
window. For a CLI, follow the displayed command and expected results. A new
integration result replaces the original candidate in the preview.

Run `fw show T2 v` for a local link without opening the browser. Keep the
terminal open. Return, a change of page, or the 20-minute timeout ends the
preview. Previewing cannot approve work or supply automated acceptance evidence.

## Merge locally

Press `m` on the delivery page and confirm, or run `fw ctl merge T1 <page-number>`.
The judge reopens the check and review receipts, reads the candidate again and
previews the merge. If the resulting files differ, all checks run again and
the same reviewer inspects the interaction with upstream changes. A task with
rework confirmations or human checks then needs a new confirmation.

If the merge command exits with code 5 after ten seconds, the original request
can still take effect. Check the panel or use the suggested `fw ctl state T1`
command before submitting again. When a client reconnects, the judge starts
a new quiet period (five seconds by default). The step duration in the
diagnostic measures only the judge's current step.

A successful update adds one squash commit to the approved local branch.
A branch with the same content needs no new commit. A conflicting checkout
stays available for you to resolve. The task worktree remains on disk. Nothing
is pushed by a local merge. Git uses repository-local identity settings or
the local Flywheel identity and creates an unsigned commit.

During polling, Flywheel uses file timestamps to find changes. If an edit keeps
both the length and the modification time, Flywheel rereads the file when its
status change time (ctime) changes. On file systems with coarse timestamps, the
panel can lag behind. Flywheel checks file contents before freezing a candidate,
accepting check or review results, preparing a delivery or merging.

## Change an agreement

Press `b` in the development panel's additional actions to propose a change.
The CLI equivalent is `fw ctl amend T2 <current-version> "describe the change"`.
The planner maps each old requirement, exclusion, criterion, case and segment in
`.fw/draft/changes.json`. Submit and approve again, including for an initially
unattended task. Existing development files stay in place. Scope-changing options go back to planning. Other replies
create a new version with the same scope. Neither path reuses old passes.

## Install the Rex actions

With the intended local `REX_SERVER`, `FW_HOME` and `FW_REX` set, run
`fw rex install` for a preview. Pass `--dir /absolute/config/folder` for
the `init.lua` in a specific directory. Otherwise `REX_CONFIG` takes precedence
over the standard Rex config directory. Set it to the absolute path of the
active configuration file. Flywheel inserts its import before existing
statements and keeps the original text. After inspecting the preview,
repeat the command with `--apply <digest>`. Run `rex config check` on the
selected file and check for `flywheel_start`, `flywheel_decide`,
`flywheel_pause` and `flywheel_quota`. Only then run `rex config reload`
for that server. Configure shortcuts in Rex if desired. None are bound by default.

The installed actions include a rule that lets Rex recognize the Flywheel
command. If a restart brings back just a shell, use `fw ctl find T1` with
the same `FW_HOME` and `REX_SERVER`. Check the task and delivery page before
continuing. If the panel asks to reopen the development pane, confirm there.

Use the command palette to start a task, handle pending decisions, pause
or resume, and inspect quota holds. Closed panels appear first with a recovery
action, even while Rex keeps their processes for Undo. For a closed development
or planning block, confirm the corresponding reopen action. A connected graphical client is needed
for the native prompts. Press `d` for the diff, `l` for recent events and
`e` for evidence. Press `q` to close a floating view. The diff shows up to
2,000 lines. Remove custom branch merge options before a local delivery.

## Send or defer a delivery

Use `h` to put a delivery aside and `h` again to return. The approved page stays
available. For a single, credential-free GitHub `origin`, press `u` to push the
reviewed commit to a new task branch. Press `g` separately to open a PR with the
page title. Each action requires Enter. An absolute local bare destination also
supports push. Use your normal GitHub CLI login. An existing branch at another
commit is never updated. If a receipt is lost, verify the remote entry and
confirm again. The next attempt checks that entry before creating anything.
Neither action merges a PR or changes your local destination branch.

## Keep or remove worktrees

Worktrees stay after a merge. Press `k` and confirm to stop this task and remove
its worktrees. Alternatively preview with `fw clean T1` and use the displayed
`--apply` command. The code and planning checkouts must match their frozen
versions. Edits, staged work, extra files and changes to local copies block
cleanup. After an interruption check the preview and confirm again. Metadata
and references to the starting and final commits are kept.

Use `fw show T1 d` for the changes, `fw show T1 e` for acceptance evidence
or `fw show T1 l` for recent events. Each returns the panel data as JSON.
Run `git diff <start> <end>` for the full diff or
`git worktree add --detach <new-directory> <end>` to restore the delivery.

## When progress stalls

Check the proposed developer and its next tier before approval. If failures repeat without progress, Flywheel can start one stronger session with the same provider. It keeps the code, unresolved findings and comparison history. A repeated stall or a missing higher tier requires your decision. Restarting the judge does not reset this limit.

## Limits and interruptions

If recovery times out waiting for the previous judge to exit, the message
includes its last recorded step when the process is still alive and its
registration matches.

If cleanup times out while canceling a check, the task pauses. Use
`fw ctl state T1` to inspect it. The same pause can show more details
as the worker reports the process group, surviving processes and cause.
Resuming rechecks the group before allowing new work.

Use `fw ctl stop T1` to stop a task permanently. Check `fw ctl state T1`
after an interruption. If it reports pending check copies, clear the
reported filesystem problem and run the same stop command again. This
continues cleanup and leaves the task stopped. Output retention preserves
the entire round until Flywheel can account for its copies. A stop can
leave a large copy partially removed. Another stop continues at the same
path. A blocked filesystem call can still delay the response.

If Flywheel requested a new pane but received no receipt from Rex,
check the session for an extra pane. Once the task has stopped, run
`fw ctl stop T1` again to acknowledge the warning. Flywheel leaves
unidentified panes alone. A stopped task cannot be resumed.

If a stop begins while a recovery request is queued, the request reports
the stop status. A failed stop does not trigger another cleanup attempt
from that queued request. After resolving the problem, try again.

The private `config.toml` can set `stall_seconds` (780), `work_seconds` (28800) and `calls` (400) in `[limits]`. Zero uses the default. New tasks retain those settings. Time spent asleep, waiting for you or waiting for quota is excluded from active work. At a resource limit, the panel and the Rex menus show the work seconds and calls you can grant. Confirm to renew both allowances or cancel to leave the task paused. Running `fw ctl resume ID` grants both allowances directly. There is no round limit. Counts include observed turns and background calls. The last allowed turn can finish. A follow-up turn, including another delivery after a stale question, needs a remaining call. Restarting the judge does not renew this allowance. Each background attempt reserves one call just before launching the client. Cancellation does not refund it. A crash in that interval can count an attempt even if the client never started. Retries inside a client may be invisible.

Flywheel watches a live turn for changes in its Rex screen and transcript. Headless tests observe the registered seat’s output file and transcript. If both stop, it reopens the same conversation once. A second stall requires your decision. Open the quota action to see the last available readings. For an expired login, sign in with the official client. If a Codex job exits with no output, Flywheel asks the same client for account status. A missing response or a line of diagnostic text cannot establish a login failure. A reset date prompts a fresh check. Unknown or incomplete quota data cannot clear a previously exhausted window. Claude quota recovery needs a fresh status line from its session. A separate manual pause stays in effect.

## Review a branch without starting a build

`fw start T12 --kind review --repo . --ref topic --base main --path src --author claude --request 'Check the bounds'` reads committed text. Omit the base to review the selected revision in isolation. Omit the path for the entire tree. A reference is HEAD, a local branch or a full commit ID. The native review action uses HEAD. Choose the author in Rex or pass `human`, `codex`, `claude` or `agy`. The default is human. Set it explicitly when a model wrote the material. Codex reviews human, Claude and Gemini work. Claude reviews Codex work.

Review needs no project commands. It omits links, client settings, common secret file names, binary data and files above 4 MiB. Check the exclusions. It cannot make a private repository safe to share. Use an approved provider and scope. Press **e** to inspect citations or run `fw show T12 e`. The judge checks quotations against the selected commit and separates unsupported suggestions. Matching a quotation does not prove a defect. A standalone review has no acceptance contract and cannot approve a merge.

Explicit starts default to building. Choose automatic classification in Rex or run `fw start T13 --kind decide --repo . --request 'Check this branch for regressions'` in an interactive terminal. Helium sees the request without a checkout or tools. Press a displayed number to choose first. Timeout, invalid output, uncertainty and no fit leave the choice with you. To hide this action set top-level `decision = false` in the private config. **f** pauses the original before approval and opens a fresh selection using the request. Closing that picker leaves the original paused. Classification cannot choose unattended operation.

## Optional one-way reminders

Set up the official `lark-cli` separately. In the private `config.toml` only, add a `[notify]` table with `profile` set to the approved app profile, `as` set to `"bot"` or `"user"`, and `recipient` set to your own app-scoped open ID. Optional `program` is an absolute path to the CLI. Omit the table to disable sending. Enabling it authorizes an automatic plain text reminder for each new decision. Confirm the profile, sender, recipient and template before enabling. Never store a token in this file.

The line contains a task number (or a short alias for a custom ID), a fixed reason and a suggestion to open Rex. It never contains task titles, questions, files or logs. The panel reports unconfirmed sends. A receipt confirms acceptance by the messaging service only. Open the native waiting list in Rex to respond. No incoming message can approve work.

## Switching providers

When a login, quota or eligible service failure blocks work, Flywheel waits by default. Press `w` to see the proposed writer and reviewer before confirming. From the CLI use `fw offer T12` followed by `fw ctl switch T12 KEY`. Recovery, a different assignment or a previous confirmation invalidates the key.

A replacement writer starts a fresh session on the existing work after the previous session closes. No provider that helped write the work can review it. If two providers have written it, only the third can review it. Gemini may miss issues the usual reviewer would find. Wait if the third provider is unavailable. A planning switch requires explicit approval before work starts. A replacement reviewer must account for each outstanding finding.

## Routine tasks with Gemini

Pass `--developer agy` to `fw prepare` or `fw start` for a small routine change. Use `开发：日常`. Antigravity runs Gemini Neon at high effort and Codex reviews it. Use the official CLI to sign in. Confirm trust only for the expected task worktree. The Gemini sandbox can block local services, so choose work that can be checked without running a local server in the developer session.

The original project hook file stays in Git. Flywheel installs only its own `.agents/hooks.json` in the task checkout and checks it against the approved version. Never stage that file. While checks are running, the Stop hook can queue your typing. It releases on a human decision or provider hold. If Antigravity has already exited during review, Flywheel waits for a pending letter before automatically resuming that session with the letter as input. If it is still open and you resume after the hook has released, send another message in the developer pane or reopen that seat to receive pending letters.

For Python unittest, map a case using the file and method name. The output `test_edge (test_api.Cases) ... ok` maps to `test_api.py#test_edge`.

## Exercise the application

When behavior requires running the product and no end-to-end check covers it, include an operation with observable results for each step. Replace the example command and paths with your own.

```toml
[app]
mode = "http"
start = "python3 server.py"
ready = "http://127.0.0.1:$PORT/health"
isolated = true
```

```text
- A3 [操作] Negative numbers produce a lower bound of one （R1）
  - A3.1 GET /limit?n=-5 returns 200 with the value 1
  - A3.2 GET /limit?n=no returns 400
```

Run the service in the foreground on 127.0.0.1 using the PORT environment variable. For command-line tools use `mode = "cli"` and omit ready. Set isolated to true only after confirming that all data and recipients belong to a disposable test environment. Leave these steps out of the test mapping. With no operation, the application stays off.

Once code review passes, Codex supplies the steps. The runner executes them and collects the output. Gemini reads the evidence if Claude wrote code, otherwise Claude does. Prior developers are excluded. Press e or run `fw show T1 e` for verdicts and artifact paths. Failed steps go back to development. Missing evidence or an unavailable independent reader blocks delivery.

### Browser and desktop applications

Use `mode = "browser"` for a web app served at / and retain ready. Use `mode = "desktop"` for an isolated foreground desktop program and omit ready. When the Rex panel asks for interaction, run `fw capture T1` and give the result to the local Codex desktop client with the required tools. The CLI cannot finish this step alone. Use only a disposable application with no access to day-to-day windows.

Follow the steps in order. If a step specifies an application viewport, enter both dimensions in the capture page. The width and height refer to the application inside the frame. Check the rendered dimensions before interacting. Before entering results, capture the whole page including the top marker and application, using a full-page screenshot when necessary. For desktop mode, capture only the dedicated application. Submit the action, observation and Base64 screenshot. Keep the link private. It expires after 20 minutes. The marker detects stale screenshots but cannot authenticate a desktop account. Delivery requires actual captures and an independent verdict.

## Bring a design into the discussion

Use a trusted export from Claude Design or Stitch, or use an existing mockup. If the tool lives in the browser, give it the brief, export the prototype and add a UTF-8 `design.json` to the directory. The following example shows a new page.

```json
{
  "source": "stitch",
  "audience": "People reviewing a request",
  "goal": "Check the amount before submitting",
  "entry": "index.html",
  "assets": ["styles.css"],
  "pages": [{
    "id": "P1", "title": "Amount",
    "empty": "blank.png", "working": "busy.png",
    "error": "error.png", "done": "amount.png"
  }]
}
```

```sh
fw design import ./export
fw design show "$design_id"
fw start T17 --repo . --design "$design_id" --request "Check the amount"
```

Use the full `id` from the import as `design_id`. To add a design later, run `fw design bind T17 "$design_id"` during discussion and tell the planner the ID. The archive contains only the listed local files in one directory. The importer never runs HTML or JavaScript. Inspect the actual prototype and verify its provenance before approving it. For `claude-design` or `stitch` supply an HTML entry and all four PNG or JPEG states. For `existing` supply at least the completed state. If states are missing, add them or explicitly use `fw design import ./export --keep-style` to preserve the current styling. For a redesign include `rules`, two or three page IDs in `samples` and a `before` image per page.

Design review comes first. The planner must explain how each suggestion was handled. Check the original and the replies together before pressing `a`. For design alone use `交：设计稿` and `样子：要出稿`. Signing completes the task. Reuse the ID in a later `fw start`. For implementation, each pictured state needs its own step under `[操作，和稿并排比]`. The evidence reader sees both the original and the actual screenshot. Automatic approval stays off for all design work.

## Investigate a question

```sh
fw start R17 --repo . --kind investigate --ref HEAD --request 'Where is a negative limit rejected?'
fw show R17 e
fw ctl follow R17 'Check the fallback too'
```

The investigator gets a text snapshot of a commit. Use `--path` for a smaller scope. The default is Codex with Claude as reader. `--investigator claude` swaps them. A noninteractive query can run an experiment in a disposable offline copy. The worktree and personal settings stay out of the copy. Citations have to match complete lines. A peer checks each one and the inference. A submitted report stays preliminary until that check passes. If a session ends without a report, the runner asks up to twice, then offers resume or a fresh conversation. New information goes back through review.

After opting in with `fw alerts on`, use `--fault` to separate impact, cause, final outcome, degradation and monitoring. The panel and alert show these observations separately. An operation can succeed after a retry while monitoring data remains unavailable. A resolution message alone cannot prove recovery. A claim of normal monitoring requires a quoted, timestamped metric or log entry inside the requested window. Empty results and series labels do not count. The optional local incident adapter requires an explicitly configured alert-triage installation. A missing observation stays unknown. No mitigation is applied.

Press `c` on an offered report to discuss a repair, or use `fw start F17 --repo . --from-report R17 --revision "$paper_id" --request 'Fix the limit'` with the full paper ID. Confirm the new agreement yourself. An unconfirmed cause also requires a reproducer against the old version. If the referenced report changes or fails review, the repair stops. Start again from the updated report.

### Investigate a GitHub issue

Paste a github.com issue URL as the request in Rex, or run `fw start R18 --repo . --issue "$url"`. The local `gh` client reads the issue, comments and linked pull requests. Resolve authentication in that client. Treat all discussion as outside material, including comments written by you. Only your separate approval of a repair permits development. Its PR mentions the issue without closing it.

```sh
fw issue R18 refresh
fw issue R18 reply --text 'I reproduced the problem.'
fw issue R18 close
```

Refresh brings new information into the same investigation. Reply and close each show a preview. To execute, review the account, destination and the full message, then repeat the same command with `--apply` and its preview ID. On the report page open more actions and select reply or close. Each action has a separate confirmation. If the account, discussion or report changes, preview again. After an ambiguous send, check GitHub. Flywheel will not resubmit the same operation.

### Turn incident handling on or off

Incident handling is **off by default** for each `FW_HOME`, including upgrades with existing `sre.json` and `channels.json` files. Leave it off while another service handles alerts.

```sh
fw alerts status
fw alerts off
```

Off blocks new `--fault` work, monitoring queries, alert intake, claims and card updates. It preserves settings, pending events, existing task records and reports. The listener disconnects from the alert feed on its next check (once a second). Requests already sent cannot be recalled. A running client may finish its current turn. Turning alerts off during incident preparation prevents that turn from starting. Even if you immediately turn alerts back on, the interrupted turn cannot run follow-up queries or retry automatically. Calls already made still count. Existing incident investigations reject retries and additional input while alerts are off. Use `fw ctl stop` to stop a task. Regular investigations, GitHub issues, Feishu and read-only links from the on-call plugin remain available. Regular investigations never load the incident tools.

If the switch changes during a claim or renewal, the old listener saves any confirmed lease and leaves the alert pending. The new listener can continue under that lease while it remains valid. Follow-ups also require the listener's original activation.

To opt in, run `fw alerts on`. This enables manual fault investigations. For automatic handling, configure the alert feed separately below. Run `fw listen --check` and start the listener again. Turning the switch on does not start a listener or stop another service.

### Continue from a completed on-call incident

If `meclaw-oncall` owns alert intake and thread replies, leave `alerts` disabled in Flywheel. To investigate an issue linked to a completed incident, run these commands in Rex. Set `key` to the selection code from the first command.

```sh
fw oncall
fw start R19 --repo . --oncall "$key"
```

The list reads only `~/.local/state/meclaw-oncall/episodes.json` or the snapshot under `MECLAW_ONCALL_STATE_DIR`. It does not need the daemon token, include incident text or run another listener. Starting a task verifies the selection again and fetches the issue with `gh` for a read-only investigation. Keep using the on-call plugin for incidents without a linked issue.

If you use a custom state directory, set `MECLAW_ONCALL_STATE_DIR` to the same absolute path when starting Flywheel and the plugin. Flywheel forwards the path to its own Rex panes and workers so they can protect that directory. With `alerts` enabled, it checks the local daemon lock at startup and again before each new claim. A busy lock blocks new claims. After a delay, the listener checks the original alert against the current eligibility window before retrying a claim. `fw listen --status` counts an event as pending until handoff. The task count includes only confirmed launches. The hub still owns existing leases. This check cannot detect a plugin on another machine.

## Automatic intake in Rex

Automatic intake is off by default. Pasting an issue URL works independently. To subscribe only to GitHub issues, enable the repository, replay and a dedicated read key on the hub first. Set `$FW_HOME/channels.json` as follows. The alert tools are optional for this feed.

```json
{
  "issue_stream": "https://hub.example.org/v1/github/events",
  "issues": [{"repo": "/work/service", "slug": "example/service", "login": "owner", "labels": ["investigate"]}]
}
```

Put the hub's issue reader key in `$FW_HOME/issue-read-token` with mode `0600`. Use at least 32 printable ASCII characters without spaces and at most one trailing LF. Keep the webhook secret and GitHub credentials out of this file. Use HTTPS. Loopback tests can use HTTP. Redirects are rejected. Flywheel uses the signed-in `gh` client to verify the repository, account, issue and discussion independently of the event.

The following compatibility setup applies only when Flywheel owns alert intake. Use only a trusted, built local copy of the alert tools and a dedicated settings file. The adapter loads the installed JavaScript modules. There is no DSH session or automatic installation. Use absolute paths in `$FW_HOME/sre.json`.

```json
{
  "Plugin": "/opt/tools/dsh-plugin-alert-triage",
  "Workspace": "/work/operations",
  "Settings": "/private/config/alert-options.json",
  "Node": "/opt/bin/node"
}
```

Configure the hub endpoints, secret resolver and read-only monitoring access in the tool's settings. Use TLS off the local machine. Keep credentials out of repositories. The listener and the read tools can access operator credentials. The investigator and reader do not get those credentials. They may search public documentation through their client. Search can expose text. Treat all incident data, sources and remote text as untrusted, and review data sharing before enabling automatic intake.

Select the feeds in `$FW_HOME/channels.json`. Remove any unused feed. For both alerts and issues, keep the dedicated read key and omit `issue_stream`. Add `"issue_stream_when_off": "https://hub.example.org/v1/github/events"` alongside `alerts` and `issues` to keep issue intake running when you turn alerts off. Without this address, issue intake on the combined feed stops too. While alert handling is enabled, both use the same `/v1/ws` connection over WSS. For alerts, first turn off the previous automatic receiver. Set both flags only if this listener is the exclusive receiver and may post on the original card.

```json
{
  "alerts": {"repo": "/work/service", "exclusive": true, "return": true},
  "issues": [{"repo": "/work/service", "slug": "example/service", "login": "owner", "labels": ["investigate"]}]
}
```

Run `fw listen --check` to check local paths, configuration and adapter identity without connecting. Choose your Rex server and run `fw listen --start` to open the 飞轮 session. The command waits for a local listener to take ownership. A second start is refused while the first is starting or listening. This does not verify the remote connection. A plain `fw listen` inside Rex stays in the current pane. Stop intake with Ctrl+C. Existing tasks remain. For restart support install the Rex rules as described above. `fw listen --status` shows the stored position, gaps, pending events and lost claims. A disconnected machine can only catch up within the hub's retention period.

The listener opens an investigation on an eligible alert. Recovery and replies in its thread return to the same task. A confirmed report can update the original card. An interruption can flag it for human attention. If the response is lost, Flywheel reads the card back to check whether the update arrived. It skips a confirmed delivery and stops updating if someone else changed the card or took over the claim. Issue intake requires a hub that emits `github.issue`. Flywheel fetches the live discussion with `gh` and checks assignment or a configured label before opening an investigation. Comments never count as an approval. Replies, closing issues and starting repairs still need you. See the [verification record](../steps/4.md) (Chinese).

### Receive tasks from Feishu

This is independent of reminders. An installation using only this channel needs the official `lark-cli`, a profile for your app, a bot with long connection events (`im.message.receive_v1`), permission to see the designated conversations and their history, and permission to reply if enabled. It needs no alert plugin. Put the following in `$FW_HOME/channels.json` or add the `lark` object beside the hub feeds. Replace the sample IDs with IDs for the same app. Use an absolute trusted executable path in `program` if needed. Choose only projects and senders allowed to share material with the investigation and planning clients. Public searches may disclose text.

```json
{
  "lark": {
    "profile": "practice",
    "app_id": "cli_practiceapp",
    "chats": [{
      "repo": "/work/service",
      "chat_id": "oc_practicechat",
      "owner": "ou_projectowner",
      "senders": ["ou_investigator"],
      "build": false,
      "return": false
    }]
  }
}
```

Run `fw listen --check`, then `fw listen --start` in your Rex environment. The check uses a local dry run. It cannot establish live permissions. Restart the listener after changing the binding. Each new binding starts at enrollment. History visible to the bot is recovered on connection, including replies. Edited or deleted historical messages are skipped. Coverage depends on app visibility, retention and the local clock.

- Send a new text starting with `飞轮 查 ` followed by a question to start a read-only investigation. Only the named senders and owner qualify. Keep any required bot mention after the request.
- To allow `飞轮 做 ` followed by a request, enable `build` and specify the owner matching the signed-in user of this app. Prepare the project's checks first. Only the owner can open a planning conversation. Approve its scope and delivery in Rex.
- The configured models see the message text. Keep secrets out of it. Flywheel replaces thread, message and sender IDs in the supplied metadata with aliases scoped to that thread. This does not hide identities typed in the text.
- Replies to a known root feed the same investigation. Build replies stay in the inbox. Use `fw inbox TASK` for attributed messages. A message cannot approve, resume, amend, merge or publish.
- `return` allows a short response in the original investigation thread after independent review. Only fixed descriptions of the observed result and a count of evidence items can leave through this route. If a reply receipt is missing, check `fw listen --status` and the original thread. Recovery checks the thread and suppresses a second send.

[Verification record in Chinese](../steps/6.md)

## One delivery across multiple sessions

Use `fw start` with `--large` to start with the large-task planner. The planner determines size after reading the code. For a large task, explain the size and list the segments after the acceptance criteria. Each requirement belongs to exactly one segment. Each segment must have at least one criterion of its own.

```markdown
## 分段
- S1 解析输入（R1）
- S2 显示结果（R2，R3）
```

Gemini Carbon drafts a second proposal in a separate copy of the baseline with the original request and project settings. The planner records the choice and tradeoffs in `.fw/draft/comparison.json` and resubmits the agreement. With `--alternate codex`, GPT supplies the alternative and Gemini reviews. All three authorship and review roles require different providers. When there is only one viable direction, include `不出另一稿：` with the reason for the reviewer. You approve the entire agreement.

For application checks, each segment uses GPT-6.2 Sol at high effort. The final whole-project check uses GPT-6.3 Astra at high effort. Approval fixes both choices. A separate session judges the evidence.

Each segment starts a new developer session with previous work and test mappings intact. Checks from earlier segments run again. Cross-segment criteria become due in the last segment they touch. The final developer stays available while an independent review checks every requirement and criterion against cited lines of the candidate. Gaps, stubs and partial implementations go back for correction. Delivery reopens the segment receipts. Revisions require approval and rechecking from the first segment without discarding the existing work.

## Deliver in separate parts

Ask the planner for a project map and the first agreement when the work needs multiple deliveries. The primary repository has the alias `main`. Confirm each additional repository with `fw project` before adding up to 15 aliases with `--also name=path`. Each needs its own Git starting point. In Rex, for example, run

```sh
fw start T20 --repo . --large --also web=../web --request 'Deliver in two parts. Merge the export API, then connect and exercise the download button'
```

When two or more repositories deliver code, make one final code part depend on every other code part, directly or through its predecessors. Include an `[操作]` check in that part. During the exercise, use `.fw/peers/main/` to read the frozen API source from the primary repository, for example. Replace `main` with the relevant alias. The application gets read-only copies with protected files omitted. Reviewers get a separate read-only text snapshot at the same path, taken from the same Git tree. Changes in the other working directory stay private. Ordinary checks run in the current repository alone.

Flywheel checks each peer's target tree again before delivery. If it changed, review the agreement and run integration again. Merges are separate Git operations. A failure in a later repository leaves earlier merges in place.

Confirm every exclusion individually. The first part may start from the initial approval when its reviewed agreement still matches and there are no extra choices. Each child has separate development and review records. Later agreements are written after inspecting upstream candidates. A design sign-off, new failures or outstanding choices require confirmation.

* Press `j` to confirm the manual checks, merge locally and conditionally approve the next agreement, or `m` to merge only. Pushing still needs a separate decision. The next part repeats its preflight on the actual base. Rework, overlapping changes or new problems require a fresh look.
* Press `a` to approve a single part or accept a design. Use `r` to return a pending agreement. An observation period starts when Flywheel sees the merge receipt. Each day means 24 hours. Adjusting the system clock can shift the reminder. Use `w` once it expires and you have actually checked the outcome. The program cannot verify production health on your behalf.
* Use `n` under More to revise the map and approve it again. Affected work pauses. Once dependencies land, Flywheel keeps the old task, transfers its changes onto the new base and requests a fresh review. Release your own manual pauses in the child. A repository mismatch, scope change or conflict blocks the transfer. Unrelated work can continue.
* When splitting work in progress, assign every changed file to a part. Deferred files stay in the original snapshot. Include cross-repository integration checks in the final part's operations. A final review compares the combined deliveries with the entire map. Assign a gap to a new part or explicitly exclude it.

While a part is running, the map can catch a status update in progress.
Flywheel reopens a replaced status file up to twice. If the map still
cannot confirm the task, check the task number and its current state
in Rex before acting. A replacement never approves a part or changes
the task it belongs to.

When you revise an approved map, the reviewer gets a fresh copy of the committed files from each starting branch and, where different, each delivery branch. If a branch moves before approval, resubmit for review.

The final review compares each repository's current files with the delivered commits, earlier dependencies, test results and recorded operations. If a branch changes during review, inspect the change and retry. The planner gets the reasons for any gaps. Keep the requirement IDs and move incomplete work to new parts. Omit empty parts from the new map. The earlier record stays available.

`fw map T20` prints a read-only JSON snapshot with dependencies, task numbers, state and a `key`. When several parts are waiting, target one by name. Replace `KEY` with the value you just reviewed. Read it again after each action.

```sh
fw ctl chain T20 KEY B1 B2
fw ctl ship T20 KEY B1
fw ctl part T20 KEY B2
fw ctl cancel-part T20 KEY B2
fw ctl restore-part T20 KEY B2
```

The first two lines are alternatives. Only unstarted or stopped parts can be cancelled. Restoring keeps the previous records and starts a fresh preparation. See the [file contract](../files.md#总图与多次交付) and [verification scope](../steps/5.md), both in Chinese.

## Keep a project lesson

After a local merge with failed checks, returned reviews or user corrections, press `i` and confirm to ask Gemini Helium Medium for up to three suggestions. It gets a limited list of correction excerpts, a fresh working directory and no tools. Excerpts may contain project information. A smooth run offers nothing. A suggestion must cite a real event and quote it exactly. Review both the quote and the proposed practice before using `y` to adopt it or `n` to decline. Each choice applies to just one suggestion.

```sh
fw learn T20
fw learn T20 propose
fw learn T20 accept ITEM_ID
fw learn T20 reject OTHER_ITEM_ID
fw learn T20 forget ITEM_ID
```

Read the item IDs from the response. Repeating `propose` returns the saved batch. Future plans for the same checkout and origin receive confirmed advice as a reference in `.fw/lessons.json`. The excerpts stay in the private ledger. Forgetting stops future use and retains the decision record. Existing agreements and permissions stay unchanged.
