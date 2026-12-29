package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ckanner/flywheel/internal/host"
	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
	"golang.org/x/sys/unix"
)

// 收证据那一层（AC05、AC09）：建几个小目录，直接问它看到了什么。表管“看到这些该怎么办”，这里管“看到的对不对”。

const (
	mailMine  = "1797966512729609000-82830179f255fe7c"
	mailOther = "1797966512729609000-0000000000000009"
)

// mailHome 在一个数据目录里摆一件同名同号的任务，自己记的家就是这里。
func mailHome(home string, tree string) (dir string) {
	dir = home + "/tasks/T1"
	r5MailTask(dir, mailMine, tree)
	mailPut(dir+"/spec.json", string(task.JSON(map[string]string{"tree": tree})))
	mailPut(dir+"/events.jsonl", "")
	return dir
}

// r5MailTask 是一件事登记着自己是谁的那两份：编号和 host.json。照程序自己写的样子写全。
func r5MailTask(dir, id, tree string) {
	mailPut(dir+"/mailbox.json", `"`+id+`"`)
	home := filepath.Dir(filepath.Dir(dir))
	mailPut(dir+"/host.json", string(task.JSON(host.Host{Home: home, Task: filepath.Base(dir), Instance: id, Tree: tree, Mode: "none", Blocks: map[string]string{}, Panes: map[string]host.Pane{}})))
}

// r5StateFile 是裁判写出来的一份现状，该有的都有。缺了 gate 的不算现状（见 ReadStop），夹具里不许有。
func r5StateFile(edit func(s *task.State)) string {
	s := task.New()
	edit(s)
	return string(task.JSON(published{State: s}))
}

func r5Working(*task.State)      {}
func r5Merged(s *task.State)     { s.Gate.Done = true }
func r5Stopped(s *task.State)    { s.Stopped, s.StopComplete = true, true }
func r5MergedOver(s *task.State) { r5Merged(s); r5Stopped(s) }

func mailPut(path, text string) {
	task.Must(os.MkdirAll(filepath.Dir(path), 0o700))
	task.Must(os.WriteFile(path, []byte(text), 0o600))
}

// mailScenery 摆好来者 T1 和它的工作树，另有一处 first，原件在那儿（没有就先不建）。
func mailScenery(t *testing.T) (first string) {
	t.Helper()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	tree, home := base+"/tree", base+"/h"
	first = base + "/原来的"
	task.Must(os.Mkdir(tree, 0o700))
	mailHome(home, tree)
	fixed := task.FixedTree
	t.Cleanup(func() { task.FixedTree = fixed })
	t.Setenv("FW_HOME", home)
	t.Setenv("FW_TASK_ROOT", mailMine)
	task.Init("judge", "T1")
	task.Config.Tree, task.FixedTree = tree, tree
	task.Attach()
	return first
}

func mailSay(id, dir string) { mailPut(mailDir()+"mailbox.json", `"`+id+" "+dir+`"`) }

func mailHere() string { return strings.TrimSuffix(task.Dir, "/") }

// mailShut 让系统说读不了，收场时恢复。
func mailShut(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	task.Must(err)
	task.Must(os.Chmod(path, 0))
	t.Cleanup(func() { os.Chmod(path, info.Mode().Perm()) })
}

