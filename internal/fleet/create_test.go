package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hoshinojian/vpsctl/internal/provider"
)

// fakeProvider 只实现编排用到的 Create/Get/Power/ActionStatus/Delete，
// 其余方法不该被调用。
type fakeProvider struct {
	mu           sync.Mutex
	createErr    map[string]error             // 按名称注入创建失败
	getSeq       map[string][]provider.Server // 按 ID 依次返回的 Get 序列
	creates      []provider.CreateRequest
	powerCalls   []string // "id:action"
	actionStatus []string // ActionStatus 依次返回；耗尽后停驻最后一个
	statusIdx    int
	deletes      []string
	rebuilds     []string // "id@image"
	resizes      []string // "id@size disk=bool"
}

func (f *fakeProvider) Create(_ context.Context, req provider.CreateRequest) (provider.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, req)
	if err := f.createErr[req.Name]; err != nil {
		return provider.Server{}, err
	}
	return provider.Server{ID: "id-" + req.Name, Name: req.Name, Status: "new", Account: "x"}, nil
}

func (f *fakeProvider) Get(_ context.Context, id string) (provider.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seq := f.getSeq[id]
	if len(seq) == 0 {
		return provider.Server{}, errors.New("no seq for " + id)
	}
	s := seq[0]
	f.getSeq[id] = seq[1:]
	return s, nil
}

func (f *fakeProvider) List(context.Context) ([]provider.Server, error) {
	return nil, errors.New("unexpected")
}
func (f *fakeProvider) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, id)
	return nil
}
func (f *fakeProvider) Power(_ context.Context, id, action string) (provider.ActionRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.powerCalls = append(f.powerCalls, id+":"+action)
	return provider.ActionRef{ID: "act-" + id}, nil
}
func (f *fakeProvider) ActionStatus(_ context.Context, _ provider.ActionRef) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actionStatus) == 0 {
		return "completed", nil
	}
	s := f.actionStatus[f.statusIdx]
	if f.statusIdx < len(f.actionStatus)-1 {
		f.statusIdx++
	}
	return s, nil
}

func (f *fakeProvider) Rebuild(_ context.Context, id, image string) (provider.ActionRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rebuilds = append(f.rebuilds, id+"@"+image)
	return provider.ActionRef{ID: "reb-" + id}, nil
}

func (f *fakeProvider) Resize(_ context.Context, id, size string, disk bool) (provider.ActionRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resizes = append(f.resizes, fmt.Sprintf("%s@%s disk=%v", id, size, disk))
	return provider.ActionRef{ID: "rsz-" + id}, nil
}
func (f *fakeProvider) SSHKeys(context.Context) ([]provider.SSHKey, error) {
	return nil, errors.New("unexpected")
}
func (f *fakeProvider) Regions(context.Context) ([]provider.Region, error) {
	return nil, errors.New("unexpected")
}
func (f *fakeProvider) Sizes(context.Context) ([]provider.Size, error) {
	return nil, errors.New("unexpected")
}
func (f *fakeProvider) Images(context.Context) ([]provider.Image, error) {
	return nil, errors.New("unexpected")
}

func opts(clients ...AccountClient) Options {
	return Options{
		Clients: clients, Count: 2, Prefix: "vps",
		Region: "sgp1", Size: "s-1vcpu-1gb", Image: "ubuntu-24-04-x64",
	}
}

func TestSelectClients(t *testing.T) {
	clients := []AccountClient{
		{Name: "team2"}, {Name: "team3"}, {Name: "team4"},
	}

	got, err := SelectClients(clients, nil)
	if err != nil || len(got) != 3 {
		t.Fatalf("空 only 应返回全部: %v %v", got, err)
	}

	got, err = SelectClients(clients, []string{"team3"})
	if err != nil || len(got) != 1 || got[0].Name != "team3" {
		t.Fatalf("单账号过滤不符: %v %v", got, err)
	}

	got, err = SelectClients(clients, []string{"team4", "team2"})
	if err != nil || len(got) != 2 || got[0].Name != "team4" || got[1].Name != "team2" {
		t.Fatalf("多账号过滤不符: %v %v", got, err)
	}

	_, err = SelectClients(clients, []string{"team9"})
	if err == nil || !strings.Contains(err.Error(), "team9") || !strings.Contains(err.Error(), "team2") {
		t.Fatalf("未知账号应报错并列出可用名: %v", err)
	}
}

