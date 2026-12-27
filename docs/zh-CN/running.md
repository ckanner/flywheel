# 开一件事

[English](../en/running.md) · [首页](../../README.zh-CN.md)

把 `FW_HOME` 指向一个私有目录的绝对路径，存放约定、检查结果和客户端状态。不要把它提交到仓库。把 `FW_REX` 设为本机 Rex 命令行的绝对路径，`REX_SERVER` 明确指向要用的服务。各家客户端在自己的官方界面登录。运行 `fw connect codex` 时，逐项核对钩子命令以后再信任。

## 核对约定

```bash
fw prepare T1 --repo . --project project.toml --page task.md --developer claude
fw approve T1 --revision "$revision"
fw ctl state T1
```

先看返回的约定和基线结果，再把 `Revision` 赋给 `revision`。对 `Order.Before.Questions` 里的每一项分别加上 `--fix A1` 或符合条件的 `--leave A0`。分支或约定变过需重新准备。约定写法见[文件和命令](../files.md)。

## 看面板

右边的飞轮终端格显示整件事的状态。另一格是开发客户端自己的终端，独立检查时仍可在那里插话。数字选中，回车提交，有 `0` 时可以另写一句。Esc 取消。按 `p` 暂停或继续，`y` 跳到开发会话，`z` 放大或缩回，`?` 看所有操作。鼠标和翻页键都可以浏览。按 `x` 停止要再确认一次。页面换版时，旧的确认失效。

面板进程的环境变量 `FW_REDUCE_MOTION=1` 可以关掉动效。验完等交付时，面板向 Rex 报告正在等你确认。开发客户端完成一轮时，整件事可能还在检查。飞轮那一格关了用 `fw ctl find T1` 找回，停止任务用 `fw ctl stop T1`。

用量只算看得到的开发回合和已采用收据里的一次性回复，客户端内部重试无法统计。按任务所处状态分别累计实际经过的时间，等额度单独记。
