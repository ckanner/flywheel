package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 拿墙上的钟做加减、比大小的，只许在这几处：比的是别的进程写下的时刻，本进程的单调时钟帮不上忙；或者是认人，不是等时间。
// 要往里加，先写清为什么换不掉、钟跳了会怎样。挪了地方、改了函数名，跟着改这张表就行。
var wallClockAllowed = map[string]string{
	"internal/task/tree.go tree":             "比较文件和私有索引的时间，完整核对用固定的第一秒，轮询用上次写给索引的值。跳钟不改变已写的值，只决定哪些文件需重读，不计等待时间",
	"internal/task/proc.go bootTime":         "算开机的时刻，和进程的出生时间比，用来认人",
	"internal/task/proc.go drainChecked":     "进程的出生时间和开机的时刻比，用来认人",
	"internal/host/pane.go stoppedPanes":     "上一回告诉过你格号没确认，这一回停止是不是在那以后按的。两回是两个进程。钟往回拨过，那句话多说一回，再按一次停止就好；不影响收谁、关哪一格",
	"internal/proc/supervisor.go StopStatus": "停止没成是父进程记的，按停止的人问的是“这一笔在我按之后吗”。钟在中间跳了：多等到自己的期限，或者拿上一回的原因答，不会当成停妥",
	"cmd/fw/main.go await":                   "只印给人看“这一步已用多久”：起点是裁判写下的。钟跳了，印的数不准，不影响等多久",
	"cmd/fw/state.go printState":             "几处都有话说的，说新的那一个。钟往回拨过，可能挑了旧的那一句，还是叫你来",
}