func TestNextStartIndex(t *testing.T) {
	servers := []provider.Server{
		{Name: "vps-team3-sgp1-01"}, {Name: "vps-team3-sgp1-07"}, {Name: "other-01"},
	}
	if got := NextStartIndex(servers, "vps", "team3", "sgp1"); got != 8 {
		t.Errorf("NextStartIndex = %d, want 8", got)
	}
	if got := NextStartIndex(servers, "vps", "team3", "lon1"); got != 1 {
		t.Errorf("同账号不同区域应为 1（跨区域不重名）, got %d", got)
	}
	if got := NextStartIndex(servers, "vps", "team4", "sgp1"); got != 1 {
		t.Errorf("无同名前缀应为 1, got %d", got)
	}
	if got := NextStartIndex(nil, "vps", "team3", "sgp1"); got != 1 {
		t.Errorf("空列表应为 1, got %d", got)
	}
}

func TestNames(t *testing.T) {
	got := Names("vps", "do-1", "sgp1", 1, 3)
	want := []string{"vps-do-1-sgp1-01", "vps-do-1-sgp1-02", "vps-do-1-sgp1-03"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Names = %v, want %v", got, want)
		}
	}
	got = Names("vps", "do-1", "sgp1", 12, 2)
	if got[0] != "vps-do-1-sgp1-12" || got[1] != "vps-do-1-sgp1-13" {
		t.Errorf("StartIndex 偏移不符: %v", got)
	}
	// P69 回归：同账号跨区域同 start-index 的名字必须互不相同。
	a := Names("soak", "team3", "lon1", 1, 2)
	b := Names("soak", "team3", "tor1", 1, 2)
	seen := map[string]bool{}
	for _, n := range append(append([]string{}, a...), b...) {
		if seen[n] {
			t.Fatalf("跨区域批次出现重名: %v + %v", a, b)
		}
		seen[n] = true
	}
}

func TestPlan(t *testing.T) {
	plan, err := Plan(opts(
		AccountClient{Name: "a1", ProviderName: "digitalocean", Provider: &fakeProvider{}},
		AccountClient{Name: "a2", ProviderName: "digitalocean", Provider: &fakeProvider{}},
	))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[0].Account != "a1" || plan[1].Account != "a2" {
		t.Fatalf("plan = %+v", plan)
	}
	if plan[0].Provider != "digitalocean" || plan[0].Count != 2 {
		t.Errorf("entry = %+v", plan[0])
	}
	if plan[0].Names[0] != "vps-a1-sgp1-01" || plan[1].Names[1] != "vps-a2-sgp1-02" {
		t.Errorf("计划命名不符: %+v", plan)
	}
}

func TestPlanValidate(t *testing.T) {
	o := opts(AccountClient{Name: "a1", Provider: &fakeProvider{}})
	o.Count = 0
	if _, err := Plan(o); err == nil {
		t.Error("count=0 应报错")
	}
	o = opts(AccountClient{Name: "a1", Provider: &fakeProvider{}})
	o.Region = ""
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "region") {
		t.Errorf("缺 region 应报错: %v", err)
	}
}

