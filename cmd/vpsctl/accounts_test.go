package main

// accounts list 的"同凭据"备注：token 复用的两条账号里，靠后那条注明节点并入谁——否则
// 用户看到它名下没有机器，会以为配置丢了或工具漏列。

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoshinojian/vpsctl/internal/config"
)

func accountsListOutput(t *testing.T, path string) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	listErr := accountsList([]string{"-accounts", path})
	os.Stdout = old
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if closeErr := r.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if listErr != nil {
		t.Fatalf("accounts list: %v", listErr)
	}
	return string(out)
}

func TestAccountsListNotesAlias(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.json")
	if err := config.Save(path, &config.File{Accounts: []config.Account{
		{Name: "team2", Provider: "digitalocean", Token: "t", SSHUser: "root", SSHPassword: "pw"},
		{Name: "team2-ci", Provider: "digitalocean", Token: "t"},
	}}); err != nil {
		t.Fatal(err)
	}
	out := accountsListOutput(t, path)
	rows := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(rows) != 3 {
		t.Fatalf("应为表头加两行: %q", out)
	}
	if !strings.HasPrefix(rows[1], "team2 ") || !strings.HasPrefix(rows[2], "team2-ci ") {
		t.Fatalf("行序应与配置一致: %q", out)
	}
	if !strings.Contains(rows[2], "与 team2 同凭据") {
		t.Errorf("别名账号应注明节点并入谁: %q", rows[2])
	}
	if strings.Contains(rows[1], "同凭据") {
		t.Errorf("主账号行不加备注: %q", rows[1])
	}
	if strings.Contains(out, "\tpw\t") || strings.Contains(out, "\tt\t") {
		t.Errorf("不得输出密码或 token 明文: %q", out)
	}
}

func TestTableReportsWriteFailure(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	tw := newOutputTable(w)
	tw.printf("ID\\tname\\n")
	if err := tw.flush(); err == nil {
		t.Fatal("输出管道关闭时需报错")
	}
}