// 等多久、到没到期，用本进程的单调时钟；墙上的钟只记下来给人看。合盖、改时间都不该算进去。
// 场地里拨钟的那几条换的是 task.Now()，换一个地方取墙上的钟就看不见了，所以在源码里再守一道。
// 看的是：task.Now()、UnixMilli 这一类取来的数，经过变量、字段、参数传到哪儿，拿去加减、比大小就报；只存下来、只问是不是 0 的不管。
func TestWaitsDoNotReadTheWallClock(t *testing.T) {
	var found []string
	var over struct{ Replace map[string]string } // 正在验改坏的那一版：看换上去的源码
	if path := os.Getenv("FW_OVERLAY"); path != "" {
		b, err := os.ReadFile(path)
		if err == nil {
			err = json.Unmarshal(b, &over)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"cmd/fw", "internal/proc", "internal/hook", "internal/host", "internal/task"} {
		files := map[string]*ast.File{}
		paths, _ := filepath.Glob("../../" + dir + "/*.go")
		set := token.NewFileSet()
		for _, p := range paths {
			if strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, "/fault.go") {
				continue
			}
			from, _ := filepath.Abs(p)
			if now := over.Replace[from]; now != "" {
				from = now
			}
			f, err := parser.ParseFile(set, from, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files[strings.TrimPrefix(p, "../../")] = f
		}
		if len(files) == 0 {
			t.Fatalf("%s 里没有源码，查不了", dir)
		}
		for _, line := range wallClock(set, files) {
			if where, _, _ := strings.Cut(line, "："); wallClockAllowed[where] == "" {
				found = append(found, line)
			}
		}
	}
	if len(found) > 0 {
		t.Errorf("这 %d 处拿墙上的钟算时间，又不在名单里：\n%s", len(found), strings.Join(found, "\n"))
	}
}

// 这一道自己管不管用：几种绕法都要认得出，正当的写法不能冤枉。
func TestWallClockIsSeenThroughDisguise(t *testing.T) {
	for _, c := range []struct {
		code string
		bad  bool
	}{
		{`func f(sent int64) bool { return task.Now()-sent > 5 }`, true},
		{`func f(sent int64) bool { return time.Now().UnixMilli() >= sent }`, true},
		{`func f(sent int64) bool { now := task.Now(); return now >= sent }`, true},
		{`func f(sent int64) bool { return time.Since(time.UnixMilli(sent)) > 5 }`, true},
		{`func f(s *state) bool { s.Next = task.Now(); return s.Next < s.End }`, true},
		{`func now() int64 { return time.Now().UnixMilli() }; func f(s int64) bool { return now() > s }`, true},
		{`func g(at int64) bool { return at > 5 }; func f() bool { return g(task.Now()) }`, true},
		{`func set(c *cache) { c.scanned = time.Now().Unix() }; func wait(c *cache, end int64) bool { return end < c.scanned }`, true},
		{`func f(e event, s *state) bool { return e.At - s.Sent > 5 }`, true},
		{`func f(sent time.Time) bool { return time.Since(sent) > 5 }`, false},
		{`func f(end time.Time) bool { return time.Now().Before(end) }`, false},
		{`func f(x line, path string, size int64) bool { return x.At.Before(path, size) }`, false},
		{`func f(e event, end time.Time) bool { return e.At.Before(end) }`, true},
		{`func f(e event, end time.Time) bool { return time.Time.Before(e.At, end) }`, true},
		{`var started = time.Now(); func mono() int64 { return time.Since(started).Milliseconds() }; func f(s int64) bool { return mono()-s > 5 }`, false},
		{`func f(s *state) bool { s.At = task.Now(); return s.At != 0 }`, false},
	} {
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, "x.go", "package x\n"+strings.ReplaceAll(c.code, "; func", "\nfunc"), 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := wallClock(set, map[string]*ast.File{"x.go": f}); (len(got) > 0) != c.bad {
			t.Errorf("%s：该报=%v，报的是 %v", c.code, c.bad, got)
		}
	}
}

// wallClock 列出这个包里拿墙上的钟加减、比大小的地方，一处一行：“文件 函数：第几行 哪个运算”。
func wallClock(set *token.FileSet, files map[string]*ast.File) (found []string) {
	carry := map[string]bool{"field At": true} // 流水、登记里的时刻
	var wall func(fn string, e ast.Expr) bool
	wall = func(fn string, e ast.Expr) bool {
		switch e := e.(type) {
		case *ast.Ident:
			return carry[fn+" "+e.Name]
		case *ast.SelectorExpr:
			return carry["field "+e.Sel.Name]
		case *ast.ParenExpr:
			return wall(fn, e.X)
		case *ast.UnaryExpr:
			return wall(fn, e.X)
		case *ast.BinaryExpr:
			return slices.Contains([]token.Token{token.ADD, token.SUB}, e.Op) && (wall(fn, e.X) || wall(fn, e.Y))
		case *ast.CallExpr:
			switch f := e.Fun.(type) {
			case *ast.Ident:
				return carry["returns "+f.Name] || f.Name == "int64" && len(e.Args) == 1 && wall(fn, e.Args[0])
			case *ast.SelectorExpr:
				if x, ok := f.X.(*ast.Ident); ok && x.Name == "time" {
					return slices.Contains([]string{"Unix", "UnixMilli", "UnixMicro"}, f.Sel.Name) // 从存下的数造回来的，没有单调的那一半
				}
				return slices.Contains([]string{"Unix", "UnixMilli", "UnixMicro", "UnixNano"}, f.Sel.Name) || carry["returns "+f.Sel.Name] || f.Sel.Name == "Now" && fmt.Sprint(f.X) == "task"
			}
		}
		return false
	}
	params := map[string][]string{}
	each := func(do func(path, fn string, n ast.Node)) {
		for _, path := range slices.Sorted(func(yield func(string) bool) {
			for p := range files {
				if !yield(p) {
					return
				}
			}
		}) {
			for _, d := range files[path].Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
					ast.Inspect(fn, func(n ast.Node) bool { do(path, fn.Name.Name, n); return true })
				}
			}
		}
	}
	each(func(_, fn string, n ast.Node) {
		if d, ok := n.(*ast.FuncDecl); ok {
			params[fn] = nil
			for _, p := range d.Type.Params.List {
				for _, name := range p.Names {
					params[fn] = append(params[fn], name.Name)
				}
			}
		}
	})
	for was := -1; was != len(carry); { // 一轮轮传，传到不再多为止
		was = len(carry)
		each(func(_, fn string, n ast.Node) {
			to := func(e ast.Expr) {
				switch e := e.(type) {
				case *ast.Ident:
					carry[fn+" "+e.Name] = true
				case *ast.SelectorExpr:
					carry["field "+e.Sel.Name] = true
				}
			}
			switch n := n.(type) {
			case *ast.AssignStmt:
				for i, right := range n.Rhs {
					if len(n.Lhs) == len(n.Rhs) && wall(fn, right) {
						to(n.Lhs[i])
					}
				}
			case *ast.ReturnStmt:
				for _, e := range n.Results {
					if wall(fn, e) && fn != "Now" {
						carry["returns "+fn] = true
					}
				}
			case *ast.CallExpr:
				name := ""
				switch f := n.Fun.(type) {
				case *ast.Ident:
					name = f.Name
				case *ast.SelectorExpr:
					name = f.Sel.Name
				}
				for i, a := range n.Args {
					if i < len(params[name]) && wall(fn, a) {
						carry[name+" "+params[name][i]] = true
					}
				}
			}
		})
	}
	isTime := func(e ast.Expr) bool {
		s, ok := e.(*ast.SelectorExpr)
		return ok && s.Sel.Name == "Time" && fmt.Sprint(s.X) == "time"
	}
	zero := func(e ast.Expr) bool { l, ok := e.(*ast.BasicLit); return ok && l.Value == "0" }
	each(func(path, fn string, n ast.Node) {
		what := ""
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if slices.Contains([]token.Token{token.ADD, token.SUB, token.LSS, token.LEQ, token.GTR, token.GEQ}, n.Op) && !zero(n.X) && !zero(n.Y) && (wall(fn, n.X) || wall(fn, n.Y)) {
				what = n.Op.String()
			}
		case *ast.CallExpr:
			f, ok := n.Fun.(*ast.SelectorExpr)
			// 时间的这几样都只收一个数，除非写成 time.Time.Before(a, b)。收两个的是别的“在前”，比如对话记录里的位置。
			if ok && (len(n.Args) == 1 || isTime(f.X)) && slices.Contains([]string{"Since", "Until", "Sub", "Before", "After"}, f.Sel.Name) && (wall(fn, f.X) || slices.ContainsFunc(n.Args, func(e ast.Expr) bool { return wall(fn, e) })) {
				what = f.Sel.Name
			}
		}
		if what != "" {
			found = append(found, fmt.Sprintf("%s %s：第 %d 行 %s", path, fn, set.Position(n.Pos()).Line, what))
		}
	})
	return found
}
