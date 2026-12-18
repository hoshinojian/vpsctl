package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hoshinojian/vpsctl/internal/config"
	"github.com/hoshinojian/vpsctl/internal/fleet"
	"github.com/hoshinojian/vpsctl/internal/nodepass"
	"github.com/hoshinojian/vpsctl/internal/provider"
)

// loadAccounts 解析并加载账号配置（含路径，供 serve 热更新账号落盘），
// 权限告警打到 stderr。
func loadAccounts(pathOverride string) (*config.File, string, error) {
	path, err := config.DefaultPath(pathOverride)
	if err != nil {
		return nil, "", err
	}
	f, warns, err := config.Load(path)
	if err != nil {
		return nil, "", err
	}
	for _, w := range warns {
		fmt.Fprintln(os.Stderr, "警告:", w)
	}
	return f, path, nil
}

// 带 --output 的子命令在调用云 API 前检查目标，避免覆盖本地配置与密码库。
func loadOutputAccounts(override, output string) (*config.File, string, error) {
	cfg, path, err := loadAccounts(override)
	if err != nil || output == "" {
		return cfg, path, err
	}
	out, err := os.Stat(output)
	if err != nil && !os.IsNotExist(err) {
		return nil, "", fmt.Errorf("--output: %w", err)
	}
	if os.IsNotExist(err) {
		if link, linkErr := os.Lstat(output); linkErr == nil && link.Mode()&os.ModeSymlink != 0 {
			return nil, "", fmt.Errorf("--output 不能是悬空的符号链接")
		}
		if _, dirErr := os.Stat(filepath.Dir(output)); dirErr != nil {
			return nil, "", fmt.Errorf("--output: %w", dirErr)
		}
	}
	if out != nil && out.IsDir() {
		return nil, "", fmt.Errorf("--output 不能指向目录")
	}
	store := nodepass.PathFor(path)
	for _, reserved := range []string{path, store, store + ".lock"} {
		if sameFile(output, out, reserved) {
			return nil, "", fmt.Errorf("--output 不能覆盖账号配置或密码库 %s", reserved)
		}
	}
	return cfg, path, nil
}

func sameFile(output string, info os.FileInfo, reserved string) bool {
	if info != nil {
		other, err := os.Stat(reserved)
		if err == nil && os.SameFile(info, other) {
			return true
		}
	}
	// 尚未创建密码库时也要比较目录身份，兼容相对路径与指向同一目录的链接。
	if filepath.Base(output) != filepath.Base(reserved) {
		return false
	}
	a, errA := os.Stat(filepath.Dir(output))
	b, errB := os.Stat(filepath.Dir(reserved))
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// buildClients 为每个账号构造客户端（带凭据身份：同凭据的几条账号列举节点时只算一份）。
func buildClients(cfg *config.File) ([]fleet.AccountClient, error) {
	clients := make([]fleet.AccountClient, 0, len(cfg.Accounts))
	for _, a := range cfg.Accounts {
		p, err := provider.New(a.Provider, a.Name, a.Credentials(), nil)
		if err != nil {
			return nil, fmt.Errorf("账号 %s: %w", a.Name, err)
		}
		clients = append(clients, fleet.AccountClient{
			Name: a.Name, ProviderName: a.Provider, Provider: p, CredKey: a.CredKey(),
		})
	}
	return clients, nil
}

// splitCSV 按逗号切分并去掉空片段。
func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseAccountFlags 只允许省略 --only 时默认全部账号。flag 遇到多余位置参数就停止解析，
// 如果不检查剩余参数，后面的 --only 也会被静默忽略。
func parseAccountFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%s 不接受位置参数，请核对选项", fs.Name())
	}
	var err error
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "only" && len(splitCSV(f.Value.String())) == 0 {
			err = fmt.Errorf("--only 不能为空")
		}
	})
	return err
}
