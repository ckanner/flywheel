package e2e

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// 把外圈的程序改坏几处，看上面那些捣乱抓不抓得住。抓不住，说明核对是摆设。
// letter_version 是小模型 50 条规则里的一条，别的 49 条在 internal/gate，落在读文件的这一层。
type mutant struct {
	name, file, old, new, test string
	also                       [2]string // 还要一起改的另一处；在别的文件里的，头一行写那个文件
	// 抓到它的必须是这一条核对，别的失败不算。有四处改坏的后果就是“该停的没停、该走的走不下去”，
	// 只能靠等那一个具体的状态等不到来抓；原版在同样的环境里先跑一遍是过的
	expect string
}

var runtimeMutants = []mutant{
	{"letter_version：问题按交出来的时候算，不按信上写的版本算", "cmd/fw/events.go", `Question{Contract: q.Contract}`, `Question{Contract: g.Contract}`, "Test10QuestionFromOldContract", [2]string{}, "拿旧约定下的问题来问你了"},
	{"会话正忙就拿半截代码去问裁判", "cmd/fw/judge.go", `if s.Turn == "" {`, `if true {`, "Test02FirstKnockArrivesWhileSecondOnTheWay",
		[2]string{"if !j.look(\"对话记录\", readChat) || s.Turn != \"\" {\n\t\t\treturn\n\t\t}", "if !j.look(\"对话记录\", readChat) {\n\t\t\treturn\n\t\t}"}, "会话还忙着（回执写好了）"},
	{"会话正忙就读半截代码", "cmd/fw/judge.go", `if s.Turn == "" {`, `if true {`, "TestLateKnockWhileWriting",
		[2]string{"if !j.look(\"对话记录\", readChat) || s.Turn != \"\" {\n\t\t\treturn\n\t\t}", "if !j.look(\"对话记录\", readChat) {\n\t\t\treturn\n\t\t}"}, "忙时读了半截代码或作废信件"},
	{"一轮开始时不先核对信过没过期", "cmd/fw/judge.go", `if closing || opening {`, `if (closing || opening) && false {`, "Test04QueuedKnockRightAfterEdit", [2]string{}, "还是有效的"},
	{"停下时不看代码", "cmd/fw/judge.go", `closing = j.Turn != "" && ((m.Op == "stop" && j.sameTurn(`, `closing = j.Turn != "" && ((false && m.Op == "stop" && j.sameTurn(`, "Test04SlowStartHook", [2]string{}, "代码已经变了，读到的"},
	{"停下的钩子不看是哪一轮的", "cmd/fw/session.go", "\t\t\tif s.Turn != \"\" && curKey() == k {\n\t\t\t\tvar q", "\t\t\tif s.Turn != \"\" {\n\t\t\t\tvar q", "Test06LateStopDuringNextTurn", [2]string{"\t\t\tif s.Closed[k] {\n\t\t\t\tbreak\n", "\t\t\tif false {\n\t\t\t\tbreak\n"}, "一共该办两封信"},
	{"检查直接在工作树里跑，不用副本", "cmd/fw/jobs.go", `proc.Start(s.Stage, cmd, tree, out, env, j.jobKey()...)`, `proc.Start(s.Stage, cmd, c.Tree, out, env, j.jobKey()...)`, "Test07CodeChangesWhileChecking", [2]string{}, "查到一半，副本被改了"},
	{"写不出合格的结果也收", "cmd/fw/jobs.go", "func (r result) check(stage string) error {\n", "func (r result) check(stage string) error {\n\tif stage != \"\" {\n\t\treturn nil\n\t}\n", "Test36BrokenCheck", [2]string{}, "等不到：停下来找你"},
	{"换会话时不关旧的", "cmd/fw/judge.go", `r.Terminate(end); err != nil`, `error(nil); err != nil`, "Test32NoProgress", [2]string{}, "等不到：在等 "},
	{"锁漏给了子进程", "cmd/fw/main.go", `unix.CloseOnExec(3)`, `_ = unix.CloseOnExec`, "Test13BothKilled", [2]string{}, "run.lock 漏给了子进程"},
	{"挂着等的钩子越攒越多", "internal/hook/hook.go", "\tif old != \"\" {\n\t\ttask.Remove(old)\n\t}\n", "\t_ = old\n", "TestOnlyLastHookWaits", [2]string{}, "上一轮的钩子一直没退"},
	{"父的没了，裁判接着跑", "cmd/fw/main.go", "\t\tproc.WatchParent()\n", "", "Test12OnlyParentKilled", [2]string{}, "等不到：裁判发现父的没了"},
	// 第一轮返工改的
	{"检查没过只比编号，不比错在哪", "cmd/fw/jobs.go", `i.ID += "\x00" + checkIdentity(i, readings)`, `_ = i.Text`, "TestP03SameCheckNewError", [2]string{}, "新开了 2 个会话"},
	{"客户端起不来就一直重开", "cmd/fw/events.go", `if seat.Early >= 3 {`, `if false {`, "TestP02ClientDiesAtStart", [2]string{}, "等不到：停下来找你"},
	{"接过上一件事留下的信箱", "internal/proc/mailbox.go", `m.Box, m.Issue = "有信", "有通信文件，却没有信箱登记。"`, `m.Box = "空的"`, "TestP01LeftoverReceipt", [2]string{}, "等不到：停在信箱上"},
	{"环境不清就交给检查和客户端", "internal/hook/seat.go", `strings.HasPrefix(k, "FW_")`, `true`, "TestP06JobEnvironment", [2]string{}, "拿到了"},
	// 第二轮返工改的
	// 停止现在自己就会说“没停成：组长仍在运行”（退出 4），走不到数漏了几组那一步：在更早的地方不过，不是漏了
	{"整组只杀一次，不看收没收干净", "internal/task/proc.go", "\t\tcause = err\n", "\t\treturn err\n", "TestBusyStop", [2]string{}, "仍在运行"},
	{"整组只杀一次，暂停时", "internal/task/proc.go", "\t\tcause = err\n", "\t\treturn err\n", "TestSignalsThatComeTooLate/暂停", [2]string{}, "没赶上就不收了"},
	{"整组只杀一次，正常跑完时", "internal/task/proc.go", "\t\tcause = err\n", "\t\treturn err\n", "TestSignalsThatComeTooLate/正常跑完", [2]string{}, "没赶上就不收了"},
	{"整组只杀一次，改代码时", "internal/task/proc.go", "\t\tcause = err\n", "\t\treturn err\n", "TestSignalsThatComeTooLate/改代码", [2]string{}, "没赶上就不收了"},
	{"整组只杀一次，额度用完时", "internal/task/proc.go", "\t\tcause = err\n", "\t\treturn err\n", "TestSignalsThatComeTooLate/额度用完", [2]string{}, "没赶上就不收了"},
	{"组长死了，组里剩下的就不收了", "internal/task/proc.go", "\tif group {\n", "\tif group && !r.Alive() {\n\t\treturn nil\n\t}\n\tif group {\n", "TestBusyClientKilled", [2]string{}, "结束以后组里还有活着的"},
	{"裁判没了，检查没人管", "internal/proc/job.go", "\t\tos.Stdin.Read(make([]byte, 1))\n\t\tclose(disconnected)\n", "", "TestBusyBothKilled", [2]string{}, "结束以后组里还有活着的"},
	{"“起不来”不看活了多久", "internal/proc/guard.go", `const startupWindow = 3 * time.Second`, `const startupWindow = time.Hour`, "TestHealthyClientReopened", [2]string{}, "被停成了 [startup]"},
	{"没登记就退的不算起不来", "cmd/fw/judge.go", "\t\tif exited {\n\t\t\tm := nowMoment()\n\t\t\tvar why string\n", "\t\tif exited && c.SeatGen.Matches(seat.Gen) {\n\t\t\tm := nowMoment()\n\t\t\tvar why string\n", "TestP02SeatCannotRegister", [2]string{}, "等不到：停下来找你"},
	{"三种进程的输出丢掉", "internal/proc/output.go", "\tcmd.Stdout, cmd.Stderr = f, f\n", "", "TestCrashOutputKept", [2]string{}, "它自己的那份输出里找不到报错"},
	{"检查命令的输出没有上限", "internal/proc/output.go", `const logLimit = 1 << 20`, `const logLimit = 1 << 24`, "TestCommandOutputKept", [2]string{}, "没有截住"},
	{"检查命令的输出留了开头、丢了最后", "internal/proc/output.go", `buf = append(buf[n:], buf[:n]...)`, `_ = n`, "TestCommandOutputKept", [2]string{}, "最后一行没留住"},
	{"检查命令写文件也受那个上限管", "internal/proc/output.go", "\ttask.Must(unix.Setrlimit(unix.RLIMIT_FSIZE, &old))\n\tdefer", "\tdefer", "TestCommandWritesBigFiles", [2]string{}, "等不到：文件写全了"},
	{"活过启动期的凭据不留", "internal/proc/guard.go", "\t\t\t\t\t\ttask.Save(SeatPath(role, owner.Launch), c)\n", "", "TestHealthyWhileJudgeAway", [2]string{}, "被停成了 [startup]"},
	{"叫醒到一半被杀，当成你自己关的", "internal/host/open.go", `!force && !p.Unsettled() && `, `!force && `, "TestKilledWhileWaking", [2]string{}, "等不到：裁判又起来了"},
	{"组号给别人用了也照杀", "internal/task/proc.go", `now.Born != 0 && now.Born != r.Born`, `now.Born < 0`, "TestSweepSparesStrangers", [2]string{}, "杀了别人的进程"},
	{"开机之前的登记也照杀", "internal/task/proc.go", `r.Born <= bootTime()+int64(time.Second)`, `false`, "TestSweepSparesGroupsAfterReboot", [2]string{}, "杀了现在别人的进程"},
	// 第三轮返工改的
	// 换代之前结旧的一轮，只该有 replaceSeat 这一处守着“两眼之间”。clients() 里另有一块也会结（C-F10，等写程序的删），
	// 它在的时候单去掉这一处看不出来，一起去掉；它删了，twice 就是空的，这一处照样对得上
	{"死在两眼之间，旧的那一轮不结", "cmd/fw/judge.go", "\t\tj.transcript(j.currentView())\n\t\tj.timeout()\n\t\tif j.pauseBeforeDispatch()", "\t\tif j.pauseBeforeDispatch()", "TestR1ClientDiesBetweenTwoLooks",
		[2]string{"\t\t\tif role == \"dev\" && s.Turn != \"\" {\n\t\t\t\tif j.mailBlind() {", "\t\t\tif false {\n\t\t\t\tif j.mailBlind() {"}, "旧的那一轮还挂着，就起了新的客户端"},
	{"报了开始就算启动成功", "cmd/fw/session.go", "\t\thad := s.Turn != \"\"\n", "\t\thad := s.Turn != \"\"\n\t\tif d := s.Seats[\"dev\"]; d != nil {\n\t\t\td.Early = 0\n\t\t}\n", "TestR2DiesRightAfterStart/dev", [2]string{}, "还没停"},
	{"规划报了开始就算启动成功", "cmd/fw/events.go", "\t\t\t\tj.PlanThread = m.Session\n", "\t\t\t\tj.PlanThread = m.Session\n\t\tif s := j.Seats[\"plan\"]; s != nil && m.Turn != \"\" {\n\t\t\ts.Early = 0\n\t\t}\n", "TestR2DiesRightAfterStart/plan", [2]string{}, "还没停"},
	{"迟到的敲门不看现在的代码", "cmd/fw/judge.go", `j.Gate.Letter.State != "done" && j.Gate.Letter.State != "void"`, `j.Gate.Letter.State == "knocked"`, "TestLateKnockAfterCodeChanged", [2]string{}, "照旧代码写的那封信却是"},
	{"组长不在就当是自己的组", "internal/task/proc.go", `err == nil && sid != r.PID`, `err == nil && sid < 0`, "TestSweepSparesLeaderlessStrangers", [2]string{}, "被当成自己的杀了"},
	{"组长不在就当是别人的组", "internal/task/proc.go", `err == nil && sid != r.PID`, `err == nil && sid > 0`, "TestR4LeftoversAfterEverythingKilled", [2]string{}, "剩下的那一组收干净"},
	{"没放行过的登记留着", "internal/proc/job.go", "\ttask.Remove(path)\n", "\tif r.Phase != \"ready\" {\n\t\ttask.Remove(path)\n\t}\n", "TestUnreleasedJobLeavesNoRecord", [2]string{}, "没放行过的登记还留着"},
	{"收不动也一直收", "internal/task/proc.go", `if (attempted || err != nil) && time.Now().After(end) {
			return fmt.Errorf("组`, `if end.IsZero() {
			return fmt.Errorf("组`, "TestR5GroupThatWillNotDie", [2]string{}, "暂停：二十秒了还没停下来重新说"},
	{"收不动，照样删了登记", "internal/proc/proc.go", "\tif err := r.Kill(true, end); err != nil {\n\t\treturn err\n\t}\n\ttask.Remove(path)\n\treturn nil\n", "\terr := r.Kill(true, end)\n\ttask.Remove(path)\n\treturn err\n", "TestR5GroupThatWillNotDie", [2]string{}, "客户端退了：二十秒了还没停下来重新说"},
	{"检查收不动，照样删了登记", "internal/proc/job.go", "\t\t\t\treport(fmt.Errorf(\"%s：%w\", path, errors.Join(lockErr, err)))\n", "\t\t\t\ttask.Remove(path)\n\t\t\t\treport(fmt.Errorf(\"%s：%w\", path, errors.Join(lockErr, err)))\n", "TestR5GroupThatWillNotDie", [2]string{}, "没收干净，登记却有 0 份"},
	{"停妥了没有，不等收完就答", "cmd/fw/jobs.go", "\t\tj.report(\"jobs\", proc.StopJobs(j.job, end))\n", "\t\tj.record(\"stopped\", facts{})\n\t\tj.report(\"jobs\", proc.StopJobs(j.job, end))\n", "TestR5GroupThatWillNotDie", [2]string{}, "停的时候收不动，停止答的是退出"},
	{"父进程重起裁判以前不按登记收", "internal/proc/supervisor.go", "\t\t\tjobs, seats := Sweep(time.Now().Add(ExitWait))\n\t\t\ttask.Must(errors.Join(jobs, seats))\n", "", "TestStopWhileHeldDoesNothingElse", [2]string{}, "等不到：连着失败三次"},
	{"等组锁没有期限", "internal/proc/guard.go", `min(ExitWait, time.Until(end))`, `time.Hour`, "TestPauseAnsweredWhileGroupLockHeld", [2]string{}, "裁判卡在等组锁上"},
	{"信里多行的原话压成一行", "internal/hook/hook.go", `strings.ReplaceAll(desc, "\n", "\n  ")`, `strings.ReplaceAll(desc, "\n", " ")`, "TestR6ExactWords", [2]string{}, "信里送到的是"},
	{"按合并的那个被杀了，裁判自己当它合并成了", "cmd/fw/judge.go", "\t\tdue := len(paths) > 0 ||", "\t\tif _, e := os.Stat(task.Home + \"/killed\"); e == nil && len(paths) == 0 && j.h != nil && j.Gate.Wait != nil && j.Gate.Wait.Kind == \"deliver\" && !j.Gate.Done {\n\t\t\tj.Gate.Done = true\n\t\t\tj.publish()\n\t\t}\n\t\tdue := len(paths) > 0 ||", "TestMergeKilledBeforeItIsPosted", [2]string{}, "没有一下答复成了"},
	{"没点头的返工，合并时替你点了", "cmd/fw/control.go", "\tcase \"merge\":\n", "\tcase \"merge\":\n\t\tfor r := range g.Rework {\n\t\t\tg.Ack(id, r, w)\n\t\t}\n", "TestKillLongWay", [2]string{}, "还没点头，合并就收下了"},
	{"待关的旧格不算", "internal/host/pane.go", `visible = h.hasBlock(ctx, p.Block)
	}`, `visible = p.Phase == "ready" && h.hasBlock(ctx, p.Block)
	}`, "TestWakeLeavesNoSecondPane/moved", [2]string{}, "旧格没关就开了新的"},
	// 第五轮返工改的：谁能起、连哪个 Rex
	{"过期的开格编号照样起", "internal/proc/proc.go", "\t\tif !Starting(\"run\", 0, g) {\n\t\t\ttask.ExpiredPane()\n\t\t}\n", "\t\tStarting(\"run\", 0, g)\n", "TestRunOfAnEarlierPaneWritesNothing", [2]string{}, "过期的编号，没说该怎么办"},
	{"拿到运行锁以后不再核对", "internal/proc/proc.go", "} else if current() {\n\t\tsupervise(lock, stop, screen)", "} else if true || current() {\n\t\tsupervise(lock, stop, screen)", "TestRunReplacedWhileWaitingForTheLock", [2]string{}, "它还接手了"},
	{"开格的命令不带编号", "internal/host/open.go", `append(cmd, string(p.Gen))...`, `cmd...`, "TestTaskUsesTheServerItWasOpenedOn", [2]string{}, "开不了：1 开窗后等待"},
	{"没登记服务也照样连", "internal/host/pane.go", `h.Mode == "" || h.Mode != "none" && h.Server == ""`, `h.Mode == ""`, "TestTaskUsesTheServerItWasOpenedOn", [2]string{"internal/host/rex.go\n" + `if h.Server == "" {`, `if false {`}, "记下的服务是空的"},
	{"叫 rex 时不写明连哪个", "internal/host/rex.go", `c.Env = append(task.ChildEnv(false), "REX_SERVER="+h.Server)`, `c.Env = os.Environ()`, "TestTaskUsesTheServerItWasOpenedOn", [2]string{}, "没指明场地自己的服务"},
	// 看停妥没有的有好几道，拆一道还有下一道。这里让它们一起看不见
	{"停了以后格子回来照样起", "internal/proc/supervisor.go", `return err == nil && s.StopComplete, err`, `return false, err`, "TestStoppedTaskStaysStoppedWhenRexReturns", [2]string{}, "停掉的事，格子回来以后又动了任务目录"},
	{"停止也走普通叫醒", "internal/hook/wake.go", `if d.Stop {`, `if d.Stop && false {`, "TestStopDoesNotQueueBehindAStuckWake", [2]string{}, "停止排在前一趟叫醒后面"},
	{"停机以前还先核对 Rex 的登记", "cmd/fw/main.go", `task.FixedTree != "" && len(status.Stops) == 0 {`, `task.FixedTree != "" {`, "TestStopAndReleaseAreNotStoppedByTheAddress", [2]string{}, "停止未能确认，清理可能未完成：核对 host.json"},
	{"一格关不掉就不管别的格", "internal/host/pane.go", "\t\tif closePanes {\n\t\t\tkeep := r\n", "\t\tif closePanes && len(left) == 0 {\n\t\t\tkeep := r\n", "TestCloseStoppedSaysWhichPanesAreLeft", [2]string{}, "wheel 没关掉，或者关到一半被杀了"},
	{"父进程没退完就关格", "internal/host/pane.go", `err := proc.WaitStopped(end)`, `var err error`, "TestWhatIsLeftAfterStop", [2]string{}, "关了=true，该是 false"},
	{"关格不等开格的放手", "internal/host/pane.go", `else if lock, e := proc.Lock(task.Dir+"host.lock", end); e != nil {`, `else if lock, e := proc.Lock(task.Dir+"没人用的锁", end); e != nil {`, "TestCloseStoppedWaitsForTheOpener", [2]string{}, "该关新的那一格"},
	{"等回执的那一格不管", "internal/host/pane.go", `if p.Block != "" || p.awaitingReceipt() {`, `if p.Block != "" {`, "TestWhatIsLeftAfterStop", [2]string{}, "editor 关了=false，该是 true"},
	{"迟到的回执不读", "internal/host/pane.go", "if !p.resolve(h, role, false, false) {\n\t\t\treturn\n\t\t}\n\t\tp = h.Panes[role]\n\t}\n\t// 上一条", "return\n\t}\n\t// 上一条", "TestWhatIsLeftAfterStop", [2]string{}, "editor 关了=false，该是 true"},
	{"停妥了的复制品按停止不拒绝", "cmd/fw/main.go", `(!stopped || errors.Is(err, proc.ErrCopy))`, `!stopped`, "TestEveryWayToStop/25_停妥了、格子还在，在复制品里再停", [2]string{}, "按停止，退出 0"},
	{"不是飞轮开的那一格不说", "internal/host/pane.go", `notes = append(notes, using+" 不是飞轮开的，飞轮不关"+r.Other)`, `_ = r.Other`, "TestWhatIsLeftAfterStop", [2]string{}, "没说"},
	{"关格的跟着客户端一起没了", "cmd/fw/main.go", `c.SysProcAttr = &unix.SysProcAttr{Setsid: true}`, `c.SysProcAttr = &unix.SysProcAttr{}`, "TestEveryWayToStop/23_在自己的客户端里敲", [2]string{}, "没人再按，两格也关了"},
	{"环境里写的服务顶掉记下的", "internal/host/rex.go", "\t\ttask.Check(err)\n\t}\n\treturn &h", "\t\ttask.Check(err)\n\t}\n\th.Server = cmp.Or(serverPath(os.Getenv(\"REX_SERVER\")), h.Server)\n\treturn &h", "TestOnlyOpenReadsTheEnvironment", [2]string{}, `终端里写着 ["REX_SERVER=`},
	{"别的格子里也照样起", "internal/host/rex.go", `if id != "" && id != block {`, `if false && id != block {`, "TestCopiedCommandLineDoesNotStart", [2]string{}, "40 秒没返回，在前台跑起来了"},
	{"回执还没落定就不起了", "internal/host/rex.go", `os.O_RDONLY, time.Now().Add(task.RexWait())`, `os.O_RDONLY, time.Time{}`, "TestPaneWaitsForItsReceipt", [2]string{}, "等不到：run 那一格等在自己的回执上 或者 开不了"},
	{"认格子不看停妥了没有", "internal/host/rex.go", "\tif proc.StopComplete() {\n\t\ttask.Check(errors.New(proc.Stopped))\n\t}\n\tvar id string", "\tvar id string", "TestPaneWaitingWhenTheTaskStops", [2]string{}, "停妥了的事，等到回执又动了任务目录"},
	{"话里不写是哪个数据目录", "internal/task/dir.go", `cmd := "FW_HOME=" + ShellArg(home) + " fw ctl " + op`, `cmd := "fw ctl " + op`, "TestEveryCommandWeSuggestWorks/信箱改不了名，这时停/普通终端", [2]string{}, `写明数据目录的只有 0 条`},
	{"叫人去停正在干活的别人", "cmd/fw/mailbox.go", `case !over && m.There == "在":`, `case false:`, "TestSuggestedCommandsWork", [2]string{"case !over && m.There == \"合并\":", "case !over && (m.There == \"合并\" || m.There == \"在\"):"}, "正在干活，不许叫人去停它"},
	{"信箱是别人的，还去翻它的客户端", "internal/proc/mailbox.go", `(m.CanTouch() || m.Unnamed()) {`, `true {`, "TestEvidenceOnlyStatesFacts", [2]string{}, "却提起它的客户端"},
	{"停止的流水存整句", "cmd/fw/jobs.go", `j.record("stopped", mailTrouble{m, v}.facts())`, `j.record("stopped", facts{Problem: mailReason(m, v)})`, "TestStoppedThenMovedNamesTheNewPlace", [2]string{}, "记进了流水"},
	{"信箱的流水存整句", "cmd/fw/mailbox.go", `j.record("mailbox", d)`, `j.record("mailbox", facts{Mail: d.Mail, ID: mailReason(m, v)})`, "TestMailboxTroubleEndsWithACommand", [2]string{}, "流水里只记事实"},
	{"不叫人关旧客户端", "cmd/fw/mailbox.go", `why += "请关掉旧客户端。"`, ``, "TestSuggestedCommandsWork", [2]string{}, "没叫人先关掉还开着的客户端"},
	{"没确认那一件不用了，就叫人放开", "cmd/fw/mailbox.go", `why += "请先确认原任务不再使用这个信箱。"`, ``, "TestSuggestedCommandsWork", [2]string{}, "没请人先确认"},
	{"现状里不补命令", "cmd/fw/state.go", `result.ReleaseWarning = mailDisplay(result.State, result.ReleaseWarning)`, ``, "TestStoppedThenMovedNamesTheNewPlace", [2]string{}, "该叫人敲"},
	{"回执认不出，也不看这一代上次在哪一格", "internal/host/rex.go", `id = first.Block`, ``, "TestCheckBlock", [2]string{}, "该是"},
	{"起动登记坏了当没有", "internal/host/rex.go", `err != nil && !os.IsNotExist(err)`, `false`, "TestCheckBlock", [2]string{}, "该是"},
	{"查不清的那一件也当成不在干活", "internal/proc/mailbox.go", `[]string{"停完", "没了", "空了", "换号"}, s.There)`, `[]string{"停完", "没了", "空了", "换号", "查不清", "链接"}, s.There)`, "TestSuggestedCommandsWork", [2]string{}, "提都不提它的客户端"},
	{"编号文件坏了，不先看是不是复制品", "internal/task/dir.go", `(Role != "ctl" || op == "open") && `, ``, "TestCopyWithoutItsNumberIsStillACopy", [2]string{}, "的复制品："},
	{"停妥了还先怪 host.json", "cmd/fw/main.go", `err != nil && (!stopped || errors.Is(err, proc.ErrCopy))`, `err != nil`, "TestStoppedAnswersEveryCommand", [2]string{}, "该答任务已停止"},
	{"相对的服务地址原样记下", "internal/host/rex.go", `return absolute(address)`, `return address`, "TestRelativeServerIsRecordedInFull", [2]string{}, "记的是"},
	{"没写成，临时文件留着", "internal/task/task.go", `if tmp != "" {`, `if false {`, "TestFailedWriteLeavesNoTempFile", [2]string{}, "留下了临时文件"},
	{"旧的 Rex 服务也照样开", "internal/host/rex.go", `if *status.Revision < 64 {`, `if *status.Revision < 0 {`, "TestOpenNeedsNewEnoughRex", [2]string{}, "话里没有“太旧”"},
	{"停机专用的不退", "internal/proc/supervisor.go", `if stopOnly || !task.Current() {`, `if !task.Current() {`, "TestFailedStopLeavesNoOneBehind", [2]string{}, "只管停机的"},
	{"裁判存盘不比较", "internal/host/rex.go", `if string(task.JSON(Load())) != h.saved {`, `if false {`, "TestStaleRegistrationIsNotWrittenBack", [2]string{}, "拿旧登记存盘"},
	{"开格之前不看停没停", "internal/host/open.go", "\t\tcheck(p)\n\t\t_, failed", "\t\t_, failed", "TestBlockedOpenLeavesNoUnknownPane", [2]string{}, "Rex 收到的是"},
	{"开格、叫醒都不看停没停", "internal/host/open.go", "func CheckOpening() {\n", "func CheckOpening() {\n\tif task.ID != \"\" {\n\t\treturn\n\t}\n", "TestNoPaneOpensWhileStopping", [2]string{}, "正在停止，开格答的是"},
	{"停机专用的当成普通父进程", "internal/host/open.go", `for !r.StopOnly && r.Exit`, `for r.Exit`, "TestWakeDoesNotMistakeTheStopperForARun", [2]string{}, "找回没有开飞轮那一格"},
	{"拦下的那一次开格照样算没确认", "internal/host/open.go", `p.Phase = "closed"`, `p.Phase = "opening"`, "TestBlockedOpenLeavesNoUnknownPane", [2]string{}, "停完说的是"},
	{"现状读不了就当没停妥", "internal/proc/supervisor.go", `return err == nil && s.StopComplete, err`, `return err == nil && s.StopComplete, nil`, "TestUnknownStopDoesNotReviveTheTask", [2]string{}, "该说到 state.json"},
	{"拿到运行锁不看停妥没有", "internal/proc/proc.go", "\tif done {\n", "\tif done && false {\n", "TestQueuedRunDoesNotReviveAStoppedTask", [2]string{}, "一声没说"},
	{"停不成也记进故障次数", "internal/proc/supervisor.go", `s.reg.StopFailed = stopNote{Phase: phase, Reason: err.Error(), At: task.Now()}`, "s.reg.StopFailed = stopNote{Phase: phase, Reason: err.Error(), At: task.Now()}\n\ts.f.Count++\n\ts.save(\"failure.json\", s.f)", "TestStopLeavesTheFailureRecordAlone", [2]string{}, "failure.json 变了"},
	{"Rex 的报错接在叫它的人身上", "internal/task/command.go", `c.Stderr = diag`, `c.Stderr = &boundedOutput{left: 64 << 10, cancel: func() {}}`, "TestRexCommandOutlivesItsCaller", [2]string{}, "等不到：那一格还是"},
	// 这三处现在就是对的，看着别让它坏回去
	{"排在停止后面的，拿到锁不看停妥没有", "internal/proc/proc.go", "\tif done {\n", "\tif done && false {\n", "TestRunQueuedBehindAStopStartsNothing", [2]string{}, "已经停妥了，它"},
	{"信箱的流水里记的是话", "cmd/fw/mailbox.go", "\treturn facts{Mail: &t}\n", "\tt.Issue = mailReason(t.MailEvidence, t.Kind)\n\treturn facts{Mail: &t}\n", "TestMailboxEventsHoldOnlyFacts", [2]string{}, "流水里记了叫人做什么"},
	{"铺副本的 git 有一眼读不了就崩掉", "internal/task/tree.go", `Check(fmt.Errorf("git %s %s：%w", args[0], Config.Tree, err))`, `panic(fmt.Errorf("git %s %s：%w", args[0], Config.Tree, err))`, "TestFrozenCopyLooksAgain", [2]string{}, "只是一眼读不了，却 或者 程序自己崩过"},
	// 下面这几处改坏的是测试自己：守着放过名单的、凭什么算整轮看过、怎么叫停卡住的。放松了，要有一条会响
	{"放过的名单多一处", "internal/e2e/arranged_test.go", "var unreached = []unreachedPlace{\n", "var unreached = []unreachedPlace{\n\t{\"event\", \"func judge(\", `status.Enter(\"收件\")`, \"hook.stop\", []string{\"TestKillWhileStopHookReadsEnd\"}},\n", "TestOnlyTheListIsSpared", [2]string{}, "名单上有 3 处，最多 2 处"},
	{"不在名单上的，摆出来的用例杀过也放过", "internal/e2e/arranged_test.go", "\tif i < 0 {\n\t\treturn \"\"\n\t}\n", "\tif i < 0 {\n\t\tfor _, a := range arranged {\n\t\t\tref := arrangedReference(t, door, host(), a.name, a.setup, a.targets)\n\t\t\tfor _, p := range a.targets(ref.all) {\n\t\t\t\tif at := byInstance(ref.all)[p.inst][p.n-1].place; codeOf(p.inst, at) == codeOf(inst, place) {\n\t\t\t\t\treturn a.name\n\t\t\t\t}\n\t\t\t}\n\t\t}\n\t\treturn \"\"\n\t}\n", "TestOnlyTheListIsSpared", [2]string{}, "不在名单上，只是摆出来的用例"},
	{"名单写成了总入口", "internal/e2e/arranged_test.go", "{\"write\", \"func judge(\", `status.Enter(\"收件\")`, \"session.step\"", "{\"write\", \"func judge(\", `j.tick()`, \"gate.check\"", "TestOnlyTheListIsSpared", [2]string{}, "处代码，只许一处"},
	{"杀在别的局面上也算杀到了那一处", "internal/e2e/arranged_test.go", "case k.Inst != inst || k.Place != place:", "case k.Inst != inst || codeOf(k.Inst, k.Place) != codeOf(inst, place):", "TestKillMustHitTheListedSpot", [2]string{}, "同上，没说是头一次"},
	{"要后面的轮次，挑落点却不分轮次", "internal/e2e/arranged_test.go", `"<review.result"); seen != later {`, `"<review.result"); false {`, "TestKillWhileLaterStopHookReadsEnd", [2]string{}, "还是没在要的那一轮杀到"},
	{"看见锁开着就算整轮看过", "internal/e2e/chaos_test.go", `return out >= at`, `return out >= at || true`, "TestFullLookWaitsForTheLookToEnd", [2]string{}, "一轮也没走完，就算整轮看过了"},
	{"一律发 SIGQUIT", "internal/e2e/lab_test.go", `if k.Proc.P_sigcatch&(1<<(unix.SIGQUIT-1)) != 0 {`, `if k != nil {`, "TestQuitLeavesNoCrashReport", [2]string{}, "发的信号它不理"},
	{"列不出来当成一格都没有", "internal/host/rex.go", `!= nil || rows == nil {`, `!= nil {`, "TestIncompletePaneLists", [2]string{}, "列表是 null：报错 <nil>"},
	{"起稳也算早退，办完了信也停", "cmd/fw/events.go", `if e.Kind == "healthy" {`, `if false {`, "TestClientReopensWithProgressKeepGoing", [2]string{}, "每次之间都办完了一封信"},
	{"等信的钩子写不进去，不说是哪个文件", "internal/hook/hook.go", "\ttask.Save(p, w)\n", "\tif proc.Protect(func() { task.Save(p, w) }) != nil {\n\t\tfmt.Fprintln(os.Stderr, \"等信的登记写不进去\")\n\t\tos.Exit(1)\n\t}\n", "TestHookSaysWhichFileItCannotWrite", [2]string{}, "没说是哪个文件、为什么"},
	{"输的那一格早没了，还是每眼都全量列格", "internal/host/pane.go", `h.lostAfter = time.Now().Add(3 * time.Second)`, `h.lostAfter = time.Time{}`, "TestLoserThatIsGoneCostsNoFullListing", [2]string{}, "眼把别的会话也列了一遍"},
	{"你关掉的那一格，看不见了也不记、不停", "cmd/fw/judge.go", "\t\t\tj.record(kind, facts{ID: role, Moment: &m})\n", "\t\t\tif v[id] {\n\t\t\t\tj.record(kind, facts{ID: role, Moment: &m})\n\t\t\t}\n", "TestClosingMeansPauseWhateverTheUndo/dev，能撤销2秒",
		[2]string{"if id := j.h.Blocks[role]; !reopen && id != \"\" && !j.h.HasBlock(id) {", "if id := j.h.Blocks[role]; false && id != \"\" {"}, "等不到：停在那儿等你"},
}

