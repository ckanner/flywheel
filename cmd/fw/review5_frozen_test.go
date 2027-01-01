package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// r5Ask 投一个控制请求，等到答复。从内容算可以放到后台、过几眼才判，所以不像 ask 那样只收一遍。
func r5Ask(t *testing.T, j *runner, name string, m task.Message) (why string) {
	t.Helper()
	saveIn(task.Dir+"in/"+name, m)
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		j.input(task.Files("in"))
		if task.Read(task.Dir+"out/"+name, &why) {
			return why
		}
		if time.Now().After(end) {
			t.Fatalf("请求 %s 等了三十秒没有答复，现状：%q %q", name, j.Warning, j.Problem)
		}
		j.tick()
	}
}

// r5Missed 摆出平常那一眼看漏的改动：内容是 A 时看一眼，同一秒里换成一样长的 next，修改时间拨回原样。
func r5Missed(t *testing.T, j *runner, next string, at time.Time) {
	t.Helper()
	path := task.Config.Tree + "/code"
	write := func(s string) {
		task.Must(os.WriteFile(path, []byte(s), 0o600))
		task.Must(os.Chtimes(path, at, at))
	}
	was := j.view.Code
	for try := 0; ; try++ { // 不靠睡等整秒：前后各看一次钟，跨了秒就重来
		if try == 20 {
			t.Fatal("没摆成要验的样子：试了 20 次总跨秒")
		}
		second := time.Now().Unix()
		write("A")
		if seen := j.snapshot().Code; was != "" && seen != was {
			t.Fatalf("没摆成要验的样子：A 的指纹变了")
		}
		write(next)
		if time.Now().Unix() == second {
			break
		}
	}
	info, err := os.Stat(path)
	if err != nil || !info.ModTime().Equal(at) {
		t.Fatalf("没摆成要验的样子：文件时间该是 %v，实际 %v（%v）", at, info.ModTime(), err)
	}
}

// r5Reads 数内容真的读了几遍：每读一次 code，仓库自己配的过滤器记一笔；写一次树也记一笔，用来分开前后两遍。
// 平常那一眼凭文件时间沿用旧的，写树以前一次也不读，不算一遍。
func r5Reads(t *testing.T, j *runner) (rounds func() int) {
	t.Helper()
	log, dir := t.TempDir()+"/calls", task.Config.Tree
	task.Put(log+".sh", []byte("#!/bin/sh\necho read >> \""+log+"\"\nexec cat\n"), 0o700)
	task.Must(os.MkdirAll(dir+"/.git/info", 0o700))
	task.Must(os.WriteFile(dir+"/.git/info/attributes", []byte("code filter=count\n"), 0o600))
	task.Must(exec.Command("git", "-C", dir, "config", "filter.count.clean", log+".sh").Run())
	r5Git(t, "write-tree", "echo tree >> \""+log+"\"")
	old := time.Unix(1700000000, 0) // 早就写好的文件：平常那一眼用不着读它
	task.Must(os.Chtimes(dir+"/code", old, old))
	was := j.view.Code
	if j.snapshot().Code != was {
		t.Fatal("没摆成要验的样子：配了一个什么都不改的过滤器，指纹却变了")
	}
	task.Must(os.Remove(log))
	j.snapshot()
	rounds = func() (n int) {
		b, _ := os.ReadFile(log)
		for part := range strings.SplitSeq(string(b), "tree\n") {
			if strings.Contains(part, "read") {
				n++
			}
		}
		return n
	}
	if rounds() != 0 {
		t.Fatal("没摆成要验的样子：平常那一眼也读了内容，分不出哪一遍是从内容算的")
	}
	return rounds
}

