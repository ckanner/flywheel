# 文件和命令

进程之间只用文件传话。这里写的是约定：`fw` 照它读写，测试也只看它。

## 环境变量

| 名字 | 意思 |
|---|---|
| `FW_HOME` | 数据放哪，默认 `~/.flywheel/rex` |
| `REX_SERVER` | 连哪个 Rex 服务。**现在一律要写明**，没设就报错退出，绝不自己去找正在用的那个。正式装上以后从哪拿，接插件那一步再定 |
| `FW_REX` | `rex` 程序在哪，默认先找 PATH，再找 Rex.app 里带的那个 |
| `FW_HOST` | 写 `none`：不要 Rex，程序直接在后台跑。这时不用设 `REX_SERVER` |

开一件事的时候，用的哪个服务、哪个数据目录，记进这件事的 `host.json`。以后都照它来；环境里又写了一个不一样的，报错退出。
起窗格时用 `--env` 把 `FW_HOME`、`REX_SERVER`、`FW_HOST` 带进去，Rex 重启后还在。

## 命令

| 命令 | 做什么 |
|---|---|
| `fw run T1` | 裁判，也画飞轮那一格。分父子两层 |
| `fw seat T1 <dev 或 plan> <启动编号>` | 登记自己，清环境，再变成客户端。`plan` 的启动编号从 1 起，另算 |
| `fw job …` | 登记自己，等裁判放行，自己留着当组长；另起一个在组外的 `fw job … worker`，由它把真正的命令起在组里：裁判没了、命令完了，都由它把整组收干净，收到组里没人为止。它也被杀了，登记还在，下次起来时接着收。开机之前的登记只删，不杀（那个组号可能已经是别人的）。参数由飞轮自己定 |
| `fw hook <claude 或 codex> <start、stop、session 或 wait>` | 三家的钩子叫它，标准输入是那一家给的 JSON。裁判不在、又不该拉它起来（你关了飞轮那一格），投下信就走，不等 |
| `fw guard T1 <dev 或 plan>` | 飞轮自己起的：在客户端那一组的外面守着，客户端一退，把它起的后台进程一起收掉，收到组里没人为止 |
| `fw ctl …` | 你的动作，见下表 |

`fw ctl` 的动作。除了 `open`、`find`、`state`，都是往收件夹投一封信，投之前看一眼锁，裁判不在就先把它拉起来：

| 动作 | 意思 |
|---|---|
| `open T1 <规格文件>` | 开一件事：建会话，开好窗格，起 `fw run`。已经有了就报错 |
| `find T1` | 找回飞轮那一格。旧的还藏着没退，先让它收尾退出，再开新的 |
| `pause T1`、`resume T1` | 暂停、继续 |
| `answer T1 <题号> <选项或一句话>` | 答开发问的题 |
| `decide T1 <题号> <keep、fresh、dev 或 review> [一句话]` | 卡住了（keep 接着来、fresh 换新会话）或各执一词（听 dev、听 review），你来定 |
| `ack T1 <页号> <返工号>` | 这条返工，对着这一页这一份点头 |
| `rework T1 <页号> <要改什么>` | 要返工 |
| `merge T1 <页号>` | 合并。这一步只是记成“已交付”，不碰 git 分支 |
| `contract T1 <新版号> <改了什么> [--drop 意见3,意见5]` | 你批准了新的一版约定。新版号必须正好是现在的加一 |
| `quota T1 <out 或 back>` | 额度用完了、恢复了 |
| `reopen T1 <dev 或 plan>` | 你关掉的那一格，重新开 |
| `stop T1` | 停掉这件事：收掉检查、客户端、裁判。文件留着 |
| `state T1` | 打印现状（下面的 `state.json`），只读，裁判不在也能用 |

投信的动作等裁判回话，最多等十秒。退出码：0 收下了；4 没收下（过期的题、旧交付页、没点完头、版本号不对……），原因写在标准错误；5 十秒没等到，信还在收件夹里，裁判起来后会处理。1 是别的错。

