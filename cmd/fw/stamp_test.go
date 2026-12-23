package main

import (
	"bytes"
	"encoding/json"
	"os"

	"golang.org/x/sys/unix"

	"github.com/ckanner/flywheel/internal/task"
)

// 放进收件夹的每一条，都像真的那样写着自己哪一刻出生、哪一次开机；钩子还写着那时对话记录有多长。

var stampLast int64

// stampNow 是钩子和 fw ctl 一起来就读的那个钟，一回比一回大。
func stampNow() int64 {
	var ts unix.Timespec
	task.Must(unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts))
	stampLast = max(stampLast+1, ts.Nano())
	return stampLast
}

func stampBoot() string {
	b, err := unix.Sysctl("kern.bootsessionuuid")
	task.Must(err)
	return b
}

// saveIn 放一条进收件夹。自己写明了的不动；没写明哪一刻出生，就是现在。
func saveIn(path string, m any) {
	all := fields(m, map[string]any{"Born": stampNow(), "Boot": stampBoot()})
	if hook, _ := all["PID"].(json.Number); hook != "" && hook != "0" {
		if chat, _ := all["Path"].(string); chat != "" && all["ChatSize"] == nil {
			all["ChatSize"] = 0
			if i, err := os.Stat(chat); err == nil {
				all["ChatSize"] = i.Size()
			}
		}
	}
	task.Save(path, all)
}

// bornAt 写明一条是哪一刻出生的。
func bornAt(m task.Message, at int64) map[string]any {
	return fields(m, map[string]any{"Born": at})
}

// fields 把一条拆成一项一项，盖在 on 上面。数照原样留着：出生时刻有十九位，转成小数会丢掉末几位。
func fields(m any, on map[string]any) map[string]any {
	d := json.NewDecoder(bytes.NewReader(task.JSON(m)))
	d.UseNumber()
	task.Must(d.Decode(&on))
	return on
}
