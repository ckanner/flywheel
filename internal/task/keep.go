package task

import (
	"path/filepath"
	"strconv"
	"strings"
)

func Keep() int {
	if Config.Keep > 0 {
		return Config.Keep
	}
	return 8
}

// 临时文件和探针的主人即使没来得及写完内容也能认出来。进程号必须和出生时间成对使用。
func ownedToken() string {
	r := SelfRecord()
	return Token() + "." + strconv.Itoa(r.PID) + "." + strconv.FormatInt(r.Born, 10)
}

func FileOwner(name string) Record {
	parts := strings.Split(filepath.Base(name), ".")
	n := len(parts)
	if n < 4 || !ValidInstance(parts[n-4]) || parts[n-1] != "tmp" && parts[n-1] != "json" {
		return Record{}
	}
	pid, e := strconv.Atoi(parts[n-3])
	born, f := strconv.ParseInt(parts[n-2], 10, 64)
	if e != nil || f != nil || pid <= 1 || born <= 0 {
		return Record{}
	}
	return Record{PID: pid, Born: born}
}