## 一件事的规格

`fw ctl open` 读它，抄一份到 `tasks/T1/spec.json`：

```json
{
  "name": "导出账单",
  "tree": "/绝对路径/工作树",
  "segments": 1,
  "dev":  {"door": "claude", "command": ["claude"]},
  "plan": {"door": "claude", "command": ["claude"]},
  "check": ["sh", "check.sh"],
  "review": ["sh", "review.sh"],
  "verify": ["sh", "verify.sh"],
  "appeal": ["sh", "appeal.sh"],
  "ms": {"poll": 1000, "grace": 60000, "lost": 60000, "hook": 10000}
}
```

- `segments` 是 1 就是不分段：过了直接交付，`gate.New(0)`。2 以上，每段查一次，最后整体再查一次，`gate.New(几段)`。
- `plan` 可以没有。有，就开在“聊”那个标签里；开发开在“做”，飞轮那一格在它右边。
- `door` 是哪一种敲门：`claude` 挂着等、被叫醒；`codex` 自己排队。
- `ms`：多久看一眼；Esc 以后、或者停下来的钩子没来，等多久算停了；闲着多久还没动静算没送到；一轮开始的钩子最多等裁判多久。没写用上面的数。

## 客户端怎么起

在工作树里起。环境清成白名单（`HOME PATH TERM LANG USER SHELL TMPDIR` 和 `FW_` 开头的），`REX_*`、`OSC7577_TOKEN` 一律不带。

| | claude 这一种 | codex 这一种 |
|---|---|---|
| 新开 | `<command> --session-id <编号> --settings <文件> [开场的话]` | `<command> [开场的话]`，钩子在 `$CODEX_HOME/hooks.json` |
| 接着原对话 | `<command> --resume <编号> --settings <文件> [话]` | `<command> resume <编号> [话]` |
| 敲门 | 叫醒最新的那个 `fw hook claude wait`：它把敲门的话写到标准错误，以 2 退出 | `<command> queue --thread <编号> --message <话>`，环境里同样带 `CODEX_HOME` |

要送信而客户端没开着，敲门的话就当开场的话。没有信要送，开起来时不带话。

两家的钩子设置是同一种写法：`{"hooks": {"事件": [{"hooks": [{"type": "command", "command": "…", "asyncRewake": true, "timeout": 604800}]}]}}`。挂着等的那个（`asyncRewake`）只有 claude 用，会话开始和每一轮开始各挂一个。

钩子从标准输入收到的 JSON：

| 事件 | 字段 |
|---|---|
| `SessionStart` | `session_id`、`transcript_path` |
| `UserPromptSubmit` | 再加 `prompt`（原文），和这一轮的编号：claude 叫 `prompt_id`，codex 叫 `turn_id` |
| `Stop` | 这一轮的编号 |
| `StopFailure` | 这一轮的编号，`error`：额度用完是 `quota`，别的是别的 |

`UserPromptSubmit` 的命令退出之前，客户端不会开始这一轮。

对话记录（`transcript_path`）先用最简单的一种，一行一个 JSON：`{"type":"start","turn":"…","prompt":"…"}`、`{"type":"end","turn":"…","how":"done" 或 "interrupted"}`。真客户端的格式下一步再接。

## 会话那一头：工作树里的 `.fw/`

不进版本库，不算代码：飞轮在里面放一个 `.gitignore`，写着 `*`，不动仓库自己的设置。已经有一个、写的又不一样，飞轮不改它，停下来请你看。

**信箱只归一件事。** `.fw/mailbox.json` 和这件事数据目录里的 `mailbox.json` 写着同一个编号。新开一件事时，信箱没人认领、也没有客户端还在用，就把上一件事留下的信、回执、问题、申诉挪到 `archive-<编号>-…`，再认领；别的事还在用，停下来说。停掉这件事、收完客户端以后才放手。

**`.fw/inbox/7.md`**，一封信一个文件，编号不重用：

