//go:build !fwtest

package main

// Test-only rendezvous between the scripted terminal and the fault injector.
type faultSchedule struct{}

func (*faultSchedule) beforeRead(*runner, int64) {}
func (*faultSchedule) afterRead(*runner, int64)  {}