func TestCreateSuccess(t *testing.T) {
	now := time.Date(2026, 9, 4, 15, 30, 0, 0, time.UTC)
	o := opts(
		AccountClient{Name: "a1", ProviderName: "digitalocean", Provider: &fakeProvider{}},
		AccountClient{Name: "a2", ProviderName: "digitalocean", Provider: &fakeProvider{}},
	)
	o.Now = func() time.Time { return now }

	res, err := Create(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Batch != "20260904T153000Z" {
		t.Errorf("batch = %q", res.Batch)
	}
	if len(res.Created) != 4 || len(res.Errors) != 0 {
		t.Fatalf("created=%d errors=%d", len(res.Created), len(res.Errors))
	}
	if res.Requested["a1"] != 2 || res.Requested["a2"] != 2 {
		t.Errorf("requested = %+v", res.Requested)
	}
	// 排序后前两条是 a1
	if res.Created[0].Name != "vps-a1-sgp1-01" || res.Created[1].Name != "vps-a1-sgp1-02" ||
		res.Created[2].Name != "vps-a2-sgp1-01" {
		t.Errorf("命名/排序不符: %+v", res.Created)
	}
	if res.Created[0].ID != "id-vps-a1-sgp1-01" {
		t.Errorf("ID 不符: %+v", res.Created[0])
	}
}

func TestCreateTagsAndRequest(t *testing.T) {
	fp := &fakeProvider{}
	o := opts(AccountClient{Name: "a1", Provider: fp})
	o.Monitoring = true
	o.ExtraTags = []string{"env:lab"}
	o.Now = func() time.Time { return time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC) }

	if _, err := Create(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if len(fp.creates) != 2 {
		t.Fatalf("creates = %d", len(fp.creates))
	}
	for _, req := range fp.creates {
		if req.Region != "sgp1" || req.Size != "s-1vcpu-1gb" || req.Image != "ubuntu-24-04-x64" || !req.Monitoring {
			t.Errorf("请求不符: %+v", req)
		}
		wantTags := []string{"env:lab", "batch:20260904T000000Z"}
		if len(req.Tags) != 2 || req.Tags[0] != wantTags[0] || req.Tags[1] != wantTags[1] {
			t.Errorf("tags = %v, want %v", req.Tags, wantTags)
		}
	}
}

func TestCreatePartialFailure(t *testing.T) {
	fp := &fakeProvider{createErr: map[string]error{"vps-a1-sgp1-02": errors.New("429 rate limited")}}
	o := opts(AccountClient{Name: "a1", Provider: fp})

	res, err := Create(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 1 || res.Created[0].Name != "vps-a1-sgp1-01" {
		t.Errorf("created = %+v", res.Created)
	}
	if len(res.Errors) != 1 {
		t.Fatalf("errors = %+v", res.Errors)
	}
	e := res.Errors[0]
	if e.Account != "a1" || e.Name != "vps-a1-sgp1-02" || e.Index != 2 || !strings.Contains(e.Error, "429") {
		t.Errorf("error 条目不符: %+v", e)
	}
}

func TestCreateWaitActive(t *testing.T) {
	fp := &fakeProvider{getSeq: map[string][]provider.Server{
		"id-vps-a1-sgp1-01": {
			{ID: "id-vps-a1-sgp1-01", Name: "vps-a1-sgp1-01", Status: "new"},
			{ID: "id-vps-a1-sgp1-01", Name: "vps-a1-sgp1-01", Status: "active", IPv4Public: "203.0.113.9"},
		},
	}}
	o := opts(AccountClient{Name: "a1", Provider: fp})
	o.Count = 1
	o.WaitTimeout = 2 * time.Second
	o.PollEvery = time.Millisecond

	res, err := Create(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors = %+v", res.Errors)
	}
	s := res.Created[0]
	if s.Status != "active" || s.IPv4Public != "203.0.113.9" {
		t.Errorf("未等到 active: %+v", s)
	}
}

func TestCreateWaitTimeoutKeepsNode(t *testing.T) {
	fp := &fakeProvider{getSeq: map[string][]provider.Server{
		"id-vps-a1-sgp1-01": {
			{ID: "id-vps-a1-sgp1-01", Name: "vps-a1-sgp1-01", Status: "new"},
			{ID: "id-vps-a1-sgp1-01", Name: "vps-a1-sgp1-01", Status: "new"},
			{ID: "id-vps-a1-sgp1-01", Name: "vps-a1-sgp1-01", Status: "new"},
		},
	}}
	o := opts(AccountClient{Name: "a1", Provider: fp})
	o.Count = 1
	o.WaitTimeout = 50 * time.Millisecond
	o.PollEvery = time.Millisecond

	res, err := Create(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	// 节点已真实存在：created 与 errors 都要有
	if len(res.Created) != 1 || res.Created[0].Status != "new" {
		t.Errorf("created = %+v", res.Created)
	}
	if len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Error, "已创建") {
		t.Errorf("errors = %+v", res.Errors)
	}
}

// TestRequestFor：按节点的 user-data 与登录凭据优先于按账号 / 全局的；高位口、隧道、
// 运维公钥、批次标签原样带进建机请求——建机前预检查的就是这一份。
func TestRequestFor(t *testing.T) {
	ac := AccountClient{Name: "a1"}
	o := Options{
		UserData: "global", UserDataByAccount: map[string]string{"a1": "by-acct"},
		UserDataByNode: map[string]string{"n1": "by-node"},
		LoginByNode:    map[string]provider.Login{"n1": {User: "root", Password: "pw"}},
		Region:         "r", Size: "s", Image: "i", ExtraTags: []string{"env:lab"},
		SSHPort: 40222, Tunnel443: true, AuthorizedKeys: []string{"ssh-ed25519 AAAA"}, Monitoring: true,
	}
	got := o.RequestFor(ac, "n1", "b1")
	if got.Name != "n1" || got.Region != "r" || got.Size != "s" || got.Image != "i" || !got.Monitoring {
		t.Errorf("基础字段不符: %+v", got)
	}
	if got.UserData != "by-node" || got.Login != (provider.Login{User: "root", Password: "pw"}) {
		t.Errorf("应取节点专属的 user-data 与登录凭据: %+v", got)
	}
	if got.SSHPort != 40222 || !got.Tunnel443 || len(got.AuthorizedKeys) != 1 {
		t.Errorf("cloud-init 相关置备应原样带进请求: %+v", got)
	}
	if !slices.Equal(got.Tags, []string{"env:lab", "batch:b1"}) {
		t.Errorf("标签 = %v", got.Tags)
	}
	if other := o.RequestFor(ac, "n2", "b1"); other.UserData != "by-acct" || other.Login.Password != "" {
		t.Errorf("没有节点专属置备时应回落到账号级: %+v", other)
	}
	if global := o.RequestFor(AccountClient{Name: "a2"}, "n3", "b1"); global.UserData != "global" {
		t.Errorf("没有账号级置备时应回落到全局: %+v", global)
	}
}

func TestCreateValidatesWholeBatchBeforeFirstRequest(t *testing.T) {
	fp := &fakeProvider{}
	o := opts(AccountClient{Name: "a1", Provider: fp}, AccountClient{Name: "a2", Provider: fp})
	o.UserDataByNode = map[string]string{o.NamesFor("a2")[0]: "# 非 ASCII"}
	if _, err := Create(t.Context(), o); err == nil || len(fp.creates) != 0 {
		t.Fatalf("校验错误应拒绝整批: err=%v calls=%d", err, len(fp.creates))
	}
	if _, err := SelectClients(o.Clients, []string{"a1", "a1"}); err == nil {
		t.Error("重复账号会创建同名机器")
	}
}

func TestCancelledCreateDoesNotStartRequests(t *testing.T) {
	fp := &fakeProvider{}
	o := opts(AccountClient{Name: "a1", Provider: fp})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err := Create(ctx, o)
	if err != nil || len(fp.creates) != 0 || len(res.Errors) != o.Count {
		t.Fatalf("已取消的批次仍调用了 provider: calls=%d err=%v", len(fp.creates), err)
	}
}

func TestUncertainCreateJSON(t *testing.T) {
	fp := &fakeProvider{createErr: map[string]error{
		"vps-a1-sgp1-01": fmt.Errorf("create: %w", provider.ErrOutcomeUnknown),
		"vps-a1-sgp1-02": errors.New("quota"),
	}}
	res, err := Create(t.Context(), opts(AccountClient{Name: "a1", Provider: fp}))
	if err != nil || len(res.Errors) != 2 {
		t.Fatalf("result=%+v err=%v", res, err)
	}
	for i, item := range res.Errors {
		raw, err := json.Marshal(item)
		if err != nil || strings.Contains(string(raw), `"outcome_unknown":true`) != (i == 0) || i == 1 && strings.Contains(string(raw), "outcome_unknown") {
			t.Fatalf("error %d: %s, %v", i, raw, err)
		}
	}
}
