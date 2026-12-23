package leftover

import (
	"os"
	"strings"
	"testing"
)

// 使用者正在用的那个 Rex，换哪种写法都认得出来；场地自己的、别的，不算。
func TestTheLiveServerIsNeverUsed(t *testing.T) {
	was := live
	t.Cleanup(func() { live = was })
	dir := t.TempDir()
	home, link := dir+"/Library/Application Support/rex", dir+"/换条路"
	for _, err := range []error{os.MkdirAll(home, 0o700), os.WriteFile(home+"/server.sock", nil, 0o600), os.Symlink(home, link)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	live = home + "/server.sock"
	mine := map[string]string{
		"Rex 自己写的样子": "unix://" + strings.ReplaceAll(live, " ", "%20"), "空格原样": "unix://" + live, "不带前缀": live,
		"少两道斜杠": "unix:" + live, "绕一圈": home + "/../rex//server.sock", "经过链接": "unix://" + link + "/server.sock", "大小写不一样": strings.ToUpper(live),
	}
	other := []string{"unix://" + dir + "/r.sock", dir + "/server.sock", "别处", "127.0.0.1:7000"}
	run := func(addr string) (ran bool, left, block string, code int) {
		t.Setenv("TMPDIR", dir) // Run 会改这两样，测完要还回去
		t.Setenv(roots, "")
		t.Setenv("REX_SERVER", addr)
		t.Setenv("REX_BLOCK", "block:1")
		code = Run(func() int {
			ran, left, block = true, os.Getenv("REX_SERVER"), os.Getenv("REX_BLOCK")
			return 0
		})
		return
	}
	for _, up := range []string{"服务在跑", "服务没在跑"} {
		if up == "服务没在跑" { // 套接字文件不在了，也认得出是那个地方
			if err := os.Remove(live); err != nil {
				t.Fatal(err)
			}
		}
		for what, addr := range mine {
			if err := CheckServer(addr); err == nil || !strings.Contains(err.Error(), "正在用的 Rex") {
				t.Errorf("%s，%s：没认出是正在用的那个：%v", up, what, err)
			}
			if ran, _, _, code := run(addr); ran || code == 0 {
				t.Errorf("%s，%s：带着正在用的那个，照样跑了（退出 %d）", up, what, code)
			}
		}
	}
	for _, addr := range other {
		if ran, left, block, code := run(addr); !ran || code != 0 || left != "" || block != "" {
			t.Errorf("带着 %s：跑了=%v，退出 %d，还沿用着 %q %q", addr, ran, code, left, block)
		}
	}
	for addr, ok := range map[string]bool{"": false, other[2]: false, other[3]: false, other[0]: true} {
		if err := CheckServer(addr); (err == nil) != ok {
			t.Errorf("场地要用 %q：%v", addr, err)
		}
	}
}

// 默认的那个在哪，照系统里登记的家目录算，不看 HOME。
func TestLiveServerIgnoresHOME(t *testing.T) {
	if !strings.HasSuffix(live, "/Library/Application Support/rex/server.sock") || !strings.HasPrefix(live, "/") {
		t.Errorf("默认的套接字算成了 %q", live)
	}
}