// 原则一：交付认的是冻结的那一份，决定点上的指纹从内容算，不许只凭文件时间沿用旧的。
// 交付页验的是 A。同一秒里看过一眼 A，再把它改成一样长的 B、把修改时间拨回原样：平常那一眼可以晚一点才发现，
// 按合并的时候不许当成还是 A。四种时间各来一遍（第五轮评审 G-F12；后三种是量“拨早索引时间”那种做法时的反例）。
// 这几条守着的是 Git 的一条内部行为（索引时间不晚于文件时间的条目要比内容）：Git 换了版本，这里会先响。
func TestMergeReadsContentNotFileTimes(t *testing.T) {
	for _, c := range []struct {
		what    string
		at      time.Time
		minimal bool   // 使用者配了 core.checkStat=minimal
		next    string // 改成什么
	}{
		{"时间拨回原样", time.Unix(1700000000, 0), false, "B"},
		{"文件时间是 1970 年第 0 秒", time.Unix(0, 0), false, "B"},
		{"文件时间早于 1970 年", time.Unix(-1000000, 0), false, "B"},
		{"配了 core.checkStat=minimal", time.Unix(1700000000, 0), true, "B"},
		{"第 0 秒又配了 minimal", time.Unix(0, 0), true, "B"},
		{"内容没变（对照）", time.Unix(1700000000, 0), false, "A"},
		{"第 0 秒、内容没变（对照）", time.Unix(0, 0), false, "A"},
	} {
		t.Run(c.what, func(t *testing.T) {
			j := r5Page(t)
			if c.minimal {
				task.Must(exec.Command("git", "-C", task.Config.Tree, "config", "core.checkStat", "minimal").Run())
			}
			r5Missed(t, j, c.next, c.at)
			why := r5Ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
			if same := c.next == "A"; j.Gate.Done != same || (why == "") != same {
				t.Errorf("验过的是 A，现在是 %s：合并收下了=%v（答复 %q），该是 %v", c.next, j.Gate.Done, why, same)
			}
		})
	}
}

// 点头、返工也是对着这一页这一份说的，和合并一样从内容算。
func TestAckAndReworkReadContentToo(t *testing.T) {
	for _, op := range []string{"rework", "ack"} {
		for _, next := range []string{"B", "A"} {
			t.Run(op+" 现在是 "+next, func(t *testing.T) {
				j := r5Page(t)
				args := []string{task.Num(j.Gate.Wait.ID), "表头再改改"}
				if op == "ack" { // 先返工一回，再走到新的一页，才有要点头的
					if why := r5Ask(t, j, "r.json", task.Message{Op: "rework", Args: args}); why != "" {
						t.Fatalf("没摆成要验的样子：代码没动，返工该收下：%q", why)
					}
					at := facts{Code: j.view.Code, Table: j.view.Table}
					if j.Gate.Letter == nil || j.Gate.Letter.State == "done" {
						j.record("step", at)
					}
					done := at
					done.Receipt = j.Gate.Letter.ID
					j.record("step", done)
					j.record("check.result", facts{Result: &result{Fails: []issue{}}})
					j.record("review.result", facts{Result: &result{Open: []issue{}}})
					j.record("step", at)
					if w := j.Gate.Wait; w == nil || w.Kind != "deliver" || len(j.Gate.Rework) != 1 {
						t.Fatalf("没摆成要验的样子：该是带着一条返工的交付页，实际 %+v，返工 %v", w, j.Gate.Rework)
					}
					for n := range j.Gate.Rework {
						args = []string{task.Num(j.Gate.Wait.ID), n}
					}
				}
				r5Missed(t, j, next, time.Unix(1700000000, 0))
				why := r5Ask(t, j, "m.json", task.Message{Op: op, Args: args})
				if same := next == "A"; (why == "") != same {
					t.Errorf("这一页是 A，现在是 %s：%s 的答复是 %q，该收下=%v", next, op, why, same)
				}
			})
		}
	}
}

