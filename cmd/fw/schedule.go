//go:build !fwtest

package main

import "time"

// Test-only rendezvous between the scripted terminal and the fault injector.
type faultSchedule struct{}

func (*faultSchedule) readyWait() time.Duration              { return time.Millisecond }
func (*faultSchedule) afterReady()                           {}
func (*faultSchedule) afterPoll(_ *runner, next int64) int64 { return next }

func (*faultSchedule) beforeRead(*runner, int64) {}
func (*faultSchedule) afterRead(*runner, int64)  {}

func paceAfterSubmit(string) {}
func paceReplayStart()       {}
