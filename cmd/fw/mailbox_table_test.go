package main

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ckanner/flywheel/internal/proc"
	"github.com/ckanner/flywheel/internal/task"
)

// 信箱是谁的、来的这一位能不能动：一张表，每一格一条。先收齐看到的，再下结论；下结论的那个函数不碰盘。
// 先后：是复制品，按的是停止，走到了终态（合并、停完），再到其余各行。来者自己的目录是链接，进门就拒绝，走不到这里。
// 会发信号、会改登记的，一律先过“是不是复制品”这一关，凭备份办停止的、锁正忙的也一样：拷来的登记写的是原件的客户端。

// mailScene 是看到的东西。
type mailScene struct {
	Op string // 哪一列，见 mailOps

	Client string // 信箱里在册的客户端：没了、活着、查不清
	Stray  bool   // 信箱里的客户端登记不是本任务的

	Box   string // 工作树上的登记：没有信箱、空的、有信、坏的、读不出、本号、别号
	Place string // 登记写的目录和来者的目录是不是同一个（按目录比，不比路径的字）：本处、异处
	There string // 登记写的那个目录里：在、合并、停完、没了、换号、空了、查不清、链接。编号文件只剩一份也照样认，话里另说缺哪一份

	Home string // 来者自己记的家（host.json）指着别处时，那里：还在（还有同号的一件）、没有、查不清。就是本处，或者工作树登记已经证明是本处，写空

	Me    string // 来者：在干、合并、停完、编号坏了
	Moved bool   // 规格里的工作树和建立时的不一样
	Busy  bool   // 信箱锁一时拿不到
}

// 每一格的结论。意思见 docs/files.md“信箱只归一件事”。
// 停止是自己的都收干净以后才来问的：登记是自己的，放了是“停放”，放不了是“停留”；登记不是自己的，不碰，就是“停”。
// 来者停完了，信箱已经归了正在用的别人，按放开：不用再放，是“归”，算办成了。
const mailVerdicts = "认 用 同 搬 搬停 等 占 失 先找 副 疑 活 放 空 归 停放 停留 停 合 已停 拒"

// mailVerdict 由程序那边接上：把 mailScene 换成程序的说法，问那个不碰盘的函数，把结论换回上面的词。
var mailVerdict func(mailScene) string

var (
	mailOps     = []string{"open", "find", "resume", "stop", "release", "起来", "复核"}
	mailClients = []string{"没了", "活着", "查不清"}
)

type mailRow struct {
	name  string
	s     mailScene
	cells string // 七列，一列里信箱在册的三种客户端用 / 隔开；只写一个就是三种都一样。- 是不会发生。stop 写的是自己的都收干净了
}

