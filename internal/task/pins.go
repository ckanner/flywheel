package task

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// 每次创建任务都有独立代号。旧任务在没有代号时，按任务目录区分。
func pinDir() string {
	id := Instance()
	if id == "" {
		id = fmt.Sprintf("%x", sha256.Sum256([]byte(Dir)))
	}
	if Instance() != "" && !ValidInstance(id) {
		Check(fmt.Errorf("无效的任务代号 %q", id))
	}
	return "refs/fw/" + id + "/"
}

func ownPins() map[string]string {
	prefix := pinDir()
	pins := map[string]string{}
	for line := range strings.Lines(git("", "", "for-each-ref", "--format=%(refname) %(objectname) %(symref)", prefix)) {
		name, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		oid, target, _ := strings.Cut(rest, " ")
		if target == "" && name == prefix+oid && oid != "" {
			pins[name] = oid
		}
	}
	return pins
}

// 永不挪用指向别处的引用。先看再带着旧对象号更新，检查和写入由 Git 一起完成。
func PinTree(code string) {
	if _, err := hex.DecodeString(code); err != nil || (len(code) != 40 && len(code) != 64) {
		Check(fmt.Errorf("无效的候选对象号 %q", code))
	}
	name := pinDir() + code
	// A pause can interrupt Git while the ref is locked. Revalidating an
	// existing direct pin is read-only, even if a writer left a lock. The
	// format in ownPins rejects symbolic refs and mismatched objects.
	if ownPins()[name] == code {
		git("", "", "cat-file", "-e", code)
		return
	}
	git("", "", "update-ref", "--no-deref", name, code, strings.Repeat("0", len(code)))
}

// 只扫这件任务里名称和对象号都对得上的树。即使列完以后被改指也不能误删。
func SweepPins(keep map[string]bool) {
	for name, oid := range ownPins() {
		if !keep[oid] {
			git("", "", "update-ref", "--no-deref", "-d", name, oid)
		}
	}
}