// second 是另一处在哪个文件、原文是什么。
func (m mutant) second() (file, old string) {
	if first, rest, ok := strings.Cut(m.also[0], "\n"); ok && strings.HasSuffix(first, ".go") {
		return first, rest
	}
	return m.file, m.also[0]
}

// whereIs 是这条测试在哪个包里。没写的都在这里。
func whereIs(test string) string {
	for name, dir := range map[string]string{"TestSweep": "../proc", "TestRun": "../proc", "TestIncomplete": "../host", "TestCloseStopped": "../host", "TestWhatIsLeft": "../host", "TestUnreleased": "../proc", "TestWake": "../host", "TestLateKnock": "../../cmd/fw", "TestSuggested": "../../cmd/fw", "TestEvidenceOnly": "../../cmd/fw", "TestMailboxEvents": "../../cmd/fw", "TestCheckBlock": "../host", "TestBlockedOpen": "../host", "TestNoPaneOpens": "../host", "TestStaleRegistration": "../host", "TestRelative": "../host", "TestLoserThatIsGone": "../host", "TestFailedWrite": "../task", "TestOnlyLastHookWaits": "../hook"} {
		if strings.HasPrefix(test, name) {
			return dir
		}
	}
	return "."
}

func goFiles(dir string) (all []string) {
	files, _ := filepath.Glob(dir + "/*.go")
	return slices.DeleteFunc(files, func(path string) bool { return dir == "." && filepath.Base(path) == "mutants_test.go" })
}

