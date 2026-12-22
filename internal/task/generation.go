package task

import "path/filepath"

type Generation string

func (g Generation) Matches(id Generation) bool {
	return g != "" && g == id
}

// 调用者持有本类登记的写锁。旧代收尾失败就保留原登记，发布新代成功后才能启动。
// 重放时用已落盘的代号，不再发号。
func (g Generation) Next(finish func(), publish func(Generation)) Generation {
	if g != "" {
		finish()
	}
	next := Generation(Token())
	publish(next)
	return next
}

func (g Generation) Valid() bool {
	return filepath.IsLocal(string(g)) && filepath.Base(string(g)) == string(g) && g != "."
}
