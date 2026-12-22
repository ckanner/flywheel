package main

import "github.com/ckanner/flywheel/internal/proc"

func init() {
	mailVerdict = func(s mailScene) string { return proc.MailScene(s).Verdict() }
}
