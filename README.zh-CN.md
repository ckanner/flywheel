# 飞轮

[English](README.md)

飞轮在 macOS 的 Rex 里工作。你先批准要做什么、怎么验收。开发客户端在独立的 Git 工作树里改代码，Go 裁判逐版跑检查、交给另一家客户端评审，把没解决的意见送回开发会话。Rex 里的面板显示进度、证据和需要你决定的事。

这一版仍在验收。构建成功不能证明本机的客户端版本、账号和终端都已经可用。

## 构建和测试

需要 macOS、Go 1.27 或更新版本、Python 3 和 Git。验证终端时只用隔离的 Rex 服务，显式设置指向这个服务的 `REX_SERVER`。测试不能使用个人会话。

```bash
go build -o bin/fw ./cmd/fw
go vet ./...
FW_HOST=none FW_E2E_HOST=none go test -race -timeout 180m ./...
```

第一次使用先看[操作指南](docs/zh-CN/running.md)。另见[文件和命令](docs/files.md)、[验收记录](docs/steps/)。