// literals 是这几个包的源码里写着的每一段文字。这张表自己不算。
func literals(t *testing.T, dirs ...string) (all []string) {
	t.Helper()
	for _, dir := range dirs {
		for _, path := range goFiles(dir) {
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					text, _ := strconv.Unquote(lit.Value)
					all = append(all, text)
				}
				return true
			})
		}
	}
	return all
}

var verb = regexp.MustCompile(`%[-+# 0]*[0-9.]*[a-zA-Z]`)

// couldSay 是这一段文字印出来，前后再接上别的，能不能有 want 这一句：格式里的 %d、%s 换成什么都行，
// 写死的字要一个不差，而且对得上的里头要有连着四个以上是写死的，光靠那几个空凑出来的不算。
func couldSay(lit, want string) bool {
	if strings.Contains(lit, want) {
		return true
	}
	const blank = rune(-1)
	form := []rune{blank}
	for i, part := range verb.Split(lit, -1) {
		if i > 0 {
			form = append(form, blank)
		}
		form = append(form, []rune(part)...)
	}
	form = append(form, blank)
	w := []rune(want)
	type at struct{ i, j, run int } // 对到 form 的第几个、want 的第几个，写死的已经连着对上几个（满四个就停在四）
	seen := map[at]bool{}
	var match func(at) bool
	match = func(a at) bool {
		if a.j == len(w) {
			return a.run >= 4
		}
		if a.i == len(form) || seen[a] {
			return false
		}
		seen[a] = true
		if form[a.i] != blank {
			return form[a.i] == w[a.j] && match(at{a.i + 1, a.j + 1, min(a.run+1, 4)})
		}
		run := a.run
		if run < 4 {
			run = 0
		}
		return match(at{a.i + 1, a.j, run}) || match(at{a.i, a.j + 1, run})
	}
	for i := range form { // want 可以从这一段的半路说起
		if match(at{i, 0, 0}) {
			return true
		}
	}
	return false
}