func TestMailEvidence(t *testing.T) {
	seat := func(edit func(c *proc.Client)) {
		c := proc.Client{Record: proc.Self(), Home: task.Home, Launch: 1}
		c.SeatGen = "dev1"
		if edit != nil {
			edit(&c)
		}
		task.Save(mailDir()+"dev.json", c)
	}
	for name, c := range map[string]struct {
		set  func(t *testing.T, first string)
		want proc.MailScene
		says string
	}{
		"没有信箱":  {func(*testing.T, string) {}, proc.MailScene{Box: "没有信箱"}, ""},
		"空的":    {func(*testing.T, string) { task.Must(os.MkdirAll(mailDir(), 0o700)) }, proc.MailScene{Box: "空的"}, ""},
		"有别人的信": {func(*testing.T, string) { mailPut(mailDir()+"inbox/1.md", "信") }, proc.MailScene{Box: "有信"}, ""},
		"只有自己写了一半的登记": {func(*testing.T, string) { mailPut(mailDir()+"mailbox.json.12-ab.tmp", `"1797`) },
			proc.MailScene{Box: "空的"}, ""},
		"写了一半的登记，还有别人的信": {func(*testing.T, string) {
			mailPut(mailDir()+"mailbox.json.12-ab.tmp", `"1797`)
			mailPut(mailDir()+"inbox/1.md", "信")
		}, proc.MailScene{Box: "有信"}, ""},
		"别的临时文件不是登记的": {func(*testing.T, string) { mailPut(mailDir()+"question.json.12-ab.tmp", `"1797`) }, proc.MailScene{Box: "有信"}, ""},
		"登记只有半份":      {func(*testing.T, string) { mailPut(mailDir()+"mailbox.json", `"1797`) }, proc.MailScene{Box: "坏的"}, "mailbox.json"},
		"登记缺目录":       {func(*testing.T, string) { mailPut(mailDir()+"mailbox.json", `"`+mailMine+`"`) }, proc.MailScene{Box: "坏的"}, "mailbox.json"},
		"登记不让读": {func(t *testing.T, _ string) {
			mailSay(mailMine, mailHere())
			mailShut(t, mailDir()+"mailbox.json")
		}, proc.MailScene{Box: "读不出"}, "permission denied"},
		"自己的": {func(*testing.T, string) { mailSay(mailMine, mailHere()) }, proc.MailScene{Box: "本号", Place: "本处", There: "在"}, ""},
		"自己的，路径经过链接": {func(_ *testing.T, first string) {
			task.Must(os.Symlink(filepath.Dir(filepath.Dir(mailHere())), first))
			mailSay(mailMine, first+"/tasks/T1")
		}, proc.MailScene{Box: "本号", Place: "本处", There: "在"}, ""},
		"自己的号，原位置没了": {func(_ *testing.T, first string) { mailSay(mailMine, first+"/tasks/T1") }, proc.MailScene{Box: "本号", There: "没了"}, ""},
		"自己的号，原位置还在": {func(_ *testing.T, first string) { mailSay(mailMine, mailHome(first, task.Config.Tree)) }, proc.MailScene{Box: "本号", There: "在"}, ""},
		"自己的号，原位置只剩一份编号": {func(_ *testing.T, first string) {
			dir := mailHome(first, task.Config.Tree)
			task.Must(os.Remove(dir + "/mailbox.json"))
			mailSay(mailMine, dir)
		}, proc.MailScene{Box: "本号", There: "在"}, "mailbox.json"},
		"自己的号，原位置只剩一份编号，是另一件的": {func(_ *testing.T, first string) {
			dir := mailHome(first, task.Config.Tree)
			mailPut(dir+"/mailbox.json", `"`+mailOther+`"`)
			task.Must(os.Remove(dir + "/host.json"))
			mailSay(mailMine, dir)
		}, proc.MailScene{Box: "本号", There: "换号"}, mailOther},
		"自己的号，原位置两份编号对不上": {func(_ *testing.T, first string) {
			dir := mailHome(first, task.Config.Tree)
			mailPut(dir+"/mailbox.json", `"`+mailOther+`"`)
			mailSay(mailMine, dir)
		}, proc.MailScene{Box: "本号", There: "查不清"}, mailOther},
		"自己的号，原位置清空了": {func(_ *testing.T, first string) {
			task.Must(os.MkdirAll(first+"/tasks/T1", 0o700))
			mailSay(mailMine, first+"/tasks/T1")
		}, proc.MailScene{Box: "本号", There: "空了"}, ""},
		"自己的号，原位置是链接": {func(_ *testing.T, first string) {
			task.Must(os.MkdirAll(first+"/tasks", 0o700))
			task.Must(os.Symlink(mailHere(), first+"/tasks/T1"))
			mailSay(mailMine, first+"/tasks/T1")
		}, proc.MailScene{Box: "本号", There: "链接"}, "链接"},
		"自己的号，原位置不让看": {func(t *testing.T, first string) {
			mailSay(mailMine, mailHome(first, task.Config.Tree))
			mailShut(t, first+"/tasks")
		}, proc.MailScene{Box: "本号", There: "查不清"}, "permission denied"},
		"别人的号，那一件停完了": {func(_ *testing.T, first string) {
			dir := first + "/tasks/T9"
			r5MailTask(dir, mailOther, "/别处的树")
			mailPut(dir+"/state.json", r5StateFile(r5Stopped))
			mailSay(mailOther, dir)
		}, proc.MailScene{Box: "别号", There: "停完"}, ""},
		"自己的客户端在": {func(*testing.T, string) {
			mailSay(mailMine, mailHere())
			seat(nil)
			task.Save(proc.SeatPath("dev", 1), proc.ClientAt("dev", 1))
			var c proc.Client
			task.Must(task.ReadJSON(mailDir()+"dev.json", &c))
			task.Save(proc.SeatPath("dev", 1), c)
		}, proc.MailScene{Box: "本号", Place: "本处", There: "在", Client: "活着"}, ""},
		"客户端向别处报信": {func(_ *testing.T, first string) {
			mailSay(mailMine, mailHere())
			seat(func(c *proc.Client) { c.Home = first })
		}, proc.MailScene{Box: "本号", Place: "本处", There: "在", Client: "活着", Stray: true}, ""},
		"客户端退了": {func(*testing.T, string) {
			mailSay(mailMine, mailHere())
			seat(func(c *proc.Client) { c.Born-- })
		}, proc.MailScene{Box: "本号", Place: "本处", There: "在"}, ""},
		"客户端登记只有半份": {func(*testing.T, string) {
			mailSay(mailMine, mailHere())
			mailPut(mailDir()+"plan.json", `{"pid":`)
		}, proc.MailScene{Box: "本号", Place: "本处", There: "在", Client: "查不清"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			first := mailScenery(t)
			c.set(t, first)
			m := proc.InspectMail("resume", nil)
			got, want := m.MailScene, c.want
			want.Op, want.Me = "resume", "在干"
			if want.Client == "" {
				want.Client = "没了"
			}
			if want.Place == "" {
				want.Place = "异处"
			}
			if want.Box != "本号" && want.Box != "别号" { // 登记里没有目录，也就谈不上在哪儿
				got.Place, want.Place = "", ""
			}
			if got.Op != want.Op || got.Box != want.Box || got.Place != want.Place || got.There != want.There || got.Client != want.Client || got.Stray != want.Stray || got.Me != want.Me {
				t.Errorf("看到的是 %+v\n该是 %+v\n%s%s", got, want, m.Issue, m.ClientIssue)
			}
			if !strings.Contains(m.Issue, c.says) {
				t.Errorf("没说清看到的毛病（该有 %q）：%s", c.says, m.Issue)
			}
		})
	}
}

