package task

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

type Record struct {
	PID     int        `json:"pid"`
	Born    int64      `json:"born"`
	Block   string     `json:"block"`
	SeatGen Generation `json:"seatGen,omitempty"`
}

func (r *Record) Load(path string) error {
	*r = Record{}
	if err := ReadJSON(path, r); err != nil {
		return err
	}
	if r.PID <= 1 || r.Born <= 0 {
		return fmt.Errorf("%s：缺少有效进程号或出生时间", path)
	}
	return nil
}

func (r *Record) Read(path string) bool {
	err := r.Load(path)
	if os.IsNotExist(err) {
		return false
	}
	Check(err)
	return true
}

func Lookup(pid int) Record {
	r, err := lookup(pid, false)
	Check(err)
	return r
}

func lookup(pid int, allowZombie bool) (Record, error) {
	if pid <= 0 {
		return Record{}, nil
	}
	k, e := SystemRead(func() (*unix.KinfoProc, error) {
		k, e := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if e == unix.EIO || e == unix.ESRCH {
			return nil, nil
		}
		return k, e
	})
	if k == nil && e == nil {
		return Record{}, nil
	}
	if e != nil {
		return Record{}, &os.PathError{Op: "查进程", Path: Num(pid), Err: e}
	}
	if int(k.Proc.P_pid) != pid || (!allowZombie && k.Proc.P_stat == 5) {
		return Record{}, nil
	}
	return Record{PID: pid, Born: k.Proc.P_starttime.Nano()}, nil
}

func SelfRecord() Record {
	r := Lookup(os.Getpid())
	if r.Born == 0 {
		panic("无法核对进程")
	}
	r.Block = os.Getenv("REX_BLOCK")
	return r
}

func (r Record) Alive() bool { return r.Born != 0 && Lookup(r.PID).Born == r.Born }

const ExitWait = 3 * time.Second

func WaitForExit(end time.Time, alive func() bool) error {
	for alive() {
		if !time.Now().Before(end) {
			return os.ErrDeadlineExceeded
		}
		time.Sleep(min(10*time.Millisecond, time.Until(end)))
	}
	return nil
}

func (r Record) signal(sig unix.Signal, end time.Time) error {
	if !r.Alive() {
		return nil
	}
	if err := unix.Kill(r.PID, sig); err != nil && err != unix.ESRCH {
		return fmt.Errorf("向进程 %d 发 %s：%w", r.PID, sig, err)
	}
	if err := WaitForExit(end, r.Alive); err != nil {
		return fmt.Errorf("等待进程 %d 退出：%w", r.PID, err)
	}
	return nil
}

func (r Record) Terminate(end time.Time) error {
	Point("term")
	// 给强杀和 drain 的三次核空留出时间（3×10ms 间隔加进程回收余量），免得宽限把期限用光。
	const killReserve = 200 * time.Millisecond
	now := time.Now()
	grace := now.Add(min(ExitWait, max(0, end.Sub(now)-killReserve)))
	if err := r.signal(unix.SIGTERM, grace); err != nil {
		if killErr := r.Kill(true, end); killErr != nil {
			return errors.Join(err, killErr)
		}
	}
	return nil
}

func (r Record) Kill(group bool, end time.Time) error {
	Point("kill")
	if group {
		return r.drain(end)
	}
	return r.signal(unix.SIGKILL, end)
}

func bootTime() int64 {
	if boot, err := unix.SysctlTimeval("kern.boottime"); err == nil {
		return boot.Nano()
	}
	// 沙箱可能不允许读开机时间。先取运行时长再取当前时间，估计值宁晚勿早。
	var uptime unix.Timespec
	Must(unix.ClockGettime(unix.CLOCK_MONOTONIC, &uptime))
	return time.Now().UnixNano() - uptime.Nano()
}

// Getsid 可在测试里替换，模拟查会话号时成员刚退出、号被复用。
var Getsid = unix.Getsid

func getsid(pid int) (int, error) { return Getsid(pid) }

