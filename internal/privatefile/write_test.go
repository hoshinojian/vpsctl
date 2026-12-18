package privatefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReplaceLinkTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	link := filepath.Join(dir, "alias")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(path), link); err != nil {
		t.Skipf("不支持符号链接: %v", err)
	}
	if err := Write(link, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "new" {
		t.Fatalf("链接目标未更新: %v", err)
	}
	if _, err := os.Readlink(link); err != nil {
		t.Fatalf("链接被替换: %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		t.Fatalf("目录残留临时文件: %v", err)
	}
}

func TestDirectoryPreserved(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir, nil); err == nil {
		t.Fatal("应拒绝覆盖目录")
	}
	if _, err := os.ReadDir(dir); err != nil {
		t.Fatal(err)
	}
}