// mailCopies 是拷来的一份会碰上的各种局面。来者自己记的家是 first，也就是它是从那儿拷来的（或者搬来的）。
// want：副 认得出是复制品，疑 说不清，空是正常的一件。
var mailCopies = map[string]struct {
	set  func(t *testing.T, first string)
	want string
}{
	"登记指着原件，原件在": {func(_ *testing.T, first string) { mailSay(mailMine, mailHome(first, task.Config.Tree)) }, "副"},
	"没有信箱，原件在":   {func(_ *testing.T, first string) { mailHome(first, task.Config.Tree) }, "副"},
	"信箱是空的，原件在": {func(_ *testing.T, first string) {
		mailHome(first, task.Config.Tree)
		task.Must(os.MkdirAll(mailDir(), 0o700))
	}, "副"},
	"没有登记却有信，原件在": {func(_ *testing.T, first string) { mailHome(first, task.Config.Tree); mailPut(mailDir()+"done/1", "") }, "副"},
	"登记只有半份，原件在": {func(_ *testing.T, first string) {
		mailHome(first, task.Config.Tree)
		mailPut(mailDir()+"mailbox.json", `"17`)
	}, "副"},
	"登记不让读，原件在": {func(t *testing.T, first string) {
		mailSay(mailMine, mailHome(first, task.Config.Tree))
		mailShut(t, mailDir()+"mailbox.json")
	}, "副"},
	"登记是别人的，原件在": {func(_ *testing.T, first string) {
		mailHome(first, task.Config.Tree)
		mailSay(mailOther, "/没有的/tasks/T9")
	}, "副"},
	"原件只剩一份编号": {func(_ *testing.T, first string) {
		task.Must(os.Remove(mailHome(first, task.Config.Tree) + "/host.json"))
	}, "副"},
	"没有信箱，原件那里不让看": {func(t *testing.T, first string) {
		mailHome(first, task.Config.Tree)
		mailShut(t, first+"/tasks")
	}, "疑"},
	"没有信箱，原件的两份编号对不上": {func(_ *testing.T, first string) {
		mailPut(mailHome(first, task.Config.Tree)+"/mailbox.json", `"`+mailOther+`"`)
	}, "疑"},
	"没有信箱，自己的 host.json 只有半份": {func(*testing.T, string) { mailPut(mailHere()+"/host.json", `{"Home":`) }, "疑"},
	"没有信箱，自己的 host.json 没了":   {func(*testing.T, string) { task.Must(os.Remove(mailHere() + "/host.json")) }, "疑"},
	"登记就在本处，自己的 host.json 没了": {func(*testing.T, string) {
		mailSay(mailMine, mailHere())
		task.Must(os.Remove(mailHere() + "/host.json"))
	}, ""},
	"搬来的，原位置没了":      {func(_ *testing.T, first string) { mailSay(mailMine, first+"/tasks/T1") }, ""},
	"搬来的，没有信箱，原位置没了": {func(*testing.T, string) {}, ""},
	"搬来的，原位置换了一件": {func(_ *testing.T, first string) {
		dir := mailHome(first, task.Config.Tree)
		r5MailTask(dir, mailOther, task.Config.Tree)
	}, ""},
}