// 对得上、对不上的几种写法，各验一回。
func TestMutantWordsAreLookedUp(t *testing.T) {
	for _, c := range []struct {
		lit, want string
		ok        bool
	}{
		{"%s 崩了，它自己的那份输出里找不到报错；看过的：%s", "它自己的那份输出里找不到报错", true},
		{"%s 崩了，它自己的那份输出里找不到报错；看过的：%s", "报错哪儿都找不到", false},
		{"只是客户端没了，新开了 %d 个会话", "新开了 2 个会话", true},
		{"好好的客户端重开了，被停成了 %v", "被停成了 [startup]", true},
		{"%s：%d %s", "报错哪儿都找不到", false},
		{"关了=%v，该是 %v", "关了=true，该是 false", true},
		{"没收干净，登记却有 %d 份", "没收干净，登记却有 0 份", true},
		{"没收干净，登记却有 %d 份", "没收干净，登记只有 0 份", false},
		{"：二十秒了还没停下来重新说", "暂停：二十秒了还没停下来重新说", true},
		{"列表是 %s：报错 %v", "列表是 null：报错 <nil>", true},
	} {
		if couldSay(c.lit, c.want) != c.ok {
			t.Errorf("%q 说不说得出 %q，该是 %v", c.lit, c.want, c.ok)
		}
	}
}

