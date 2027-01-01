package task

import (
	"fmt"
	"math"
	"os"
	"strconv"
)

// A registered stage is the sole writer while its judge owns this task.
// The judge folds this lower bound into the event stream only after the
// whole worker group has stopped. No response or credentials live here.
type callCount struct {
	Instance string
	Calls    int
}

func ReservedCalls() (int, error) {
	var c callCount
	path := Dir + "call-count.json"
	if err := ReadJSON(path, &c); err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if c.Instance == "" || c.Instance != Instance() || c.Calls <= 0 {
		return 0, fmt.Errorf("%s 的任务编号或调用次数不符", path)
	}
	return c.Calls, nil
}

// A crash between reservation and exec spends one attempt conservatively.
// The base includes older receipts written before this counter existed.
func ReserveCall() error {
	if Role != "stage" || Config.Limits == nil {
		return nil
	}
	prior, err := ReservedCalls()
	if err != nil {
		return err
	}
	base, err := strconv.Atoi(os.Getenv("FW_CALL_BASE"))
	if err != nil || base < 0 || max(prior, base) == math.MaxInt || !ValidInstance(Instance()) {
		return fmt.Errorf("无法核对后台调用起点")
	}
	Save(Dir+"call-count.json", callCount{Instance(), max(prior, base) + 1})
	return nil
}