// 是不是复制品，看两处：工作树的登记、它自己记的家。哪一处指着别处、那里还有同号的一件，就是复制品；该读得出却读不出，就是说不清。
func TestCopyIsJudgedFromBothRecords(t *testing.T) {
	for name, c := range mailCopies {
		t.Run(name, func(t *testing.T) {
			first := mailScenery(t)
			mailFrom(first)
			c.set(t, first)
			err := proc.CheckOriginal()
			switch {
			case c.want == "" && err != nil:
				t.Errorf("它就是原件，却不让动：%v", err)
			case c.want != "" && err == nil:
				t.Error("复制品，或者说不清是不是，却放行了")
			case c.want == "副" && (!strings.Contains(err.Error(), "复制品") || !strings.Contains(err.Error(), first+"/tasks/T1")):
				t.Errorf("没说清是复制品、原件在哪：%v", err)
			case c.want == "疑" && strings.Contains(err.Error(), "这是复制品"):
				t.Errorf("说不清，却说成了复制品：%v", err)
			}
		})
	}
	t.Run("没搬没拷，自己的家就在这里", func(t *testing.T) {
		mailScenery(t)
		for _, set := range []func(){func() {}, func() { mailPut(mailDir()+"mailbox.json", `"17`) }, func() { mailSay(mailOther, "/没有的/tasks/T9") }} {
			if set(); proc.CheckOriginal() != nil {
				t.Errorf("它就是原件，却不让动：%v", proc.CheckOriginal())
			}
		}
	})
	t.Run("同一个数据目录里的备份", func(t *testing.T) {
		mailScenery(t)
		dir := filepath.Dir(mailHere()) + "/T1-备份"
		if out, err := exec.Command("cp", "-Rp", mailHere(), dir).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		here := mailHere()
		task.Init("judge", "T1-备份")
		task.Attach()
		if err := proc.CheckOriginal(); err == nil || !strings.Contains(err.Error(), here) {
			t.Errorf("同一个数据目录里拷出来的，没认出原件在 %s：%v", here, err)
		}
	})
}