```
# 第 7 封信
状态：有效
约定：第 2 版

要办的：
- fix 意见3：导出时少了表头
- ruled 意见5：日期格式不对（用户定了听评审的，不能再申诉）

办完以后写 .fw/done/7.json：{"letter": 7, "how": "changed 或 explained", "note": "一句话"}。
.fw/done/7.json 已经在了，就是办过了，什么都不用做。
```

“状态”只有三种：`有效`、`作废`、`已办`。作废和已办的，没有“要办的”。每件事一行，`- <种类> <编号>：<说明>`，种类是 `start fix ruled answer contract word rework`。

敲门只有一句话：`[飞轮 T1-7-k3f9] 有信，看 .fw/inbox/7.md，照现在写的做`。最后一段是这一次敲门的暗号。

| 会话写的 | 内容 |
|---|---|
| `.fw/done/7.json` | 见上面 |
| `.fw/question.json` | `{"id": "自己起的、不重复的编号", "contract": 2, "question": "…", "why": "…", "options": [{"key": "1", "text": "…", "effect": "…", "kind": "choice、contract 或 hold"}], "recommend": "1"}`。`hold` 是先停下 |
| `.fw/dispute.json` | `{"id": "同上", "contract": 2, "issue": "意见3", "evidence": "…"}` |
| `.fw/cases.json` | 测试对应表：`{"A1.1": "文件里哪个测试"}`。比的是对应关系，键的先后和空白不算 |

`contract` 写的是手上那封信的版本。问题和申诉裁判读一次就算用过。

## 检查和评审

每一次都在一份冻结的副本里跑，副本和结论记的那一份一模一样。工作目录就是副本。环境里有：

`FW_OUT` 结果写进这个目录的 `result.json`；`FW_TASK`、`FW_SEGMENT`、`FW_CONTRACT`；`FW_TREE` 是那一份代码的指纹；`FW_CASES` 是那一份对应表；问申诉和核对证据时还有 `FW_ISSUE`、`FW_EVIDENCE`。

| 命令 | `result.json` |
|---|---|
| `check` | `{"fails": [{"id": "检查a", "text": "…"}]}`，空的是全过。`text` 是错在哪，要稳定：每次都变的时间、地址先去掉。同一项检查错法变了，算往前走了 |
| `review`，检查全过才跑 | `{"open": [{"id": "意见3", "text": "…"}]}` |
| `verify`，核对申诉的证据 | `{"proof": "成立、不成立 或 核对不了"}` |
| `appeal`，问原来的评审 | `{"kept": true}` 是坚持，`false` 是撤回 |

编号不许有空白、控制字符和全角冒号，不然整份结果算不合格。命令的环境和客户端一样是白名单，拿不到 `REX_*` 和终端的变量。每次铺的副本，用完就删，结果留着。

同一个目录里还有飞轮留下的三份输出，每份最多 1 MiB：

| 文件 | 内容 | 超了怎么截 |
|---|---|---|
| `command.out` | 检查命令自己的标准输出和报错 | 留最后的 1 MiB，开头写一句 `[输出已截断，仅保留末尾]`。命令照常跑，不会因为超了被卡住 |
| `job.out`、`worker.out` | 飞轮自己那两层的输出，平时是空的，崩了、报了竞态才有 | 留开头的 1 MiB |

`command.out` 在那一组收干净以后才落盘：裁判正好在这之前被强杀，这一次的就没有了。

命令把结果写好，以 0 退出；查出问题也是 0，问题写在结果里。**没写出合格的结果，一律不算过，也不算没过**：再跑一次，还不行就停下来找你。`verify` 例外，算“核对不了”。

代码的指纹：版本库里的文件，加上没被忽略的新文件，内容和可执行位都算。不算 `.fw/`。

## `FW_HOME/tasks/T1/`

