// Package config 加载 vpsctl 的多账号配置文件。
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hoshinojian/vpsctl/internal/privatefile"
	"github.com/hoshinojian/vpsctl/internal/provider"
)

// Account 是单个提供商账号的凭据描述。
// 凭据二选一：单 Token 型提供商（DigitalOcean）填 Token；密钥对型（腾讯云、阿里云）
// 填 AccessKey + SecretKey。哪类提供商该填哪个由各提供商自己校验。
// SSHUser/SSHPassword 可选：用于创建时注入密码（cloud-config）与
// `list --format nms` 导出 NMS 台账载荷（NMS 录入 ssh_password 必填）。
type Account struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Token    string `json:"token,omitempty"`
	// AccessKey 是腾讯云 SecretId / 阿里云 AccessKey ID；SecretKey 是对应的密钥。
	AccessKey   string `json:"access_key,omitempty"`
	SecretKey   string `json:"secret_key,omitempty"`
	SSHUser     string `json:"ssh_user,omitempty"`
	SSHPassword string `json:"ssh_password,omitempty"`
}

// Credentials 把账号凭据转成构造客户端用的形态。
func (a Account) Credentials() provider.Credentials {
	return provider.Credentials{Token: a.Token, AccessKey: a.AccessKey, SecretKey: a.SecretKey}
}

// CredKey 返回账号的"凭据身份"——提供商与凭据的哈希，不含明文。同一朵云账号在配置里
// 写了两条（token 复用：一条带 ssh_password 给 NMS 用，一条不带密码给 CI 的 user-data 用）
// 时两条的值相同，列举节点靠它归并成一份。凭据不全（没有 token、密钥对也不完整）返回
// 空串，调用方视为身份未知、不参与归并。
func (a Account) CredKey() string {
	var sum [sha256.Size]byte
	switch {
	case a.Token != "":
		sum = sha256.Sum256([]byte(a.Provider + "\x00token\x00" + a.Token))
	case a.AccessKey != "" && a.SecretKey != "":
		sum = sha256.Sum256([]byte(a.Provider + "\x00keypair\x00" + a.AccessKey + "\x00" + a.SecretKey))
	default:
		return ""
	}
	return hex.EncodeToString(sum[:])
}

// File 是 accounts.json 的顶层结构。
type File struct {
	Accounts []Account `json:"accounts"`
}

// DefaultPath 解析配置文件路径：override > 环境变量 VPSCTL_ACCOUNTS >
// ~/.config/vpsctl/accounts.json。override 支持 ~/ 前缀。
func DefaultPath(override string) (string, error) {
	if override == "" {
		override = os.Getenv("VPSCTL_ACCOUNTS")
	}
	if override == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("定位用户主目录: %w", err)
		}
		return filepath.Join(home, ".config", "vpsctl", "accounts.json"), nil
	}
	return expandHome(override)
}

// Load 读取并校验配置；返回配置与告警列表（如 token 文件权限过宽）。
func Load(path string) (*File, []string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, nil, fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if err := f.Validate(); err != nil {
		return nil, nil, fmt.Errorf("配置 %s 不合法: %w", path, err)
	}
	return &f, permWarnings(path), nil
}

// Validate 校验：accounts 非空、字段非空、账号名唯一。
func (f *File) Validate() error {
	if len(f.Accounts) == 0 {
		return errors.New("accounts 为空")
	}
	seen := make(map[string]bool, len(f.Accounts))
	for i, a := range f.Accounts {
		if a.Name == "" {
			return fmt.Errorf("accounts[%d].name 为空", i)
		}
		if seen[a.Name] {
			return fmt.Errorf("账号名 %q 重复", a.Name)
		}
		seen[a.Name] = true
		if a.Provider == "" {
			return fmt.Errorf("账号 %q 缺少 provider", a.Name)
		}
		switch {
		case a.Token == "" && a.AccessKey == "" && a.SecretKey == "":
			return fmt.Errorf("账号 %q 缺少 token（密钥对型提供商填 access_key/secret_key）", a.Name)
		case a.Token == "" && a.AccessKey == "":
			return fmt.Errorf("账号 %q 缺少 access_key", a.Name)
		case a.Token == "" && a.SecretKey == "":
			return fmt.Errorf("账号 %q 缺少 secret_key", a.Name)
		}
	}
	return nil
}

// Find 按账号名查找；不存在返回 nil。
func (f *File) Find(name string) *Account {
	for i := range f.Accounts {
		if f.Accounts[i].Name == name {
			return &f.Accounts[i]
		}
	}
	return nil
}

// Remove 删除账号；删除最后一个账号拒绝（配置要求 accounts 非空）。
func (f *File) Remove(name string) error {
	for i := range f.Accounts {
		if f.Accounts[i].Name == name {
			if len(f.Accounts) == 1 {
				return errors.New("不能删除最后一个账号（accounts 至少保留一个）")
			}
			f.Accounts = append(f.Accounts[:i], f.Accounts[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("账号 %q 不存在", name)
}

// Save 把配置写回 path（0600——文件含 token/密码）。整体覆盖：accounts.json
// 契约就是 {accounts:[…]}，没有需要保留的注释或扩展字段。
func Save(path string, f *File) error {
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("编码配置: %w", err)
	}
	data = append(data, '\n')
	return privatefile.Write(path, data)
}

func permWarnings(path string) []string {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return []string{fmt.Sprintf("配置文件 %s 权限为 %04o，含 API token，建议 chmod 600", path, perm)}
	}
	return nil
}

func expandHome(path string) (string, error) {
	if !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("展开 %s: %w", path, err)
	}
	return filepath.Join(home, path[2:]), nil
}
