// Package privatefile 统一写入可能含凭据的本地文件。
package privatefile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Write 用同目录的 0600 文件替换目标。直接覆写旧文件会继承旧权限，
// 中途写失败还可能丢失原文。已有符号链接保留，替换它指向的普通文件。
func Write(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		info, err = os.Stat(path)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info != nil && !info.Mode().IsRegular() {
		return fmt.Errorf("目标不是普通文件: %s", path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