const mixedAddressTest = "TestStopAndReleaseAreNotStoppedByTheAddress"

// A name can contain a slash without an intermediate t.Run. In that case
// go test reports a verdict only for the leaf (e.g. scenario/client).
func mutantVerdict(out, test, want string) bool {
	hit := false
	leaves := map[string]string{}
	for line := range strings.Lines(out) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "--- ")
		if !ok {
			continue
		}
		status, result, ok := strings.Cut(rest, ": ")
		name, _, timed := strings.Cut(result, " (")
		if !ok || !timed || (name != test && !strings.HasPrefix(name, test+"/")) {
			continue
		}
		if status == "SKIP" {
			return false
		}
		hit = hit || status == want
		if test == mixedAddressTest && name != test {
			if status != "PASS" && status != "FAIL" || leaves[name] != "" {
				return false
			}
			leaves[name] = status
		}
	}
	if test == mixedAddressTest {
		// Eleven address failures, each with a live and a dead judge.
		// A missing or skipped path must never make a mutation look caught.
		hosts := []string{"none"}
		if host() == "rex" {
			hosts = append(hosts, "rex")
		}
		if len(leaves) != 22*len(hosts) {
			return false
		}
		sawFailure := false
		for name, status := range leaves {
			parts := strings.Split(name, "/")
			if len(parts) != 4 || parts[1] == "" || (parts[3] != "none" && parts[3] != "rex") {
				return false
			}
			base := parts[0] + "/" + parts[1] + "/"
			for _, judge := range []string{"裁判在", "裁判不在"} {
				for _, terminal := range hosts {
					if leaves[base+judge+"/"+terminal] == "" {
						return false
					}
				}
			}
			sawFailure = sawFailure || status == "FAIL"
		}
		return hit && sawFailure == (want == "FAIL")
	}
	return hit
}