// 冻结候选、收检查的结果、收评审的结果（跟着就摆交付页）：哪一处沿用了旧指纹，摆出来的交付页认的就不是现在的代码。
// 三处各摆一次平常那一眼看漏的改动，低频的那一眼调到轮不上，走到交付页，看它认的是哪一份、查的评的又是哪一份。
// 冻结的那一份有私有引用；没人用的 A 那一份，引用要收走。
func TestPageNeverStandsOnStaleContent(t *testing.T) {
	fw, err := r5Fw()
	task.Must(err)
	for _, when := range []string{"冻结以前", "检查跑着", "评审跑着"} {
		t.Run(when, func(t *testing.T) {
			j := s4Judge(t)
			t.Cleanup(j.cancel)
			task.Self = fw // 检查的组长由 fw 来当
			s10Seat(j, proc.Self())
			task.Save(task.Dir+"judge.json", proc.Judge{Record: proc.Self(), Gen: "j1"})
			r5MS(t, `{"refresh":3600000,"poll":50}`)
			lab := t.TempDir()
			job := func(kind, result string) []string {
				return []string{"/bin/sh", "-c", `echo "$(cat code)" >> "$0/` + kind + `"; while test -e "$0/hold-` + kind + `"; do sleep 0.02; done; echo '` + result + `' > "$FW_OUT/result.json"`, lab}
			}
			task.Config.Check, task.Config.Review = job("check", `{"fails":[]}`), job("review", `{"open":[]}`)
			saw := func(kind string) []string { b, _ := os.ReadFile(lab + "/" + kind); return strings.Fields(string(b)) }
			until := func(what string, f func() bool) {
				t.Helper()
				for end := time.Now().Add(60 * time.Second); !f(); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("等不到%s：阶段 %q，停着 %v，等的是 %+v，%q %q", what, j.Stage, j.Held, j.Gate.Wait, j.Warning, j.Problem)
					}
					j.tick()
				}
			}
			task.Put(task.Config.Tree+"/code", []byte("A"), 0o600)
			v := j.snapshot()
			j.record("step", facts{Code: v.Code, Table: v.Table})
			task.Save(task.Mail("done/"+task.Num(j.Gate.Letter.ID)+".json"), map[string]any{"letter": j.Gate.Letter.ID, "how": "changed"})
			kind := map[string]string{"检查跑着": "check", "评审跑着": "review"}[when]
			if kind != "" {
				task.Put(lab+"/hold-"+kind, nil, 0o600)
				until(kind+" 跑起来", func() bool { return len(saw(kind)) != 0 })
			}
			r5Missed(t, j, "B", time.Unix(1700000000, 0))
			if kind != "" {
				task.Must(os.Remove(lab + "/hold-" + kind))
			}
			until("交付页", func() bool { return j.Gate.Wait != nil && j.Gate.Wait.Kind == "deliver" })
			page := j.Gate.Wait.Key.Code
			show := func(what string) string {
				out, _ := exec.Command("git", "-C", task.Config.Tree, "show", what+":code").Output()
				return string(out)
			}
			if got := show(page); got != "B" {
				t.Errorf("现在的代码是 B，交付页认的那一份是 %q", got)
			}
			for _, kind := range []string{"check", "review"} {
				if all := saw(kind); len(all) == 0 || all[len(all)-1] != "B" {
					t.Errorf("现在的代码是 B，%s 先后看到的是 %v", kind, all)
				}
			}
			// 这一处自己就该看出来，不靠后面哪一处补：冻结时已经是 B，检查一次都不该看到 A；检查跑着时变的，评审不该看到 A
			for _, kind := range map[string][]string{"冻结以前": {"check", "review"}, "检查跑着": {"review"}}[when] {
				if all := saw(kind); slices.Contains(all, "A") {
					t.Errorf("%s代码已经是 B，%s 先后看到的是 %v", when, kind, all)
				}
			}
			refs := func() (all []string) {
				out, _ := exec.Command("git", "-C", task.Config.Tree, "for-each-ref", "--format=%(refname)", "refs/fw/").Output()
				for _, ref := range strings.Fields(string(out)) {
					all = append(all, show(ref))
				}
				return
			}
			for end := time.Now().Add(10 * time.Second); slices.Contains(refs(), "A") && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				j.tick()
			}
			if all := refs(); !slices.Contains(all, "B") || slices.Contains(all, "A") {
				t.Errorf("交付页摆的是 B，私有引用里该有 B、不该还有没人用的 A，实际是 %q", all)
			}
		})
	}
}

// 一次决定里要用几处指纹，只从内容算一遍：大仓库上算一遍要好几秒。数的是内容真的读了几遍。
func TestOneDecisionReadsContentOnce(t *testing.T) {
	j := r5Page(t)
	rounds := r5Reads(t, j)
	if why := r5Ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}}); why != "" || !j.Gate.Done {
		t.Fatalf("没摆成要验的样子：代码没动，合并该收下：%q", why)
	}
	if n := rounds(); n != 1 {
		t.Errorf("一次合并把代码从内容算了 %d 遍，该是 1 遍", n)
	}
}