// mailFrom 让来者自己记的家是 first：整份拷来，或者整份搬来，还没找回。
func mailFrom(first string) {
	mailPut(mailHere()+"/host.json", string(task.JSON(map[string]any{"Home": first, "Task": "T1", "Instance": mailMine, "Tree": task.Config.Tree, "Mode": "none", "Blocks": map[string]string{}})))
}

// 发信号之前都要过“是不是复制品”这一关（AC05、AC09）。进门的时候原件的盘还没挂上，收到一半挂回来了：
// 收检查、父进程重启前收组、收客户端，哪一处都不许碰原件的进程。原件不在的时候，同样几处照常收，证明不是本来就收不掉。
func TestNoSignalOnceTheOriginalIsBack(t *testing.T) {
	soon := func() time.Time { return time.Now().Add(5 * time.Second) }
	for name, clean := range map[string]func(j *runner) error{
		"收检查":      func(*runner) error { return proc.StopJobs(nil, soon()) },
		"父进程重启前收组": func(*runner) error { jobs, seat := proc.Sweep(soon()); return r5FirstError(jobs, seat) },
		"收客户端":     func(j *runner) error { return j.sweepRole("dev", true, soon()) },
	} {
		for _, back := range []bool{true, false} {
			what := map[bool]string{true: "原件回来了", false: "原件不在"}[back]
			t.Run(name+"/"+what, func(t *testing.T) {
				first := mailScenery(t)
				mailFrom(first)
				task.Must(os.MkdirAll(task.Config.Tree+"/.fw", 0o700))
				c := exec.Command("sleep", "60")
				c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
				task.Must(c.Start())
				go c.Wait()
				r := proc.Lookup(c.Process.Pid)
				t.Cleanup(func() {
					if r.Alive() {
						unix.Kill(r.PID, unix.SIGKILL)
					}
				})
				task.Save(task.Dir+"jobs/g1.json", proc.JobRecord{Gen: "g1", JudgeGen: "J1", Kind: "check", Key: "K1", Out: task.Dir, Phase: "leader", Leader: r})
				task.Save(proc.SeatPath("dev", 1), proc.Client{Record: r, Home: first, Launch: 1})
				if name == "收客户端" {
					task.Must(os.Remove(task.Dir + "jobs/g1.json"))
				} else {
					task.Must(os.Remove(proc.SeatPath("dev", 1)))
				}
				time.Sleep(1200 * time.Millisecond) // 开机后头一秒起的组不发信号
				if back {
					mailHome(first, task.Config.Tree)
				}
				err := clean(&runner{State: task.New()})
				for end := time.Now().Add(time.Second); r.Alive() && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				}
				if back && (!r.Alive() || err == nil || !strings.Contains(err.Error(), "复制品")) {
					t.Errorf("原件回来了，它的进程还在=%v，报的是 %v", r.Alive(), err)
				}
				if !back && r.Alive() {
					t.Errorf("没摆成：原件不在，也没收掉：%v", err)
				}
			})
		}
	}
}

func r5FirstError(all ...error) error {
	if i := slices.IndexFunc(all, func(err error) bool { return err != nil }); i >= 0 {
		return all[i]
	}
	return nil
}