func TestMixedAddressMutantRequiresAllSelectedCases(t *testing.T) {
	for _, h := range []string{"none", "rex"} {
		t.Setenv("FW_E2E_HOST", h)
		var lines []string
		for i := range 11 {
			for _, judge := range []string{"裁判在", "裁判不在"} {
				for _, terminal := range []string{"none", "rex"} {
					if h == "none" && terminal == "rex" {
						continue
					}
					lines = append(lines, fmt.Sprintf("    --- PASS: %s/case%d/%s/%s (1s)\n", mixedAddressTest, i, judge, terminal))
				}
			}
		}
		parent := "--- PASS: " + mixedAddressTest + " (2s)\n"
		baseline := parent + strings.Join(lines, "")
		failed := strings.Replace(baseline, "PASS:", "FAIL:", 2)
		if !mutantVerdict(baseline, mixedAddressTest, "PASS") || !mutantVerdict(failed, mixedAddressTest, "FAIL") {
			t.Fatal(h, "完整的一轮没认出")
		}
		for _, bad := range []string{parent, parent + strings.Join(lines[1:], ""), baseline + lines[0],
			strings.Replace(baseline, lines[0], strings.Replace(lines[0], "PASS", "SKIP", 1), 1),
			strings.Replace(baseline, "case0", "unexpected", 1), strings.Replace(baseline, "/none", "/rex", 1)} {
			if mutantVerdict(bad, mixedAddressTest, "PASS") || mutantVerdict(strings.Replace(bad, "PASS:", "FAIL:", 2), mixedAddressTest, "FAIL") {
				t.Fatal(h, "误收了缺、重、跳过或错位的分支")
			}
		}
	}
}

