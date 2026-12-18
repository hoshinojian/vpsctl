package main

// 破坏性批操作选目标的单测：
//   - delete --wait-gone（自愈收口 E 项）：等待集只收删除结果 OK 的台——失败台永不消失，
//     纳入等待集只会白耗超时。
//   - 同凭据账号条目的归并：盘点只拉主账号一份，同一台不会被选两遍。

import (
	"context"
	"testing"

	"github.com/hoshinojian/vpsctl/internal/fleet"
	"github.com/hoshinojian/vpsctl/internal/provider"
)

// 同凭据的两条账号（token 复用）：盘点只拉主账号一份清单，-tag 不带 -only 时同一台只选中
// 一次（原先两条各列一遍：台数确认翻倍、第二次操作必失败）；--ids 写别名照常解析并照
// 用户写的账号名执行。
func TestResolveTargetsMergesSameCredentials(t *testing.T) {
	// 各 provider 的 List 给自己名下的节点填自己的账号名
	main := &fakeLister{servers: []provider.Server{{ID: "7", Account: "team2", Tags: []string{"ciorch"}}}}
	alias := &fakeLister{servers: []provider.Server{{ID: "7", Account: "team2-ci", Tags: []string{"ciorch"}}}}
	clients := []fleet.AccountClient{
		{Name: "team2", Provider: main, CredKey: "k1"},
		{Name: "team2-ci", Provider: alias, CredKey: "k1"},
	}
	got, err := resolveTargets(context.Background(), clients, "ciorch", "")
	if err != nil || len(got) != 1 || got[0] != (fleet.Target{Account: "team2", ID: "7"}) {
		t.Fatalf("按 tag 选目标 = %+v err=%v", got, err)
	}
	if alias.calls != 0 {
		t.Errorf("别名账号不应再盘点一遍: calls=%d", alias.calls)
	}

	got, err = resolveTargets(context.Background(), clients, "", "team2-ci/7")
	if err != nil || len(got) != 1 || got[0] != (fleet.Target{Account: "team2-ci", ID: "7"}) {
		t.Errorf("--ids 写别名应照用户写的账号名解析: %+v err=%v", got, err)
	}
}

func TestOKTargetsOnlySuccessful(t *testing.T) {
	res := []fleet.OpResult{
		{Account: "a1", ID: "7", OK: true},
		{Account: "a1", ID: "8", OK: false, Error: "删除失败: 404"},
		{Account: "a2", ID: "9", OK: true},
	}
	got := okTargets(res)
	if len(got) != 2 {
		t.Fatalf("只应保留 OK 台: %+v", got)
	}
	if got[0] != (fleet.Target{Account: "a1", ID: "7"}) || got[1] != (fleet.Target{Account: "a2", ID: "9"}) {
		t.Errorf("等待集不符: %+v", got)
	}
	if got := okTargets([]fleet.OpResult{{Account: "a1", ID: "8", OK: false}}); len(got) != 0 {
		t.Errorf("全失败批次等待集应为空: %+v", got)
	}
	if got := okTargets(nil); len(got) != 0 {
		t.Errorf("空结果等待集应为空: %+v", got)
	}
}

func TestResolveRejectsRepeatedMachine(t *testing.T) {
	p := &fakeLister{servers: []provider.Server{{ID: "7", Account: "main"}}}
	clients := []fleet.AccountClient{{Name: "main", CredKey: "same", Provider: p}, {Name: "ci", CredKey: "same", Provider: p}}
	for _, ids := range []string{"main/7,main/7", "ci/7,main/7", ",,"} {
		if _, err := resolveTargets(t.Context(), clients, "", ids); err == nil {
			t.Errorf("应拒绝 %q", ids)
		}
	}
}