// AC09 隔一秒看一回：一秒里不管转多少圈，只算一回。三回至少要跨两秒，不能眨眼就数满。
func TestMailboxIsLookedAtOnceASecond(t *testing.T) {
	j := s4Judge(t)
	j.tick()
	mailShut(t, mailDir()+"mailbox.json")
	start := time.Now()
	for !slices.Contains(j.Held, "mailbox") {
		if j.tick(); time.Since(start) > 15*time.Second {
			t.Fatalf("一直读不出，十五秒都没停：%s", j.Warning)
		}
	}
	if took := time.Since(start); took < 1900*time.Millisecond {
		t.Errorf("才过了 %v 就数满了三回：%s", took, j.Mailbox)
	}
}

// AC07 锁忙和读不出是两件事，各数各的：锁忙过两回，头一次读不出不能就停。
func TestMailboxTroublesAreCountedApart(t *testing.T) {
	j := s4Judge(t)
	j.tick()
	lock, err := os.OpenFile(task.Work("mailbox.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	task.Must(err)
	defer lock.Close()
	task.Must(unix.Flock(int(lock.Fd()), unix.LOCK_EX))
	for busy, start := 0, time.Now(); busy < 2; { // 等锁要等满一秒，等满的那一圈就是看了一回
		one := time.Now()
		if j.tick(); time.Since(one) > 900*time.Millisecond {
			busy++
		}
		if time.Since(start) > 15*time.Second {
			t.Fatalf("没摆成：锁占着，十五秒里只等满 %d 回", busy)
		}
	}
	if slices.Contains(j.Held, "mailbox") {
		t.Fatalf("锁才忙两回就停了：%s", j.Mailbox)
	}
	file := mailDir() + "mailbox.json"
	task.Must(os.Chmod(file, 0))
	defer os.Chmod(file, 0o600)
	task.Must(lock.Close())
	start := time.Now()
	for !slices.Contains(j.Held, "mailbox") {
		if j.tick(); time.Since(start) > 15*time.Second {
			t.Fatal("一直读不出，十五秒都没停")
		}
	}
	if took := time.Since(start); took < 1900*time.Millisecond {
		t.Errorf("锁忙的两回算到了读不出头上，过了 %v 就停：%s", took, j.Mailbox)
	}
	if !strings.Contains(j.Mailbox, "permission denied") {
		t.Errorf("没说停下来的真正原因：%s", j.Mailbox)
	}
}

// AJ04 收证据的只记事实：看到了哪个角色、哪个进程、向哪儿报信、哪个文件读不出。叫人做什么，只在出话的那一处定。
// 占着信箱的是正在干活的别人：不管哪个出口，都不提它的客户端。
func TestEvidenceOnlyStatesFacts(t *testing.T) {
	// 路径里故意带上这个进程号，不能把目录当成暴露客户端。
	scratch := filepath.Join(t.TempDir(), "dir-"+task.Num(os.Getpid())+"-work")
	task.Must(os.Mkdir(scratch, 0o700))
	t.Setenv("TMPDIR", scratch)
	for what, break_ := range map[string]func(t *testing.T){
		"编号文件好好的": func(*testing.T) {},
		"编号文件读不出": func(t *testing.T) { mailShut(t, mailHere()+"/mailbox.json") },
		"编号文件没了":  func(*testing.T) { task.Must(os.Remove(mailHere() + "/mailbox.json")) },
		"规格换了工作树": func(*testing.T) { mailPut(mailHere()+"/spec.json", `{"tree":"/别的树"}`) },
		"规格读不出":   func(t *testing.T) { mailShut(t, mailHere()+"/spec.json") },
		"信箱锁被占着":  mailBusy,
		"信箱锁打不开": func(t *testing.T) {
			mailPut(filepath.Dir(filepath.Clean(mailDir()))+"/mailbox.lock", "")
			mailShut(t, filepath.Dir(filepath.Clean(mailDir()))+"/mailbox.lock")
		},
		"另一份登记是残的": func(*testing.T) { mailPut(mailDir()+"plan.json", `{"pid"`) },
	} {
		t.Run(what, func(t *testing.T) {
			first := mailScenery(t)
			dir := mailHome(first, task.Config.Tree)
			task.Must(os.Rename(dir, first+"/tasks/T9"))
			dir = first + "/tasks/T9"
			r5MailTask(dir, mailOther, task.Config.Tree)
			mailSay(mailOther, dir)
			c := proc.Client{Record: proc.Self(), Home: first, Launch: 1} // T9 正在干活的客户端
			c.SeatGen = "dev1"
			task.Save(mailDir()+"dev.json", c)
			break_(t)
			pid := task.Num(c.PID)
			base := filepath.Dir(first)
			if !strings.Contains(base, "/dir-"+pid+"-work/") {
				t.Fatal("没摆成：测试目录里应有客户端的进程号")
			}
			// 只遮掉已知的路径前缀和信箱编号。别处哪怕只提了进程号也不行。
			known := strings.NewReplacer(base, "[场地]", mailOther, "[编号]")
			check := func(where, said string) {
				text := known.Replace(said)
				for _, word := range []string{pid, "客户端", "报信", "关闭", "关掉"} {
					if strings.Contains(text, word) {
						t.Errorf("%s，T9 正在干活，却提起它的客户端：%s", where, said)
						return
					}
				}
			}
			for _, op := range mailOps {
				if said := string(task.JSON(proc.InspectMail(op, nil))); strings.Contains(said, "请") {
					t.Errorf("按 %s，收证据的在叫人做事：%s", op, said)
				}
				_, why := mailAction(op, time.Now().Add(time.Second), nil, nil)
				check("按 "+op, why)
			}
			if f, err := proc.UseMail(); err == nil {
				f.Close()
				t.Error("信箱是别人的，座位却用上了")
			} else {
				check("座位登记", err.Error())
			}
		})
	}
}

func mailBusy(t *testing.T) {
	t.Helper()
	f, err := os.OpenFile(filepath.Dir(filepath.Clean(mailDir()))+"/mailbox.lock", os.O_CREATE|os.O_RDWR, 0o600)
	task.Must(err)
	task.Must(unix.Flock(int(f.Fd()), unix.LOCK_EX))
	t.Cleanup(func() { f.Close() })
}

// 锁正忙，自己的编号或规格又是系统不让读：还没有结论，隔一秒再看，不当场停。读得出、内容不对的，锁忙不忙都马上说。
func TestUnreadableIsLookedAtAgainWhileTheLockIsBusy(t *testing.T) {
	for what, c := range map[string]struct {
		break_ func(t *testing.T)
		want   []string
	}{
		"编号文件读不出": {func(t *testing.T) { mailShut(t, mailHere()+"/mailbox.json") }, []string{"重看"}},
		"规格读不出":   {func(t *testing.T) { mailShut(t, mailHere()+"/spec.json") }, []string{"重看"}},
		"编号文件没了":  {func(*testing.T) { task.Must(os.Remove(mailHere() + "/mailbox.json")) }, []string{"拒"}},
		"规格换了工作树": {func(*testing.T) { mailPut(mailHere()+"/spec.json", `{"tree":"/别的树"}`) }, []string{"疑"}},
	} {
		t.Run(what, func(t *testing.T) {
			first := mailScenery(t)
			mailSay(task.MailID(), first+"/tasks/T1")
			c.break_(t)
			mailBusy(t)
			for _, op := range []string{"起来", "复核"} {
				if v, why := mailAction(op, time.Now().Add(time.Second), nil, nil); !slices.Contains(c.want, v) {
					t.Errorf("锁正忙，按 %s 得到 %s，该是 %v：%s", op, v, c.want, why)
				}
			}
		})
	}
}