func TestMutantNeedsItsOwnVerdict(t *testing.T) {
	const parent = "--- PASS: TestStop (0.0s)\n"
	const leaf = "    --- PASS: TestStop/a/codex (1s)\n"
	const skip = "    --- SKIP: TestStop/a/claude (0s)\n"
	if !mutantVerdict(parent+leaf, "TestStop/a", "PASS") || mutantVerdict(parent, "TestStop/a", "PASS") || mutantVerdict(leaf+skip, "TestStop/a", "PASS") || mutantVerdict(parent+leaf, "TestStop/ab", "PASS") || mutantVerdict(parent+leaf, "TestStop/a", "FAIL") {
		t.Fatal("wrong evidence for selected path")
	}
}

// TestRuntimeMutationTargets runs in the regular suite and the portable
// source check, even when no runtime mutation campaign was requested.
func TestRuntimeMutationTargets(t *testing.T) {
	checkMutationTargets(t)
}

func checkMutationTargets(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range runtimeMutants {
		file, also := m.second()
		for _, one := range [][2]string{{m.file, m.old}, {file, also}} {
			if n := strings.Count(read(filepath.Join(root, one[0])), one[1]); one[1] != "" && n != 1 {
				t.Errorf("%s：原文在 %s 里出现 %d 次，要正好一次：%s", m.name, one[0], n, one[1])
			}
		}
	}
	// 该撞的那句话，测试或者程序里真的还有人说。测试的话改了、表没跟上，就永远“不算抓到”，要跑完整张表才看得见
	said := map[string][]string{}
	for _, m := range runtimeMutants {
		dir := whereIs(m.test)
		if said[dir] == nil {
			said[dir] = literals(t, dir, "fake", "../../cmd/fw", "../proc", "../host", "../hook", "../task", "../gate")
		}
		if name, _, _ := strings.Cut(m.test, "/"); !slices.ContainsFunc(goFiles(dir), func(path string) bool { return strings.Contains(read(path), "\nfunc "+name+"(t *testing.T)") }) {
			t.Errorf("%s：%s 里没有 %s 这条测试", m.name, dir, name)
		}
		for _, expect := range strings.Split(m.expect, " 或者 ") {
			if expect = strings.TrimPrefix(expect, "等不到："); expect == "" {
				t.Errorf("%s：该撞的话是空的，那条测试因为什么红都会算抓到", m.name)
			} else if !slices.ContainsFunc(said[dir], func(lit string) bool { return couldSay(lit, expect) }) {
				t.Errorf("%s：该撞的那句 %q，测试和程序里都没人说了", m.name, expect)
			}
		}
	}
	return root
}

