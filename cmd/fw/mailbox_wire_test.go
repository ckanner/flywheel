package main

import "github.com/ckanner/flywheel/internal/proc"

func mailWire(s mailScene) proc.MailScene {
	return proc.MailScene{Op: s.Op, Client: s.Client, Stray: s.Stray, Box: s.Box, Place: s.Place, There: s.There, Home: s.Home, Me: s.Me, Moved: s.Moved, Busy: s.Busy}
}

func init() {
	mailVerdict = func(s mailScene) string { return mailWire(s).Verdict() }
}