// 私有引用要在合并决定记下以前固定好：固定不下来，这一份随时会被 git 收走，不许说已经交付。
func TestMergeNeedsTheFrozenOneKept(t *testing.T) {
	j := r5Page(t)
	// 冻结的时候就建好了也算固定好：先拿掉，再让它从此写不进去
	refs, err := exec.Command("git", "-C", task.Config.Tree, "for-each-ref", "--format=%(refname)", "refs/fw/").Output()
	task.Must(err)
	for ref := range strings.FieldsSeq(string(refs)) {
		task.Must(exec.Command("git", "-C", task.Config.Tree, "update-ref", "-d", ref).Run())
	}
	r5Git(t, "update-ref", "echo 引用写不进去 >&2; exit 1")
	page := j.Gate.Wait.ID
	saveIn(task.Dir+"in/m.json", task.Message{Op: "merge", Args: []string{task.Num(page)}})
	for range 5 { // 可以拒绝，也可以放着再试；就是不能收下
		j.input(task.Files("in"))
		j.tick()
	}
	if j.Gate.Done {
		t.Error("交付的那一份没有固定下来，合并却收下了")
	}
}

// r5Git 换上一个假的 git：调到 when 里的子命令（几个用 | 隔开）时先做一件事，再交给真的 git。返回真的 git。
func r5Git(t *testing.T, when, first string) (real string) {
	t.Helper()
	real, err := exec.LookPath("git")
	task.Must(err)
	bin := t.TempDir()
	task.Put(bin+"/git", []byte("#!/bin/sh\ncase \" $* \" in *' "+strings.ReplaceAll(when, "|", " '*|*' ")+" '*) "+first+";; esac\nexec \""+real+"\" \"$@\"\n"), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return real
}

// 验过的是 A，按合并，最后从内容算的那一遍正在走，代码被改成 B（第五轮评审 G-F22）。
// 改在读到这个文件之前：读到的就是 B，只许拒绝、说代码变了。
func TestEditBeforeFinalReadIsRefused(t *testing.T) {
	j := r5Page(t)
	path := task.Config.Tree + "/code"
	r5Git(t, "update-index|add|hash-object", "printf B > \""+path+"\"") // 读内容的是这几个里的哪一个，由程序定
	why := r5Ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	if b, _ := os.ReadFile(path); string(b) != "B" {
		t.Fatalf("按合并以后一次内容也没再读：合并收下了=%v，文件还是 %q", j.Gate.Done, b)
	}
	if j.Gate.Done || why == "" {
		t.Errorf("读到的已经是 B，合并收下了=%v，答复 %q：只许拒绝、说为什么", j.Gate.Done, why)
	}
}

// 改在读完以后：这个空子关不掉（看完以后总可以再改），所以认冻结的那一份。可以拒绝；收下也行，
// 但现状里要点名交付的是哪一份、看得见工作目录后来又变了；并且用普通的 git 从飞轮的私有引用取出来，内容真的是 A。
func TestEditAfterFinalReadDeliversTheFrozenOne(t *testing.T) {
	j := r5Page(t)
	path := task.Config.Tree + "/code"
	git := r5Git(t, "write-tree", "printf B > \""+path+"\"")
	why := r5Ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}})
	if b, _ := os.ReadFile(path); string(b) != "B" {
		t.Fatalf("没摆成要验的样子：该已经改成 B，读到 %q", b)
	}
	if !j.Gate.Done {
		if why == "" {
			t.Fatal("没收下，也没说为什么")
		}
		return
	}
	for range 3 { // 收下以后再看几眼
		j.tick()
	}
	j.publish()
	b, err := os.ReadFile(task.Dir + "state.json")
	task.Must(err)
	var state struct{ Line, Warning, Problem string }
	task.Must(json.Unmarshal(b, &state))
	said := state.Line + "\n" + state.Warning + "\n" + state.Problem
	if !strings.Contains(said, "变") {
		t.Errorf("工作目录已经是 B，现状里没说后来又变了：%q", said)
	}
	out, err := exec.Command(git, "-C", task.Config.Tree, "for-each-ref", "--format=%(refname)", "refs/fw/").Output()
	task.Must(err)
	named := 0
	for _, ref := range strings.Fields(string(out)) {
		// 引用指着树还是指着包了一层的提交，点名用哪个号、还是直接写引用的名字，都行
		called := strings.Contains(said, ref)
		for _, what := range []string{ref, ref + "^{tree}"} {
			id, _ := exec.Command(git, "-C", task.Config.Tree, "rev-parse", "--verify", "-q", what).Output()
			called = called || len(id) > 7 && strings.Contains(said, string(id[:7]))
		}
		if !called {
			continue
		}
		named++
		if got, err := exec.Command(git, "-C", task.Config.Tree, "show", ref+":code").Output(); err != nil || string(got) != "A" {
			t.Errorf("现状点名交付的那一份，从 %s 取出来是 %q（%v），该是 A", ref, got, err)
		}
	}
	if named == 0 {
		t.Errorf("现状里点名的那一份，对不上任何一个私有引用；引用：%q；现状：%q", out, said)
	}
}

