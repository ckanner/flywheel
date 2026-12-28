# 飞轮

[English](README.md)

飞轮在 macOS 的 Rex 里工作。你先批准要做什么、怎么验收。开发客户端在独立的 Git 工作树里改代码，Go 裁判逐版跑检查、交给另一家客户端评审，把没解决的意见送回开发会话。Rex 里的面板显示进度、证据和需要你决定的事。

## 第一次使用

需要 macOS、Go 1.27 或更新版本、Git、Python 3 和服务端接口版次至少 64 的 Rex。默认开发和评审使用 Claude Code 与 Codex 官方命令行。部分流程还用到 Antigravity（`agy`）。本版直接构建独立程序，和原来的 npm、DSH 安装分开。

```bash
go build -o bin/fw ./cmd/fw
export PATH="$PWD/bin:$PATH"
fw --help
```

保持可执行文件路径不变。把 `FW_HOME` 指向项目外的私有目录，`FW_REX` 设为 Rex 命令行的绝对路径，`REX_SERVER` 指向你要用的服务。按[操作指南](docs/zh-CN/running.md)登录，在 `fw connect codex` 中核对四条钩子，再用 `fw doctor claude` 和 `fw doctor codex` 检查本机配置。需要命令面板动作时用 `fw rex install` 预览。

在**可信且已有提交的项目**里执行 `fw project --repo .`。核对检查命令，需要保存时按提示确认。开始任务会消耗客户端订阅额度。

```bash
fw start T1 --repo . --request "列表为空时显示提示"
```

在 Rex 里看草稿，按 `s` 送审，审过后按 `a` 批准开工。按 `?` 看可用操作。本地合并单独确认。关闭面板后用 `fw ctl find T1` 找回。

## 验证代码

```bash
go vet ./...
env -u REX_SERVER -u REX_BLOCK -u FW_HOME FW_HOST=none FW_E2E_HOST=none go test -race -timeout 180m ./...
```

这组测试使用脚本客户端，可能需要数小时。另测终端时设好 `FW_REX`，运行 `bash .github/fw-full/rex.sh "$(mktemp -d)"`。终端测试使用独立服务，另查需要 Rex 的停止、回执缺失和重启等子场景。不能指向正在用的个人会话。各项检查范围见[文件和命令](docs/files.md)、[验收记录](docs/steps/)。