func mailTable() []mailRow {
	own := func(place, there string) mailScene {
		return mailScene{Box: "本号", Place: place, There: there, Me: "在干"}
	}
	other := func(there string) mailScene {
		return mailScene{Box: "别号", Place: "异处", There: there, Me: "在干"}
	}
	with := func(s mailScene, change func(*mailScene)) mailScene { change(&s); return s }
	const (
		copied = "副 副 副 副 副 副 副"
		find   = "先找 搬/搬停/疑 先找 停 拒/活/疑 先找 先找"
		taken  = "占 占 占 停 拒 占 占"
		lost   = "失 失 失 停 放/活/疑 失 失"
		merged = "- 合 拒 停 拒 合 合"
	)
	rows := []mailRow{
		{"没有信箱", mailScene{Box: "没有信箱", Me: "在干"}, "认/-/- 认/-/- 认/-/- 停/-/- 空/-/- 认/-/- 疑/-/-"},
		{"有目录，没登记，也没有通信文件", mailScene{Box: "空的", Me: "在干"}, "认/-/- 认/-/- 认/-/- 停/-/- 放/-/- 认/-/- 疑/-/-"},
		{"没登记，有通信文件或客户端登记", mailScene{Box: "有信", Me: "在干"}, "疑/活/疑 疑/活/疑 疑/活/疑 停 放/活/疑 疑/活/疑 疑/活/疑"},
		{"登记是坏的", mailScene{Box: "坏的", Me: "在干"}, "疑/活/疑 疑/活/疑 疑/活/疑 停 放/活/疑 疑/活/疑 疑/活/疑"},
		{"登记读不出", mailScene{Box: "读不出", Me: "在干"}, "疑 疑 疑 停 疑/活/疑 疑 疑"},

		{"本号，本处", own("本处", "在"), "用/同/疑 用/同/疑 用/同/疑 停放/停留/停留 拒 用/同/疑 用/同/疑"},
		{"本号，本处，客户端登记不是本任务的", with(own("本处", "在"), func(s *mailScene) { s.Stray = true }), "用/活/疑 用/活/疑 用/活/疑 停放/停留/停留 拒 用/活/疑 用/活/疑"},
		{"本号，异处，原件还在", own("异处", "在"), copied},
		{"本号，异处，原件已合并", own("异处", "合并"), copied},
		{"本号，异处，原件停完了", own("异处", "停完"), copied},
		{"本号，异处，原位置没了", own("异处", "没了"), find},
		{"本号，异处，原位置换了号", own("异处", "换号"), find},
		{"本号，异处，原位置空了", own("异处", "空了"), find},
		{"本号，异处，原位置查不清", own("异处", "查不清"), "疑 疑 疑 疑 拒/活/疑 疑 疑"},
		{"本号，异处，原位置是链接", own("异处", "链接"), "疑 疑 疑 疑 拒/活/疑 疑 疑"},

		{"别号，还在", other("在"), taken},
		{"别号，已合并没停", other("合并"), taken},
		{"别号，停完了没放开", other("停完"), "占 占 占 停 放/活/疑 占 占"},
		{"别号，没了", other("没了"), lost},
		{"别号，换了号", other("换号"), lost},
		{"别号，空了", other("空了"), lost},
		{"别号，查不清", other("查不清"), "疑 疑 疑 停 疑 疑 疑"},
		{"别号，那个目录是链接", other("链接"), "疑 疑 疑 停 疑 疑 疑"},

		{"来者已合并，信箱是自己的", with(own("本处", "合并"), func(s *mailScene) { s.Me = "合并" }), "- 合 拒 停放/停留/停留 拒 合 合"},
		{"来者已合并，没有信箱", mailScene{Box: "没有信箱", Me: "合并"}, merged},
		{"来者已合并，信箱是别人的", with(other("在"), func(s *mailScene) { s.Me = "合并" }), merged},
		{"来者停完了，自己的还没放开", with(own("本处", "停完"), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 停放/停留/停留 放/活/疑 已停 -"},
		{"来者停完了，搬过家没 find，原位置没了", with(own("异处", "没了"), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 停 放/活/疑 已停 -"},
		{"来者停完了，搬过家没 find，原位置换了号", with(own("异处", "换号"), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 停 放/活/疑 已停 -"},
		{"来者停完了，搬过家没 find，原位置查不清", with(own("异处", "查不清"), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 疑 拒/活/疑 已停 -"},
		{"来者停完了，没有信箱", mailScene{Box: "没有信箱", Me: "停完"}, "- 已停 已停 停 空/-/- 已停 -"},
		{"来者停完了，信箱是还在的别人的", with(other("在"), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 停 归 已停 -"},
		{"来者停完了，信箱是合并了没停的别人的", with(other("合并"), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 停 归 已停 -"},
		{"来者停完了，规格又换了工作树", with(own("本处", "停完"), func(s *mailScene) { s.Me, s.Moved = "停完", true }), "- 已停 已停 停放/停留/停留 放/活/疑 已停 -"},
		{"来者停完了，登记是坏的，规格又换了工作树", mailScene{Box: "坏的", Me: "停完", Moved: true}, "- 已停 已停 停 疑 已停 -"},
		{"来者已合并，搬过家，原位置查不清", with(own("异处", "查不清"), func(s *mailScene) { s.Me = "合并" }), "- 合 拒 疑 拒 合 合"},
		{"来者已合并，搬过家，原位置是链接", with(own("异处", "链接"), func(s *mailScene) { s.Me = "合并" }), "- 合 拒 疑 拒 合 合"},
		{"来者的编号文件坏了", with(own("本处", "在"), func(s *mailScene) { s.Me = "编号坏了" }), "- 拒 拒 停放/停留/停留 拒 拒 拒"},

		{"规格换了工作树", with(own("本处", "在"), func(s *mailScene) { s.Moved = true }), "- 疑 疑 停放/停留/停留 疑 疑 疑"},
		{"锁拿不到，信箱是自己的", with(own("本处", "在"), func(s *mailScene) { s.Busy = true }), "等 等 等 停留 等 等 等"},
		{"锁拿不到，信箱是别人的", with(other("在"), func(s *mailScene) { s.Busy = true }), "等 等 等 停 等 等 等"},
		{"锁拿不到，是复制品", with(own("异处", "在"), func(s *mailScene) { s.Busy = true }), copied},
	}
	// 停完了的只放得掉登记着自己那个号的：别人的不管什么情况都是“归”，说不清是谁的什么都不动。
	for _, there := range []string{"停完", "没了", "换号", "空了", "查不清", "链接"} {
		rows = append(rows, mailRow{"来者停完了，信箱是别人的，那一件" + there, with(other(there), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 停 归 已停 -"})
	}
	for _, box := range []string{"有信", "坏的"} {
		rows = append(rows, mailRow{"来者停完了，信箱" + box, mailScene{Box: box, Me: "停完"}, "- 已停 已停 停 疑 已停 -"})
	}
	for _, me := range []string{"合并", "停完", "编号坏了"} {
		rows = append(rows, mailRow{"复制品，来者" + me, with(own("异处", "在"), func(s *mailScene) { s.Me = me }), copied},
			mailRow{"自己记的家还在，来者" + me, mailScene{Box: "没有信箱", Me: me, Home: "还在"}, copied})
	}
	// 工作树的登记说不出它是复制品的时候，看它自己记的家：两处有一处指着还在的原件，就是复制品；看不清就什么都不动。
	for _, box := range []string{"没有信箱", "空的", "有信", "坏的", "读不出", "别号"} {
		s := mailScene{Box: box, Me: "在干"}
		if box == "别号" {
			s = other("在")
		}
		rows = append(rows, mailRow{box + "，自己记的家还在", with(s, func(s *mailScene) { s.Home = "还在" }), copied},
			mailRow{box + "，自己记的家查不清", with(s, func(s *mailScene) { s.Home = "查不清" }), "疑 疑 疑 疑 疑 疑 疑"})
	}
	rows = append(rows, mailRow{"本号，异处，原位置没了，自己记的家还在", with(own("异处", "没了"), func(s *mailScene) { s.Home = "还在" }), copied},
		mailRow{"没有信箱，自己记的家没有了", mailScene{Box: "没有信箱", Me: "在干", Home: "没有"}, "认/-/- 认/-/- 认/-/- 停/-/- 空/-/- 认/-/- 疑/-/-"},
		mailRow{"登记是坏的，自己记的家没有了", mailScene{Box: "坏的", Me: "在干", Home: "没有"}, "疑/活/疑 疑/活/疑 疑/活/疑 停 放/活/疑 疑/活/疑 疑/活/疑"})
	return rows
}

func askMail(t *testing.T, s mailScene) (got string) {
	t.Helper()
	if mailVerdict == nil {
		t.Fatal("程序还没有这个判断")
	}
	if got = mailVerdict(s); !slices.Contains(strings.Fields(mailVerdicts), got) {
		t.Errorf("%+v：没有结论：%q", s, got)
	}
	return got
}

func TestMailboxTable(t *testing.T) {
	for _, row := range mailTable() {
		t.Run(row.name, func(t *testing.T) {
			columns := strings.Fields(row.cells)
			if len(columns) != len(mailOps) {
				t.Fatalf("表写漏了：%d 列", len(columns))
			}
			for i, op := range mailOps {
				three := strings.Split(columns[i], "/")
				for k, client := range mailClients {
					want := three[min(k, len(three)-1)]
					if want == "-" {
						continue
					}
					s := row.s
					s.Op, s.Client = op, client
					if got := askMail(t, s); got != want {
						t.Errorf("%s，客户端%s：%s，该是 %s", op, client, got, want)
					}
				}
			}
		})
	}
}

// 表里没单列的组合也不许破这几条。把每一样都配一遍。
func TestMailboxRulesHoldEverywhere(t *testing.T) {
	bools, wrong := []bool{false, true}, 0
	check := func(s mailScene) {
		got, bad := askMail(t, s), ""
		mine := s.Box == "本号" && s.Place == "本处"
		switch {
		case got == "放" && s.Op != "release", got == "搬" && s.Op != "find", got == "搬停" && s.Op != "find", got == "停放" && s.Op != "stop":
			bad = "只有那一条命令能这样改登记"
		case got == "放" && s.Client != "没了":
			bad = "没确认客户端退了就放开"
		case got == "放" && s.Box == "别号" && !slices.Contains([]string{"停完", "没了", "换号", "空了"}, s.There):
			bad = "登记指得出是哪一件，没确认它不在干活就放开"
		case got == "放" && s.Me == "停完" && s.Box != "本号" && s.Box != "空的":
			bad = "停完了的，只放得掉登记着自己那个号的"
		case got == "放" && s.Box == "读不出":
			bad = "系统说读不了，不知道是谁的就放开"
		case got == "认" && s.Box != "没有信箱" && s.Box != "空的":
			bad = "认领了不是空着的信箱"
		case slices.Contains([]string{"用", "同", "停放"}, got) && !mine:
			bad = "登记不是它的（编号和目录要都对）"
		case (got == "搬" || got == "搬停") && (s.Box != "本号" || !slices.Contains([]string{"没了", "换号", "空了"}, s.There)):
			bad = "没确认原位置已经没有它就改登记"
		case s.Box == "本号" && s.Place == "异处" && slices.Contains([]string{"在", "合并", "停完"}, s.There) && got != "副":
			bad = "对复制品除了看现状都该拒绝"
		case s.Home == "还在" && got != "副":
			bad = "它自己记的家还在，它就是复制品"
		case s.Home == "查不清" && !slices.Contains([]string{"疑", "副"}, got):
			bad = "说不清是不是复制品，就什么都不动"
		case s.Op == "stop" && s.Box != "本号" && (s.Home == "" || s.Home == "没有") && got != "停":
			bad = "信箱从来不是它的，里面留着什么都不该挡它停"
		case got == "归" != (s.Op == "release" && s.Me == "停完" && s.Box == "别号" && !slices.Contains([]string{"还在", "查不清"}, s.Home) && !s.Busy):
			bad = "“归”只在一种时候：停完了的来放，信箱登记着别人"
		case got == "等" && (s.Me == "合并" || s.Me == "停完") && s.Op != "release":
			bad = "已经走到头的不用改信箱，锁忙不忙都一样"
		}
		if bad != "" {
			if wrong++; wrong <= 20 {
				t.Errorf("%+v：%s，%s", s, got, bad)
			}
		}
	}
	for _, op := range mailOps {
		for _, client := range mailClients {
			for _, me := range []string{"在干", "合并", "停完", "编号坏了"} {
				for flags := range 32 {
					s := mailScene{Op: op, Client: client, Me: me, Moved: bools[flags&1], Busy: bools[flags>>1&1], Stray: bools[flags>>2&1], Home: []string{"", "还在", "没有", "查不清"}[flags>>3]}
					for _, box := range []string{"没有信箱", "空的", "有信", "坏的", "读不出"} {
						s.Box = box
						check(s)
					}
					for _, there := range []string{"在", "合并", "停完", "没了", "换号", "空了", "查不清", "链接"} {
						s.Box, s.Place, s.There = "别号", "异处", there
						check(s)
						s.Box = "本号"
						check(s)
						if there == "在" && s.Home != "查不清" { // 工作树登记已经证明是本处，就用不着自己记的那一份
							s.Place = "本处"
							check(s)
						}
					}
				}
			}
		}
	}
	if wrong > 20 {
		t.Error(fmt.Sprintf("一共 %d 种", wrong))
	}
}

// mailUnsure 登记的那一件不能确认已经不在干活：可能还在干，它的东西一样都不许叫人动。
// 能确认的只有四种：停完了、目录确实没有了、清空了、换成了别的号。认不出的一律算可能在干，不去列举哪些算在干。
func mailUnsure(s mailScene) bool {
	return !(s.Box == "没有信箱" || s.Box == "空的" || s.Box == "本号" && s.Place == "本处" ||
		(s.Box == "本号" || s.Box == "别号") && slices.Contains([]string{"停完", "没了", "空了", "换号"}, s.There))
}

// 话里叫人敲的每一条命令，在说这句话的那个局面下必须敲得成，最后一条敲完就接着干。这里照着一步步推：先照话把该关的关了、该修的修好、
// 该等的等到，再一条条敲。端到端真的照抄一遍（TestEveryCommandWeSuggestWorks）。
func TestSuggestedCommandsWork(t *testing.T) {
	task.ID = "T1"
	seen, wrong := 0, map[string]bool{} // 同一句话、同一个毛病只说一遍
	works := map[string][]string{"find": {"认", "用", "同", "搬", "搬停"}, "resume": {"认", "用", "同"}, "stop": {"停", "停放", "停留"}, "release": {"放", "空", "归"}}
	// 客户端查不清有三种，各有各的办法：登记残缺，挪走；系统不让读，先修；进程还在、座位登记坏了，等它退。
	// 照着做只改话里写了的那一样：没说关、没说挪、没说修，就还是原来那样（AN01、AN07）。
	type look struct {
		client, broken, say string
		io                  bool
	}
	const seen7 = " dev 客户端进程 7 还在向 /x 报信。"
	looks := []look{{client: "没了"}, {client: "活着", say: seen7}, {client: "查不清", broken: "/树/.fw/mail/dev.json", say: " /树/.fw/mail/dev.json：只有半份。"},
		{client: "查不清", say: " /树/.fw/mail/dev.json：不让读。", io: true}, {client: "查不清", say: seen7 + " /h/tasks/T1/seats/dev-1.json：只有半份。"}}
	// 飞轮自己那一步没做成：系统不让，或者文件内容不对。先修，再敲同一条
	const io, content = "系统不让写", "内容不对"
	for _, row := range mailTable() {
		for _, op := range mailOps {
			for _, failed := range []string{"", io, content} {
				for _, l := range looks {
					client := l.client
					s := row.s
					s.Op, s.Client = op, client
					if op == "open" && s.Me != "在干" || s.Busy && op != "stop" {
						continue
					}
					m := proc.MailEvidence{MailScene: mailWire(s), ID: "2-别的号", Path: "/别处/tasks/T9", Issue: "看到的毛病"}
					if s.Box == "本号" {
						m.ID, m.Path = "1-自己的号", "/别处/tasks/T1"
					}
					m.ClientIssue, m.ClientIO = l.say, l.io
					if f := reflect.ValueOf(&m).Elem().FieldByName("Live"); f.IsValid() { // 查不清时也说得出有活着的
						f.SetBool(strings.Contains(l.say, "进程 7"))
					}
					if l.broken != "" {
						m.Broken = []string{l.broken}
					}
					v := askMail(t, s)
					if failed != "" { // 只有真要动手的那几格才做得砸
						if !slices.Contains([]string{"认", "用", "同", "搬", "搬停", "放", "停放"}, v) {
							continue
						}
						v, m.Failed, m.Retry, m.Issue = "疑", true, failed == io, failed
					}
					said := mailReason(m, v)
					bad := func(format string, args ...any) {
						why := fmt.Sprintf(format, args...)
						if key := why + said; !wrong[key] {
							if wrong[key] = true; len(wrong) <= 20 {
								t.Errorf("%s，按 %s，客户端%s%s，动手时%q，%s：%s", row.name, op, client, l.say, failed, why, said)
							}
						}
					}
					var cmds [][]string // 整条、动作、哪一件
					for _, c := range mailCommand.FindAllStringSubmatch(said, -1) {
						cmds = append(cmds, []string{c[0], c[2], c[3]})
					}
					seen += len(cmds)
					if n := strings.Count(said, "fw ctl "); n != len(cmds) {
						bad("%d 条命令里只有 %d 条写明了数据目录", n, len(cmds))
					}
					if s.Box == "别号" && s.There == "在" && strings.Contains(said, "fw ctl stop T9") {
						bad("T9 正在干活，不许叫人去停它")
					}
					if strings.Contains(said, "按继续") {
						bad("说按继续，没给出命令")
					}
					if s.Box == "本号" && s.Place == "本处" && strings.Contains(said, "那一件") {
						bad("信箱就是自己的，却说成了“那一件”")
					}
					if failed != "" && (!strings.Contains(said, "请先") || !strings.Contains(said, failed)) {
						bad("自己那一步没做成，没说先修什么、为什么")
					}
					unknown := s.Box == "坏的" || s.Box == "有信" // 登记指不出是哪一件的，只能人定
					working := op != "stop" && s.Me != "停完" && s.Me != "合并"
					if mailUnsure(s) && strings.Contains(said, "关掉") {
						bad("还不能确认那一件不在干活，就叫人关它的客户端")
					}
					if (mailUnsure(s) && !unknown || v == "归") && (strings.Contains(said, "报信") || strings.Contains(said, "进程 7")) {
						bad("可能正在干活的那一件，提都不提它的客户端")
					}
					ask, let := strings.Index(said, "确认"), strings.Index(said, "fw ctl release")
					if mailUnsure(s) && !unknown && working && let >= 0 {
						bad("登记指得出是哪一件，还不能确认它不在干活，就叫人放开它的信箱")
					}
					if (s.There == "查不清" || s.There == "链接") && s.Me == "在干" && !s.Moved && s.Home != "还在" && op != "stop" && !strings.Contains(said, "请先") {
						bad("没说先把那一件弄到看得清")
					}
					if unknown && failed == "" && v != "放" && s.Me == "在干" && s.Home != "还在" && s.Home != "查不清" && op != "stop" {
						if ask < 0 || let < ask || !strings.Contains(said, "没有哪一件还在用") {
							bad("不知道是谁的，该先请人确认没有哪一件还在用，再给放开")
						}
						if strings.Contains(l.say, "进程 7") && !strings.Contains(said, "进程 7 还在向 /x 报信") {
							bad("有客户端开着，这是线索，该说出进程号和它在向哪儿报信")
						}
					}
					if first := strings.Index(said, "请先"); mailUnsure(s) && !working && let >= 0 && (first < 0 || let < first) {
						bad("已停的也一样：没说先恢复、先弄清，就叫人放开")
					}
					if over := s.Home != "还在" && s.Home != "查不清" && (op == "stop" || s.Me == "停完" && op == "release"); unknown && over &&
						(len(cmds) != 0 || !strings.Contains(said, "可以不管") || !strings.Contains(said, "下一件") || strings.Contains(said, "请")) {
						bad("停完了，看不出信箱是谁的：说清可以不管、下一件会停在这儿，不叫人做什么")
					}
					if v == "失" && ask < 0 {
						bad("没请人先确认那一件不用了")
					}
					if s.Box == "别号" && v == "失" && client == "活着" {
						if shut := strings.Index(said, "关掉"); ask < 0 || shut < ask {
							bad("该先请人确认那一件不用了，再叫人关它的客户端")
						}
					}
					if failed == "" && !mailUnsure(s) && client == "活着" && (v == "活" || v == "搬停") && !strings.Contains(said, "关掉") {
						bad("没叫人先关掉还开着的客户端")
					}
					if said != "" && v != "副" && v != "归" && !(op == "resume" && s.Me == "合并") && !(unknown && !working) && len(cmds) == 0 {
						bad("没有最后那条命令")
					}
					if (v == "先找" && client == "没了" || v == "拒" && s.Me == "合并") && len(cmds) > 0 && strings.Contains(said, "处理好以后") {
						bad("没有要先办的事，直接说执行哪一条")
					}
					if op == "stop" {
						if (v == "停" || v == "停留") && slices.Contains([]string{"本号", "读不出"}, s.Box) && (len(cmds) == 0 || cmds[len(cmds)-1][1] != "release") {
							bad("停了没放开，最后要说修好以后按哪条")
						}
					} else if s.Me != "停完" && s.Me != "合并" && slices.Contains([]string{"占", "拒", "先找", "活", "疑", "失"}, v) && (len(cmds) == 0 || cmds[len(cmds)-1][2] != "T1") {
						bad("最后一步没给出自己这一件该敲的命令")
					}
					// 登记着的那一件可能还在干，或者停完了用不着看的，收证据那一层不看客户端，摆不出这一格。
					// 跳哪些由这里自己定，不问程序：程序认错了，这里不能跟着少看
					if client != "没了" && (s.Home == "查不清" || !(s.Box == "本号" || op != "stop" && s.Me != "停完") || mailUnsure(s) && !unknown) {
						continue
					}
					// 照话做：占着的已经合并，停它是一条路，停不掉、整个挪走是另一条
					for _, moved := range []bool{false, true} {
						next := s
						next.Busy, next.Moved = false, false
						switch { // 话里写了的才算做了
						case l.broken != "" && strings.Contains(said, "挪到"), l.io && strings.Contains(said, "修复"),
							l.broken == "" && !l.io && (strings.Contains(said, "关掉") || strings.Contains(said, "退了以后")), op == "stop":
							next.Client = "没了"
						}
						if next.Me == "编号坏了" {
							next.Me = "在干"
						}
						if next.Home == "查不清" {
							next.Home = "没有"
						}
						if s.Box == "本号" && (s.There == "查不清" || s.There == "链接") { // 原位置修好了，里面已经不是这一件
							next.There = "没了"
						}
						if s.Box == "别号" && (s.There == "查不清" || s.There == "链接") { // 弄到看得清了：它在干，等到它停下放开
							next.Box, next.Place, next.There = "没有信箱", "", ""
						}
						if s.Box == "读不出" && strings.Contains(said, "修复") {
							next.Box, next.Place, next.There = "本号", "本处", "在"
						}
						if s.Box == "别号" && s.There == "在" && strings.Contains(said, "等它停下") {
							next.Box = "没有信箱"
						}
						if moved && s.Box == "别号" && s.There == "合并" {
							next.There = "没了"
						}
						if op == "stop" { // 说这句话的时候已经停完了
							next.Me = "停完"
						}
						for _, c := range cmds {
							if c[2] != "T1" {
								if c[1] != "stop" || s.There != "合并" {
									bad("叫人去动别的一件：%s", c[0])
								} else if !moved {
									next.Box = "没有信箱" // 停完自己放开
								}
								continue
							}
							next.Op = c[1]
							got := askMail(t, next)
							if moved && c[1] == "resume" && got == "失" { // 整个挪走以后才确认得了它不在干活：这一次继续该请人确认，再给放开、继续
								gone := m
								gone.MailScene, gone.ClientIssue = mailWire(next), ""
								again := mailReason(gone, got)
								ask, let, on := strings.Index(again, "请先确认"), strings.Index(again, "fw ctl release T1"), strings.Index(again, "fw ctl resume T1")
								if ask < 0 || let < ask || on < let {
									bad("挪走以后按继续，该说先确认、再放开、再继续，说的是：%s", again)
								}
								next.Op = "release"
								if askMail(t, next) == "放" {
									next.Box, next.Place, next.There = "没有信箱", "", ""
								}
								next.Op = "resume"
								got = askMail(t, next)
							}
							if !slices.Contains(works[c[1]], got) && !(op == "resume" && got == "同") {
								bad("叫人敲 %s，可那样得到的是 %s", c[0], got)
								break
							}
							switch got {
							case "放":
								next.Box, next.Place, next.There = "没有信箱", "", ""
							case "搬", "认":
								next.Box, next.Place, next.There = "本号", "本处", "在"
							}
							if c[1] == "stop" {
								next.Me = "停完"
							}
						}
					}
				}
			}
		}
	}
	if seen < 50 {
		t.Errorf("只找到 %d 句命令，没认出来", seen)
	}
	if len(wrong) > 20 {
		t.Errorf("一共 %d 种", len(wrong))
	}
}

// AJ09 已经合并、规格又换了工作树，按放开：终态排在前面，直接说该 stop，不先叫人去恢复 spec.json。
func TestMergedTaskIsToldToStop(t *testing.T) {
	task.ID = "T1"
	s := mailScene{Op: "release", Box: "本号", Place: "本处", There: "在", Me: "合并", Moved: true, Client: "没了"}
	m := proc.MailEvidence{MailScene: mailWire(s), ID: "1-自己的号", Path: "/别处/tasks/T1", Issue: "规格里的工作树是 /b，建立时是 /a"}
	said := mailReason(m, askMail(t, s))
	if strings.Contains(said, "spec.json") || strings.Contains(said, "规格") || !strings.Contains(said, "fw ctl stop T1") {
		t.Errorf("该直接说停：%s", said)
	}
}

var mailCommand = regexp.MustCompile(`(FW_HOME=(?:'[^']*'|\S+) )fw ctl ([a-z]+) ([A-Za-z0-9_-]+)`)
