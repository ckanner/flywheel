package leftover

import (
	"fmt"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// 正在用的那个 Rex 绝不能碰。Rex 会在自己格子的环境里写上 REX_SERVER，在那里跑测试，带进来的就是使用者自己的服务。

// live 是使用者那个默认服务的套接字。家目录问系统，不看 HOME：测试会改它。
var live = func() string {
	home := os.Getenv("HOME")
	if u, err := user.Current(); err == nil {
		home = u.HomeDir
	}
	return home + "/Library/Application Support/rex/server.sock"
}()

// CheckServer 核场地要用的地址：要写明，是一个套接字的绝对路径，不是使用者正在用的那个。
func CheckServer(addr string) error {
	path := socketPath(addr)
	if !filepath.IsAbs(path) {
		return fmt.Errorf("REX_SERVER 写的是 %q，不是写明了的套接字路径，不跑", addr)
	}
	if samePath(path, live) {
		return fmt.Errorf("REX_SERVER 写的是 %s，这是你正在用的 Rex，测试不碰它", addr)
	}
	return nil
}

// dropServer 开跑以前先看带进来的是哪个：是正在用的那个，不跑；别的一律不沿用。
func dropServer() error {
	if addr := os.Getenv("REX_SERVER"); addr != "" && samePath(socketPath(addr), live) {
		return fmt.Errorf("%w。要在这个终端里跑，前面加上 env -u REX_SERVER -u REX_BLOCK", CheckServer(addr))
	}
	if os.Getenv(roots) != "" { // 测试自己又起的一份：外面那一层清过了，现在带着的是测试给它的
		return nil
	}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "REX_") {
			if err := os.Unsetenv(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// socketPath 把地址写成一条路径。带 unix: 的是网址写法，空格写成 %20。
func socketPath(addr string) string {
	if rest, ok := strings.CutPrefix(addr, "unix:"); ok {
		addr = strings.TrimPrefix(rest, "//")
		if plain, err := url.PathUnescape(addr); err == nil {
			addr = plain
		}
	}
	return addr
}

// samePath 是不是同一个地方。服务没在跑，套接字文件不在，就比它所在的目录。
func samePath(a, b string) bool {
	real := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
			return filepath.Join(dir, filepath.Base(p))
		}
		return p
	}
	if real(a) == real(b) || strings.EqualFold(real(a), real(b)) { // 这台机器的盘不分大小写
		return true
	}
	x, ex := os.Stat(a)
	y, ey := os.Stat(b)
	return ex == nil && ey == nil && os.SameFile(x, y)
}
