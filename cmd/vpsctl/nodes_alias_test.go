package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hoshinojian/vpsctl/internal/config"
	"github.com/hoshinojian/vpsctl/internal/fleet"
)

func TestNodeAccountAlias(t *testing.T) {
	accounts := []config.Account{
		{Name: "main", Provider: "digitalocean", Token: "shared-placeholder"},
		{Name: "alias", Provider: "digitalocean", Token: "shared-placeholder"},
		{Name: "other", Provider: "digitalocean", Token: "another-placeholder"},
	}
	// -only alias 时结果中没有主账号，别名关系仍由完整配置确定。
	entries := []nodeEntry{{ServerJSON: fleet.ServerJSON{Account: "alias"}}, {ServerJSON: fleet.ServerJSON{Account: "other"}}}
	annotateAliases(entries, accounts)
	data, err := json.Marshal(entries)
	if err != nil || entries[0].Account != "alias" || entries[0].AccountAliasOf != "main" || strings.Count(string(data), "account_alias_of") != 1 || strings.Contains(string(data), "placeholder") {
		t.Fatalf("只输出别名关系: %s, err=%v", data, err)
	}
}
