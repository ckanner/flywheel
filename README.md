# 飞轮

你说一句话，飞轮把事做完。窗口交给 Rex，干活交给 Claude Code、Codex、Antigravity 自己的命令行，
飞轮只当裁判：记约定、跑检查、核对意见，决定放行还是退回。

这个分支在重新盖，现在只有最底下一块：把话送进会话，断了能接着来。还不能日常用，旧版在 `main` 分支。

## 构建和测试

要 macOS、Go 1.27 以上、Python 3。

```bash
go build -o bin/fw ./cmd/fw
go vet ./...
go test -race ./...
```

每一步做了什么、怎么验的、哪些没过，见 [docs/steps/](docs/steps/)。文件和命令的约定见 [docs/files.md](docs/files.md)。