// 代码一直没动，合并收下以后现状里不许说“又变了”：一句永远挂着的话，和没说一样。
func TestQuietDeliveryDoesNotClaimAChange(t *testing.T) {
	j := r5Page(t)
	if why := r5Ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}}); why != "" || !j.Gate.Done {
		t.Fatalf("没摆成要验的样子：代码没动，合并该收下：%q", why)
	}
	for range 3 {
		j.tick()
	}
	j.publish()
	b, err := os.ReadFile(task.Dir + "state.json")
	task.Must(err)
	var state struct{ Line, Warning, Problem string }
	task.Must(json.Unmarshal(b, &state))
	if said := state.Line + "\n" + state.Warning + "\n" + state.Problem; strings.Contains(said, "变") {
		t.Errorf("工作目录一直是 A，现状却说变了：%q", said)
	}
}

// 删没人用的引用，要认准它还指着原来那一份才删：正要删的那一刻，它被改指到别的内容上了，就不能删。
// 删不掉只是没收拾干净，不能因此走不到新的交付页。
func TestRefIsDroppedOnlyIfStillTheOldOne(t *testing.T) {
	j := r5Page(t)
	t.Cleanup(j.cancel)
	fw, err := r5Fw()
	task.Must(err)
	task.Self = fw
	job := func(result string) []string {
		return []string{"/bin/sh", "-c", `echo '` + result + `' > "$FW_OUT/result.json"`}
	}
	task.Config.Check, task.Config.Review = job(`{"fails":[]}`), job(`{"open":[]}`)
	s10Seat(j, proc.Self())
	run := func(args ...string) string {
		out, _ := exec.Command("git", append([]string{"-C", task.Config.Tree}, args...)...).Output()
		return strings.TrimSpace(string(out))
	}
	c := exec.Command("git", "-C", task.Config.Tree, "mktree")
	c.Stdin = strings.NewReader("")
	b, err := c.Output()
	task.Must(err)
	other := strings.TrimSpace(string(b)) // 别的内容：一棵空的树
	var old []string
	for _, ref := range strings.Fields(run("for-each-ref", "--format=%(refname)", "refs/fw/")) {
		if run("show", ref+":code") == "A" {
			old = append(old, ref)
		}
	}
	if len(old) == 0 {
		t.Fatal("交付页摆的是 A，refs/fw/ 底下却没有它")
	}
	// 头一次要删它的时候，先把它改指过去；真的 git 办完，记下它还指着什么
	real, err := exec.LookPath("git")
	task.Must(err)
	bin, after := t.TempDir(), t.TempDir()+"/after"
	at := `"` + real + `" -C "` + task.Config.Tree + `" `
	script := "#!/bin/sh\nmoved=\nin=\ncase \" $* \" in *' update-ref '*)\n" +
		"case \" $* \" in *' --stdin '*) in=$(mktemp); cat > \"$in\";; esac\n" +
		"for ref in " + strings.Join(old, " ") + "; do\n" +
		"if test ! -e \"" + after + "\" && { case \" $* \" in *\" -d \"*\"$ref\"*|*\" --delete \"*\"$ref\"*) true;; *) test -n \"$in\" && tr '\\0' ' ' < \"$in\" | grep -q \"delete $ref\";; esac; }; then moved=$ref; " + at + "update-ref \"$ref\" " + other + "; fi\ndone;; esac\n" +
		"if test -n \"$in\"; then \"" + real + "\" \"$@\" < \"$in\"; else \"" + real + "\" \"$@\"; fi\ncode=$?\n" +
		"if test -n \"$moved\"; then " + at + "rev-parse -q --verify \"$moved\" > \"" + after + ".new\"; mv \"" + after + ".new\" \"" + after + "\"; fi\n" +
		"test -n \"$in\" && rm -f \"$in\"\nexit $code\n"
	task.Put(bin+"/git", []byte(script), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	task.Must(os.WriteFile(task.Config.Tree+"/code", []byte("BB"), 0o600))
	page := func() bool {
		w := j.Gate.Wait
		return w != nil && w.Kind == "deliver" && run("show", w.Key.Code+":code") == "BB"
	}
	tried := func() bool { _, err := os.Stat(after); return err == nil }
	for end := time.Now().Add(60 * time.Second); !page() || !tried(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			if page() && run("show", old[0]+":code") != "A" {
				t.Skip("换候选用的是同一个名字，用不着删")
			}
			t.Fatalf("六十秒了：新的交付页摆出来了=%v，删过旧引用=%v；%+v %q %q", page(), tried(), j.Gate.Wait, j.Warning, j.Problem)
		}
		j.tick()
	}
	if b, _ := os.ReadFile(after); strings.TrimSpace(string(b)) != other {
		t.Errorf("引用在删的那一刻已经改指 %s，还是被删了或者改了：现在是 %q", other, b)
	}
}