| 文件 | 内容 |
|---|---|
| `spec.json`、`host.json` | 规格；用的哪个服务，各格的编号，哪一格是飞轮自己开的（只有自己开的，找回时才会关） |
| `mailbox.json` | 这件事认领的信箱编号，见上面 |
| `<角色>-guard.json`、`<角色>.group.lock`、`wait.lock` | 守着客户端的那个，和它守的是哪一个客户端，收干净了就删；新的客户端要等旧的那组都收干净才起；挂着等的钩子新来一个，旧的就退 |
| `<角色>-healthy.json` | 最近一个活过 3 秒的客户端的登记，见下面 `startup` |
| `<角色>-open.json` | 开格时 `rex` 的回话，由它直接写进来。开到一半被杀，接手的照它认回那一格，不多开一格 |
| `<角色>-guard-<标识>.out` | 守着客户端的那个自己的输出，每次启动一个文件 |
| `events.jsonl` | 发生过的每一件事，一行一件：`{"seq", "at", "kind", "data"}`，只追加，只有裁判写。`data` 只写这件事本身，不抄整个现状。最后一行不完整就丢掉 |
| `state.json` | 由事件算出来的现状，删了能重算 |
| `in/` | 收件夹。先写临时文件再改名 |
| `seats/<角色>-<启动编号>.json` | `{"pid", "born", "block", …}`，客户端自己登记的 |
| `jobs/<编号>.json` | `{"pid", "born", …}`，正在跑的检查、评审。收掉了就删 |
| `rounds/<编号>/` | 每次检查、每次申诉一个文件夹 |
| `run.lock` | `fw run` 的父子两个都拿着 |

`state.json`，`fw ctl state` 打印的也是它：

```json
{
  "seq": 41,
  "gate": { },
  "held": ["user"],
  "session": "idle",
  "launch_open": true,
  "texts": {"意见3": "导出时少了表头"},
  "line": "第 3 次交回 · 评审中",
  "needs_you": false
}
```

- `gate` 是 `internal/gate` 的 `State` 原样。
- `held`：为什么停着，可以同时有几样，全没了才算继续。`user` 你按了暂停，`run` 飞轮那一格关着，`dev`、`plan` 那一格被你关了，`jobs` 检查或评审跑不成，`seat` 分不清旧会话还在不在，`startup` 客户端连着三次一起来就退（起来不到 3 秒，或者没来得及登记自己，都算；活过 3 秒的不算，前面攒的也清掉；格子留着，看得到报错），`mailbox` 信箱归属不对或者 `.fw/.gitignore` 不是飞轮的。对裁判的表来说，有一样就是暂停着。你按继续，解开 `user`、`jobs`、`seat`、`startup`、`mailbox`（再试一次），别的要把格子开回来。
- `line` 就是飞轮那一格写的那一句，`needs_you` 是要不要你管。

## 测试用的开关

只有用 `-tags fwtest` 编出来的 `fw` 才有，正式的里没有：

- `FW_HOME/kill.json` 写 `{"inst": "ctl:merge#2", "n": 3}`：这个进程实例走到它的第 3 个落点时强杀（SIGKILL）。实例是“角色:做什么#第几个”，比如第二个按合并的 `fw ctl`、第五个一轮开始的钩子 `hook:start#5`；第一次走到落点时定下来，记在 `FW_HOME/instances.log`。也可以写 `{"role": "judge", "name": "release", "n": 1}`：这种角色的进程，第 1 次走到叫这个名字的落点。`who` 写 `parent`，杀的是起它的那个进程，它自己接着走。`after` 写一个落点的名字，从这个实例第一次走过它之后数起，`n` 是之后第几步。`do` 写 `panic`，不强杀，让它在那里崩一次，用来看报错有没有留下来。只来一次；杀之前把目标的进程号和出生时间写进 `FW_HOME/killed`，测试在外面确认它真的死了。
- `FW_HOME/writes.log`：这个文件在，每个落点追加一行 `<角色> <实例> <进程号> <名字>`。

落点：每一次往盘上写、改名、删，和每一个往外做的动作（开关窗格、敲门、起子进程、放行、结束进程），**做之前**各一个。角色是 `run judge job seat hook ctl guard`，`n` 在一个进程里从 1 数。敲门叫 `knock`，放行检查叫 `release`。
