//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package nodepass

import "sync"

// 无 flock 的平台至少保证同一进程里各 Store 的更新互斥。
var storeMu sync.Mutex

func (*Store) lock() (func(), error) {
	storeMu.Lock()
	return storeMu.Unlock, nil
}