// 程序自己起的 git 不许留下后台的东西：另起会话的后代收不到，只能不让它起。
// 自动整理、后台维护、文件监视，都在命令行上关掉，使用者配了什么都不算。从头走到合并，每一条都看。
func TestOwnGitStartsNothingInTheBackground(t *testing.T) {
	must1(r5Fw()) // 先编好：go build 自己也会叫 git
	log := t.TempDir() + "/calls"
	r5Git(t, "", "")
	real, err := exec.LookPath("git")
	task.Must(err)
	task.Must(os.WriteFile(real, []byte(strings.Replace(string(must1(os.ReadFile(real))), "#!/bin/sh\n", "#!/bin/sh\necho \"$*\" >> \""+log+"\"\n", 1)), 0o700))
	j := r5Page(t)
	if why := r5Ask(t, j, "m.json", task.Message{Op: "merge", Args: []string{task.Num(j.Gate.Wait.ID)}}); why != "" {
		t.Fatalf("没摆成要验的样子：代码没动，合并该收下：%q", why)
	}
	missing, calls := map[string]string{}, 0
	for line := range strings.Lines(string(must1(os.ReadFile(log)))) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "init ") { // 摆场面的那一条
			continue
		}
		calls++
		for key, off := range map[string]string{"gc.auto": "0", "maintenance.auto": "0|false|no|off", "core.fsmonitor": "0|false|no|off"} {
			if !regexp.MustCompile(`(?i)-c `+regexp.QuoteMeta(key)+`=(`+off+`)( |$)`).MatchString(line) && missing[key] == "" {
				missing[key] = line
			}
		}
	}
	if calls < 5 {
		t.Fatalf("没摆成（不算程序不对）：从头走到合并只记到 %d 条 git", calls)
	}
	for key, line := range missing {
		t.Errorf("命令行上没有关掉 %s：git %s", key, line)
	}
}

func must1[T any](v T, err error) T { task.Must(err); return v }

// 平常那一眼可以晚一点看出来，不能永远看不出来：低频的内容核对到了，缓存看漏的改动要看出来，旧的交付页要撤掉。
func TestMissedEditIsFoundByContentRefresh(t *testing.T) {
	for what, c := range map[string]struct {
		next   string
		leaves bool // 交付页最后该撤
	}{
		"缓存看漏的": {"B", true}, "一眼就看得出的（对照）": {"BB", true}, "内容没变（对照）": {"A", false},
	} {
		t.Run(what, func(t *testing.T) {
			j := r5Page(t)
			s10Seat(j, proc.Self())
			task.Config.Check = []string{"/usr/bin/true"} // 撤页以后会去查
			t.Cleanup(j.cancel)
			r5MS(t, `{"refresh":300,"poll":50}`)
			page, rounds := j.Gate.Wait.ID, r5Reads(t, j)
			r5Missed(t, j, c.next, time.Unix(1700000000, 0))
			was := rounds()
			still := func() bool { return j.Gate.Wait != nil && j.Gate.Wait.Kind == "deliver" && j.Gate.Wait.ID == page }
			// 等的是它从内容核对过两遍，不是墙上过了几秒
			for end := time.Now().Add(15 * time.Second); still() && rounds() < was+2; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("核对间隔配成 0.3 秒，十五秒里只从内容核对了 %d 遍", rounds()-was)
				}
				j.tick()
			}
			for range 3 {
				j.tick()
			}
			if left := !still(); left != c.leaves {
				t.Errorf("从内容核对过了：旧交付页撤了=%v，该是 %v", left, c.leaves)
			}
		})
	}
}

