//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package nodepass

import (
	"os"
	"syscall"
)

// 密码库每次写入都会被原子替换。锁定固定的旁文件，确保 CLI 与管理台的
// 读、改、写覆盖整个临界区。只读操作可以直接读取替换前或替换后的完整文件。
func (s *Store) lock() (func(), error) {
	f, err := os.OpenFile(s.path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}
