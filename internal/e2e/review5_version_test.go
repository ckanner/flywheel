package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// 最低版本：Rex 1.1.0-preview.2，接口第 64 版。旧服务碰到不认识的参数不报错、照自己的意思办，所以开一件事以前先问清楚。

const versionAPIs = `session.create
session.list
session.list_blocks
session.new_window
session.new_split
session.new_layer
session.move_block
session.focus_block
session.zoom_block
block.close
block.method
com.superlogical.terminal.format
com.superlogical.terminal.program_status
`

// versionHome supplies explicit server status and method discovery only.
func versionHome(t *testing.T, status string) (run func(args ...string) (int, string), calls func() []string, home string) {
	t.Helper()
	home = t.TempDir()
	must := func(err error) {
		if t.Helper(); err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(home+"/tree", 0o700))
	must(os.Mkdir(home+"/data", 0o700))
	must(os.WriteFile(home+"/spec.json", fmt.Appendf(nil, `{"tree": %q, "segments": 1, "dev": {"command": ["/usr/bin/true"]}}`, home+"/tree"), 0o600))
	must(os.WriteFile(home+"/rex.methods", []byte(versionAPIs), 0600))
	must(os.WriteFile(home+"/rex", []byte(`#!/bin/sh
test "$REX_SERVER" = private-test && test "$1" = --autostart=false || exit 1
shift
echo "$*" >> "$0.calls"
case "$*" in
  "server status --json") `+status+` ;;
  "api list --quiet") /bin/cat "$0.methods" ;;
  "ls --json") echo '{"sessions":[]}' ;;
  *) echo "假的，只记不办" >&2; exit 1 ;;
esac
`), 0o700))
	run = func(args ...string) (int, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, built.fw, args...)
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "FW_HOME=" + home + "/data", "FW_HOST=rex", "REX_SERVER=private-test", "FW_REX=" + home + "/rex"}
		c.WaitDelay = time.Second
		out, err := c.CombinedOutput()
		if c.ProcessState == nil || ctx.Err() != nil {
			t.Fatalf("fw %v 没走完：%v %s", args, err, out)
		}
		return c.ProcessState.ExitCode(), string(out)
	}
	calls = func() []string {
		b, _ := os.ReadFile(home + "/rex.calls")
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	return run, calls, home
}

// changes 是会动到 Rex 的那几条。
func changes(calls []string) []string {
	return slices.DeleteFunc(slices.Clone(calls), func(s string) bool {
		return s == "server status --json" || s == "api list --quiet" || strings.Contains(s, "ls ")
	})
}

// 太旧、说不出版本、连不上：都不开，什么也不留下，下回还用这个编号。
func TestOpenNeedsNewEnoughRex(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		status string
		says   []string
	}{
		"旧服务":   {`echo '{"rex_version":"1.0.1","api_revision":31}'`, []string{"太旧", "1.0.1", "31", "1.1.0-preview.2"}},
		"只差一版":  {`echo '{"rex_version":"1.1.0-preview.1","api_revision":63}'`, []string{"太旧", "1.1.0-preview.1", "63", "1.1.0-preview.2"}},
		"没说版次":  {`echo '{"rex_version":"1.1.0-preview.2"}'`, []string{"api_revision", "1.1.0-preview.2"}},
		"答得不成话": {`echo '{"api_rev'`, []string{"server status"}},
		"连不上":   {`echo "Error: REX_SERVER: no Rex server is running" >&2; exit 4`, []string{"Rex 查询", "no Rex server is running"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, calls, home := versionHome(t, c.status)
			code, out := run("ctl", "open", "T1", home+"/spec.json")
			if code == 0 {
				t.Errorf("照样开了：%s", out)
			}
			for _, s := range c.says {
				if !strings.Contains(out, s) {
					t.Errorf("话里没有“%s”：%s", s, out)
				}
			}
			if name == "连不上" && strings.Contains(out, "太旧") {
				t.Errorf("连不上，却说成太旧：%s", out)
			}
			if did := changes(calls()); len(did) != 0 {
				t.Errorf("还没核过版本就去动 Rex：%q", did)
			}
			for _, dir := range []string{"/data", "/data/tasks"} {
				files, _ := os.ReadDir(home + dir)
				for _, f := range files {
					if n := f.Name(); n != "open.lock" && n != "tasks" {
						t.Errorf("没开成，却留下了 %s/%s", dir, n)
					}
				}
			}
			if t.Failed() {
				t.Logf("问过 Rex 的：%q", calls())
			}
		})
	}
}

// 够新的，和更新的，都往下开；只在开的时候问一次，别的命令不再问。
func TestVersionIsAskedOnlyWhenOpening(t *testing.T) {
	t.Parallel()
	for _, revision := range []string{"64", "65"} {
		t.Run(revision, func(t *testing.T) {
			t.Parallel()
			run, calls, home := versionHome(t, `echo '{"rex_version":"1.1.0","api_revision":`+revision+`}'`)
			_, out := run("ctl", "open", "T1", home+"/spec.json")
			all := calls()
			if n := len(slices.DeleteFunc(slices.Clone(all), func(s string) bool { return s != "server status --json" })); n != 1 || all[0] != "server status --json" {
				t.Errorf("该头一件就问、只问一次版本，问了 %d 次：%q", n, all)
			}
			if len(all) < 2 || all[1] != "api list --quiet" || slices.Contains(all[2:], "api list --quiet") {
				t.Fatalf("expected exactly one capability check after status, got %v", all)
			}
			if did := changes(all); len(did) == 0 || !strings.HasPrefix(did[0], "new ") {
				t.Errorf("版本够了却没往下开：%q，%s", did, out)
			}
			run("ctl", "find", "T1")
			more := calls()[len(all):]
			if len(more) == 0 {
				t.Fatal("没摆成：find 没问过 Rex")
			}
			if slices.Contains(more, "server status --json") || slices.Contains(more, "api list --quiet") {
				t.Errorf("find 又核了一遍版本：%q", more)
			}
		})
	}
}

func TestMissingRexAPIStopsBeforeOpening(t *testing.T) {
	t.Parallel()
	for _, missing := range []string{"session.new_layer", "com.superlogical.terminal.format", ""} {
		t.Run("missing-"+missing, func(t *testing.T) {
			run, calls, home := versionHome(t, `echo '{"rex_version":"1.1.0","api_revision":64}'`)
			path := home + "/rex.methods"
			want := missing
			if missing == "" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				want = "无法列出接口"
			} else if err := os.WriteFile(path, []byte(strings.Replace(versionAPIs, missing+"\n", missing+"_extra\n", 1)), 0600); err != nil {
				t.Fatal(err)
			}
			code, msg := run("ctl", "open", "T1", home+"/spec.json")
			if code == 0 || !strings.Contains(msg, want) || !slices.Equal(calls(), []string{"server status --json", "api list --quiet"}) {
				t.Fatalf("unexpected preflight %d, %q, %q", code, msg, calls())
			}
			if _, err := os.Stat(home + "/data/tasks/T1"); !os.IsNotExist(err) {
				t.Fatal("created task despite missing interface", err)
			}
		})
	}
}
