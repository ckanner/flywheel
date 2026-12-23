package main

import (
	"fmt"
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
		{"别号，查不清", other("查不清"), "疑 疑 疑 停 放/活/疑 疑 疑"},
		{"别号，那个目录是链接", other("链接"), "疑 疑 疑 停 放/活/疑 疑 疑"},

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
		{"来者停完了，登记是坏的，规格又换了工作树", mailScene{Box: "坏的", Me: "停完", Moved: true}, "- 已停 已停 停 放/活/疑 已停 -"},
		{"来者已合并，搬过家，原位置查不清", with(own("异处", "查不清"), func(s *mailScene) { s.Me = "合并" }), "- 合 拒 疑 拒 合 合"},
		{"来者已合并，搬过家，原位置是链接", with(own("异处", "链接"), func(s *mailScene) { s.Me = "合并" }), "- 合 拒 疑 拒 合 合"},
		{"来者停完了，信箱登记给没了的别人", with(other("没了"), func(s *mailScene) { s.Me = "停完" }), "- 已停 已停 停 放/活/疑 已停 -"},
		{"来者的编号文件坏了", with(own("本处", "在"), func(s *mailScene) { s.Me = "编号坏了" }), "- 拒 拒 停放/停留/停留 拒 拒 拒"},

		{"规格换了工作树", with(own("本处", "在"), func(s *mailScene) { s.Moved = true }), "- 疑 疑 停放/停留/停留 疑 疑 疑"},
		{"锁拿不到，信箱是自己的", with(own("本处", "在"), func(s *mailScene) { s.Busy = true }), "等 等 等 停留 等 等 等"},
		{"锁拿不到，信箱是别人的", with(other("在"), func(s *mailScene) { s.Busy = true }), "等 等 等 停 等 等 等"},
		{"锁拿不到，是复制品", with(own("异处", "在"), func(s *mailScene) { s.Busy = true }), copied},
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
		case got == "放" && s.Box == "别号" && slices.Contains([]string{"在", "合并"}, s.There):
			bad = "那一件还在就放开"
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
		case got == "归" != (s.Op == "release" && s.Me == "停完" && s.Box == "别号" && slices.Contains([]string{"在", "合并"}, s.There) && !slices.Contains([]string{"还在", "查不清"}, s.Home) && !s.Busy):
			bad = "“归”只在一种时候：停完了的来放，信箱是还在的别人的"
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

// 话里叫人敲的每一条命令，在说这句话的那个局面下必须敲得成。这里管自己这一件的，照话先把该关的关了、锁也等到了；
// 说的是别的一件的，端到端照抄一遍（TestEveryCommandWeSuggestWorks）。
func TestSuggestedCommandsWork(t *testing.T) {
	task.ID = "T1"
	wrong, seen := 0, 0
	works := map[string][]string{"open": {"认"}, "find": {"认", "用", "同", "搬", "搬停"}, "resume": {"认", "用", "同"}, "stop": {"停", "停放", "停留"}, "release": {"放", "空", "归"}}
	for _, row := range mailTable() {
		for _, op := range mailOps {
			for _, client := range mailClients {
				s := row.s
				s.Op, s.Client = op, client
				if op == "open" && s.Me != "在干" || s.Busy && op != "stop" {
					continue
				}
				m := proc.MailEvidence{MailScene: mailWire(s), ID: "2-别的号", Path: "/别处/tasks/T9", Issue: "看到的毛病"}
				if s.Box == "本号" {
					m.ID, m.Path = "1-自己的号", "/别处/tasks/T1"
				}
				said := mailReason(m, askMail(t, s))
				if s.Box == "别号" && s.There == "在" && strings.Contains(said, "fw ctl stop T9") {
					t.Errorf("%s，按 %s：T9 正在干活，不许叫人去停它：%s", row.name, op, said)
				}
				if v := askMail(t, s); op == "stop" && (v == "停" || v == "停留") && slices.Contains([]string{"本号", "坏的", "有信", "读不出"}, s.Box) && !regexp.MustCompile(`fw ctl release T1。?$`).MatchString(said) {
					t.Errorf("%s，客户端%s，停了没放开，最后要说修好以后按哪条：%s", row.name, client, said)
				}
				for _, at := range mailCommand.FindAllStringSubmatchIndex(said, -1) {
					c := []string{said[at[0]:at[1]], "", said[at[4]:at[5]], said[at[6]:at[7]]}
					if c[3] != "T1" { // 任务都叫 T1，前面带没带数据目录都是自己这一件
						continue
					}
					seen++
					next := s
					next.Op, next.Client, next.Busy = c[2], "没了", false
					if s.Box == "读不出" && strings.Contains(said[:at[0]], "修复") { // 前面先叫人修好权限或磁盘
						next.Box, next.Place = "本号", "本处"
					}
					if op == "stop" { // 说这句话的时候已经停完了
						next.Me = "停完"
					}
					if strings.Contains(said[:at[0]], "挪走") && s.Box == "别号" { // 前面先叫人把占着的那一件挪走
						next.There = "没了"
					}
					if got := askMail(t, next); !slices.Contains(works[c[2]], got) {
						if wrong++; wrong <= 20 {
							t.Errorf("%s，按 %s，客户端%s，叫人敲 %s，可那样得到的是 %s：%s", row.name, op, client, c[0], got, said)
						}
					}
				}
			}
		}
	}
	if seen < 50 {
		t.Errorf("只找到 %d 句命令，没认出来", seen)
	}
}

var mailCommand = regexp.MustCompile(`(FW_HOME=(?:'[^']*'|\S+) )?fw ctl ([a-z]+) ([A-Za-z0-9_-]+)`)