// 组长不在时，自己的组仍属于它创建的会话。成员可能在列举后退出，查不准就重试。
func session(pids []int) (int, error) {
	sid := 0
	for _, pid := range pids {
		id, err := SystemRead(func() (int, error) {
			id, err := getsid(pid)
			return id, err
		})
		if err != nil {
			return 0, fmt.Errorf("无法核对进程 %d 的会话：%w", pid, err)
		}
		if sid != 0 && sid != id {
			return 0, errors.New("成员会话号不一致")
		}
		sid = id
	}
	return sid, nil
}

var errStaleGroup = errors.New("进程组身份已经失效")

func (r Record) drain(end time.Time) error {
	err := r.drainChecked(end)
	if errors.Is(err, errStaleGroup) {
		return nil
	}
	return err
}

func (r Record) drainChecked(end time.Time) error {
	if r.PID <= 1 || r.Born == 0 || r.PID == unix.Getpgrp() {
		return fmt.Errorf("无法核对进程组 %d", r.PID)
	}
	// 开机前的组号可能已经复用。校时会挪动开机时间，边界留一秒不发信号。
	// 旧身份失效，不是收空了。
	if r.Born <= bootTime()+int64(time.Second) {
		return errStaleGroup
	}
	end = time.Now().Add(min(ExitWait, time.Until(end)))
	attempted := false
	var cause error
	var strangerSID int
	var stranger []Record
	for quiet := 0; quiet < 3; {
		// 收组可能在后台执行，没有轮询的下一眼。只重试读取，绝不重放发信号。
		until := readUntil.Load()
		if until == nil && Role == "judge" {
			until = &end
		}
		group, err := readWithin(until, func() ([]unix.KinfoProc, error) {
			group, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", r.PID)
			return group, err
		})
		if err != nil {
			return fmt.Errorf("无法列出组 %d：%w", r.PID, &os.PathError{Op: "列进程组", Path: Num(r.PID), Err: err})
		}
		var live []int
		var members []Record
		for _, k := range group {
			if k.Proc.P_stat != 5 {
				live = append(live, int(k.Proc.P_pid))
				members = append(members, Record{PID: int(k.Proc.P_pid), Born: k.Proc.P_starttime.Nano()})
			}
		}
		if len(live) == 0 {
			// 只剩僵尸也算这一眼空；核空即返，不再凭组号起新观察。
			quiet++
			if quiet == 3 {
				return nil
			}
			// 来不及等满间隔就不凑这一眼。
			if time.Until(end) < 10*time.Millisecond {
				return fmt.Errorf("组 %d 清理超时，未确认已空：%w", r.PID, cmp.Or(cause, os.ErrDeadlineExceeded))
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		quiet = 0
		now := Lookup(r.PID)
		if now.Born != 0 && now.Born != r.Born {
			// 组长的号已经是别人的了：旧身份失效，不是收空了。
			return errStaleGroup
		}
		if now.Born == 0 {
			var sid int
			if sid, err = session(live); err == nil && sid != r.PID {
				// 查到别的会话可能是成员刚退、号给了别人，重列确认还是同一个人再放手。
				if sid == strangerSID && slices.ContainsFunc(members, func(m Record) bool { return slices.Contains(stranger, m) }) {
					// 确认是别人的组：旧身份失效，不是收空了。
					return errStaleGroup
				}
				if strangerSID != 0 && time.Now().After(end) {
					return fmt.Errorf("组 %d 清理超时，剩余进程 %v：无法核对成员会话", r.PID, live)
				}
				strangerSID, stranger = sid, members
				continue
			}
		}
		strangerSID, stranger = 0, nil
		if (attempted || err != nil) && time.Now().After(end) {
			return fmt.Errorf("组 %d 清理超时，剩余进程 %v：%w", r.PID, live, cmp.Or(err, cause, errors.New("已发信号，进程未退出")))
		}
		if err == nil {
			err = unix.Kill(-r.PID, unix.SIGKILL)
			if err == unix.ESRCH {
				err = nil
			} else if err == nil && !attempted && time.Until(end) < time.Millisecond {
				// 期限已过也发一次。内核接收信号后进程未必已经退出，留一拍再核对。
				time.Sleep(time.Millisecond)
			}
			attempted = true
		}
		cause = err
		if !time.Now().Before(end) {
			continue
		}
		time.Sleep(min(10*time.Millisecond, time.Until(end)))
	}
	return nil
}