// 低频核对只是多看一眼：它自己办不成，提醒一句，不停下来找人、不撤页；平常那一眼照样看得见改动。
func TestFailedContentRefreshOnlyWarns(t *testing.T) {
	j := r5Page(t)
	s10Seat(j, proc.Self())
	t.Cleanup(j.cancel)
	r5MS(t, `{"refresh":300,"poll":50}`)
	page, rounds := j.Gate.Wait.ID, r5Reads(t, j)
	was := rounds()
	// 读内容的那一步从此都失败；平常那一眼不读内容，不受影响
	script := strings.TrimSpace(r5Config(t, "filter.count.clean"))
	b, err := os.ReadFile(script)
	task.Must(err)
	task.Must(os.WriteFile(script, []byte(strings.Replace(string(b), "exec cat", "echo 读不出 >&2; exit 1", 1)), 0o700))
	task.Must(exec.Command("git", "-C", task.Config.Tree, "config", "filter.count.required", "true").Run())
	warned := false
	for end := time.Now().Add(30 * time.Second); rounds() == was || !warned; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("低频核对办不成，三十秒没有提醒：核对过=%v，%q", rounds() != was, j.Warning)
		}
		j.tick()
		warned = j.Warning != ""
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) { // 够它再失败好几回
		j.tick()
	}
	if w := j.Gate.Wait; j.Problem != "" || len(j.Held) != 0 || w == nil || w.ID != page {
		t.Errorf("只该提醒，却停下来了或者撤了页：%q，停着 %v，等的是 %+v", j.Problem, j.Held, w)
	}
}

// 没配 ms.refresh，就是一分钟核对一遍；刚为别的事从内容算过，重新数一分钟。
// 钟是拨的（testing/synctest）：外面的命令照常跑，程序一等，钟就直接走到头。
func TestContentRefreshEveryMinuteByDefault(t *testing.T) {
	j := r5Page(t) // 真的检查要按真的钟跑，在外面摆好
	today := time.Now().UnixNano()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Unix(0, today))) // 里面的钟从 2000 年起，先拨到今天，和文件的时间对得上
		s10Seat(j, proc.Self())
		defer j.cancel()
		rounds := r5Reads(t, j)
		again := func() time.Time { // 一秒看一眼，看到它又从内容算了一遍
			t.Helper()
			was, start := rounds(), time.Now()
			for rounds() == was {
				if time.Since(start) > 3*time.Minute {
					t.Fatalf("什么都没配，三分钟里一遍都没从内容核对：%q %q", j.Warning, j.Problem)
				}
				time.Sleep(time.Second)
				j.tick()
			}
			return time.Now()
		}
		minute := func(what string, took time.Duration) {
			t.Helper()
			if took < 58*time.Second || took > 65*time.Second {
				t.Errorf("%s，隔了 %v 才再核对一遍，该是一分钟", what, took)
			}
		}
		from := again()
		to := again()
		minute("什么都没做", to.Sub(from))
		for range 40 {
			time.Sleep(time.Second)
			j.tick()
		}
		was := rounds()
		if why := r5Ask(t, j, "m.json", task.Message{Op: "rework", Args: []string{task.Num(j.Gate.Wait.ID), "表头再改改"}}); why != "" || rounds() == was {
			t.Fatalf("没摆成要验的样子：代码没动，返工该收下，也该从内容算过一遍（%d 遍）：%q", rounds()-was, why)
		}
		from = time.Now()
		minute("刚为返工从内容算过", again().Sub(from))
	})
}

// r5MS 配几样期限，这一条测完还回去：后面的测试要认默认的。
func r5MS(t *testing.T, ms string) {
	t.Helper()
	was := task.Config.MS
	t.Cleanup(func() { task.Config.MS = was })
	task.Must(json.Unmarshal([]byte(`{"ms":`+ms+`}`), &task.Config))
}

func r5Config(t *testing.T, key string) string {
	t.Helper()
	b, err := exec.Command("git", "-C", task.Config.Tree, "config", key).Output()
	task.Must(err)
	return string(b)
}
