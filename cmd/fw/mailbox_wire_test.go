package main

import "github.com/ckanner/flywheel/internal/proc"

// mailWire 把测试里看到的东西换成程序的说法。Home 程序还没有，接上以后加在这里。
func mailWire(s mailScene) proc.MailScene {
	return proc.MailScene{Op: s.Op, Client: s.Client, Stray: s.Stray, Box: s.Box, Place: s.Place, There: s.There, Me: s.Me, Moved: s.Moved, Busy: s.Busy}
}

func init() {
	mailVerdict = func(s mailScene) string { return mailWire(s).Verdict() }
}
