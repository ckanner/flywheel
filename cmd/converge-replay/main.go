// Command converge-replay replays recorded review histories through
// internal/converge for the Flywheel 2.0 step-1 checks. It is a maintainer
// tool: it calls no model and only reads the data paths it is given.
package main

import (
	"os"

	"github.com/ckanner/flywheel/internal/converge/replay"
)

var exit = os.Exit

func main() { exit(replay.Main(os.Args[1:], os.Stdout, os.Stderr)) }