func TestRuntimeMutants(t *testing.T) {
	root := checkMutationTargets(t)
	if t.Failed() {
		return
	}
	if os.Getenv("FW_MUTANTS") == "" {
		t.Skip("只核对了改法还对得上原文、该撞的那句话还有人说，没有真的改坏再跑。要跑：FW_MUTANTS=1")
	}
	// 只有 Rex 里才有格子的那几个。外面写明了不开 Rex，就不开，列成没跑
	onRex := func(test string) bool {
		if test == mixedAddressTest {
			return host() == "rex"
		}
		return strings.HasPrefix(test, "TestKilledWhileWaking") || strings.HasPrefix(test, "TestClosingMeansPause") || strings.HasPrefix(test, "TestTaskUses") || strings.HasPrefix(test, "TestOnlyOpen") || strings.HasPrefix(test, "TestPaneWait") || strings.HasPrefix(test, "TestRexCommand") || strings.HasPrefix(test, "TestCopiedCommandLine") || strings.HasPrefix(test, "TestStopDoesNotQueue") || strings.HasPrefix(test, "TestEveryWayToStop") || strings.HasPrefix(test, "TestStoppedTaskStays") || strings.HasPrefix(test, "TestStoppedWhile")
	}
	run := func(m mutant, overlay string) (string, error) {
		test := m.test
		where, host := whereIs(test), "none"
		if onRex(test) {
			host = "rex"
		}
		args := []string{"test", "-count=1", "-v"}
		// Nested go test does not inherit the parent's -parallel. Match the
		// standalone busy run for both the original and the mutant. All six
		// labs still churn independently and the startup deadline is unchanged.
		if strings.HasPrefix(test, "TestBusy") {
			args = append(args, "-parallel=2")
		}
		if where != "." && overlay != "" { // 不经过整个场地的，改坏的直接编进测试
			args = append(args, "-overlay="+overlay)
		}
		if overlay != "" && where == "." && strings.HasSuffix(m.file, "_test.go") { // 改坏的是测试自己
			args = append(args, "-overlay="+overlay)
		}
		pattern := "^" + strings.ReplaceAll(test, "/", "$/^") + "$"
		if test == mixedAddressTest && host == "none" {
			pattern += "/^.*$/^.*$/^none$"
		}
		c := exec.Command("go", append(args, "-run", pattern, where)...)
		c.Env = append(os.Environ(), "FW_OVERLAY="+overlay, "FW_E2E_HOST="+host, "FW_BUSY=60", "FW_MUTANTS=", "FW_KILL_STEP=100000")
		out, err := c.CombinedOutput()
		return string(out), err
	}
	// 先列清这次真的要跑哪几处，汇总照它数
	var chosen []mutant
	var skipped []string
	only := os.Getenv("FW_MUTANT_ONLY")
	for _, m := range runtimeMutants {
		switch {
		case !strings.Contains(m.name, only) || os.Getenv("FW_MUTANTS_REX_ONLY") == "1" && !onRex(m.test):
		case onRex(m.test) && os.Getenv("FW_E2E_HOST") == "none":
			skipped = append(skipped, m.name)
		default:
			chosen = append(chosen, m)
		}
	}
	if len(chosen)+len(skipped) == 0 {
		t.Fatalf("没有哪一处的名字里有 %q，一处也没跑", only)
	}
	if len(chosen) == 0 { // 选中的都是这次没法跑的：一处都没验，不能算过
		t.Fatalf("名字里有 %q 的 %d 处都只能开着 Rex 跑，这次一处也没跑：%s", only, len(skipped), strings.Join(skipped, "、"))
	}
	// 先在同样的环境里跑原版：原版就不过，后面的“抓到”不算数
	// 不停在头一个上：整张表跑一遍要一个来小时，一次说全
	baseline := map[string]bool{}
	for _, m := range chosen {
		if _, seen := baseline[m.test]; seen {
			continue
		}
		out, err := run(m, "")
		baseline[m.test] = err == nil && mutantVerdict(out, m.test, "PASS") && !strings.Contains(out, "no tests to run")
		if !baseline[m.test] {
			t.Errorf("原版的 %s 就不过（或者一条都没跑到），没法拿它验：\n%s", m.test, out)
		}
	}
	chosen = slices.DeleteFunc(chosen, func(m mutant) bool { return !baseline[m.test] })
	caught := 0
	for _, m := range chosen {
		dir := t.TempDir()
		file, also := m.second()
		replace := map[string]string{}
		for i, one := range [][3]string{{m.file, m.old, m.new}, {file, also, m.also[1]}} {
			if one[1] == "" {
				continue
			}
			path := filepath.Join(root, one[0])
			text := read(path)
			if done := replace[path]; done != "" {
				text = read(done)
			}
			out := fmt.Sprintf("%s/%d.go", dir, i)
			if err := os.WriteFile(out, []byte(strings.Replace(text, one[1], one[2], 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			replace[path] = out
		}
		b, _ := json.Marshal(map[string]any{"Replace": replace})
		if err := os.WriteFile(dir+"/overlay.json", b, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := run(m, dir+"/overlay.json")
		switch {
		case err == nil:
			t.Errorf("没抓到：%s（%s）", m.name, m.test)
		case !mutantVerdict(out, m.test, "FAIL") || !slices.ContainsFunc(strings.Split(m.expect, " 或者 "), func(s string) bool { return strings.Contains(out, s) }):
			var why []string
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "_test.go:") && !strings.Contains(line, "场地") {
					why = append(why, strings.TrimSpace(line))
				}
			}
			if len(why) == 0 { // 一条测试都没跑到，多半是改坏以后编不过
				why = append(why, out[max(0, len(out)-2000):])
			}
			t.Errorf("没有撞上该撞的那条核对（%q），不算抓到：%s\n%s", m.expect, m.name, strings.Join(why, "\n"))
		default:
			caught++
			t.Logf("抓到了：%s", m.name)
		}
	}
	t.Logf("一共 %d 处，这次改坏 %d 处，抓到 %d 处，没跑 %d 处：%s", len(runtimeMutants), len(chosen), caught, len(skipped), strings.Join(skipped, "、"))
}
