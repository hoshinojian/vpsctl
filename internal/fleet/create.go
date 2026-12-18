// Package fleet 实现跨账号批量编排：批量创建（含等待就绪与结果汇总）。
package fleet

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hoshinojian/vpsctl/internal/provider"
)

// AccountClient 把账号与其客户端绑定（provider 接口本身不含账号名）。
type AccountClient struct {
	Name         string
	ProviderName string
	Provider     provider.Provider
	// CredKey 是凭据身份（config.Account.CredKey）：几条账号的值相同，说明它们是同一朵云
	// 账号的几份配置（典型是 token 复用、一条带密码一条不带），列举节点时只算一份，见
	// ListingClients。空串表示未知，不参与归并。
	CredKey string
}

// Options 描述一次批量创建。
type Options struct {
	Clients    []AccountClient
	Count      int    // 每账号台数
	Prefix     string // 命名前缀
	StartIndex int    // 序号起始，默认 1
	Region     string
	Size       string
	Image      string
	SSHKeys    []string
	ExtraTags  []string // 自动追加 batch:<时间戳>
	UserData   string   // cloud-init 脚本，可空（全部账号共用）
	// UserDataByAccount 账号专属 user-data（如账号级密码注入），存在时优先于 UserData。
	UserDataByAccount map[string]string
	// UserDataByNode 节点专属 user-data（键为节点名，如每台一个随机密码），存在时优先于
	// UserDataByAccount 与 UserData。
	UserDataByNode map[string]string
	// LoginByNode 是 UserDataByNode 里那份登录凭据的结构化形式（键为节点名），给没有
	// cloud-init、只能靠平台接口设密码的提供商用。
	LoginByNode map[string]provider.Login
	// SSHPort 是建机时注入的 sshd 监听端口（0/22 = 不动缺省）。非缺省时写进
	// 自动生成的 cloud-init（见 CloudInit），并回填进结果 JSON 的 ssh_port，
	// 供 NMS 导入载荷逐节点取用。
	SSHPort int
	// Tunnel443 打开 ssh-over-443（远端 stunnel 桥到 SSHPort），供出口代理 TUN
	// 劫持直连 22 的本机经 443 接入（P68 家族）。需要 SSHPort 显式给出。
	Tunnel443 bool
	// AuthorizedKeys 注入到机器 authorized_keys（运维公钥，每行一条），供免密运维。
	AuthorizedKeys []string
	Monitoring     bool
	WaitTimeout    time.Duration // >0 时等待 active 且有公网 IPv4
	PollEvery      time.Duration // 轮询间隔，默认 5s
	Concurrency    int           // 单账号并发，默认 4
	Now            func() time.Time
}

// PlanEntry 是 dry-run 的单账号计划。
type PlanEntry struct {
	Account  string   `json:"account"`
	Provider string   `json:"provider"`
	Count    int      `json:"count"`
	Names    []string `json:"names"`
}

// BatchTag 生成批量标识（UTC 时间戳串），同时用作自动 tag（batch:<id>）。
func BatchTag(t time.Time) string {
	return t.UTC().Format("20060102T150405Z")
}

// SelectClients 按 only 过滤账号客户端；only 为空返回全部。
// 出现未知账号名时报错并列出可用名。
func SelectClients(clients []AccountClient, only []string) ([]AccountClient, error) {
	if len(only) == 0 {
		return clients, nil
	}
	byName := make(map[string]AccountClient, len(clients))
	names := make([]string, 0, len(clients))
	for _, c := range clients {
		byName[c.Name] = c
		names = append(names, c.Name)
	}
	sort.Strings(names)
	out := make([]AccountClient, 0, len(only))
	seen := make(map[string]bool, len(only))
	for _, n := range only {
		if seen[n] {
			return nil, fmt.Errorf("--only 重复指定账号 %q", n)
		}
		seen[n] = true
		c, ok := byName[n]
		if !ok {
			return nil, fmt.Errorf("账号 %q 不存在（可用: %s）", n, strings.Join(names, ", "))
		}
		out = append(out, c)
	}
	return out, nil
}

// NextStartIndex 返回避免与现有节点重名的下一个序号：
// 扫描名为 {prefix}-{account}-{region}-{NN} 的最大 NN + 1；无匹配时为 1。
func NextStartIndex(servers []provider.Server, prefix, account, region string) int {
	re, err := regexp.Compile("^" + regexp.QuoteMeta(prefix) + "-" + regexp.QuoteMeta(account) + "-" + regexp.QuoteMeta(region) + "-(\\d+)$")
	if err != nil {
		return 1
	}
	max := 0
	for _, s := range servers {
		if m := re.FindStringSubmatch(s.Name); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > max {
				max = n
			}
		}
	}
	return max + 1
}

// NamesFor 返回某个账号在本批里要创建的节点名；Plan、建机与建机前的置备（随机密码）
// 都从这里取，保证是同一套命名。
func (o Options) NamesFor(account string) []string {
	return Names(o.Prefix, account, o.Region, o.startIndex(), o.Count)
}

// Names 生成单账号的节点名序列：{prefix}-{account}-{region}-{NN}。
// region 进名是为了跨区域批次天然不重名——NMS 以名字作节点 id，同账号
// 跨区域同名会导致载荷重复 id 被整单拒绝（NMS2 pitfalls P69）。
func Names(prefix, account, region string, start, count int) []string {
	names := make([]string, 0, count)
	for i := 0; i < count; i++ {
		names = append(names, fmt.Sprintf("%s-%s-%s-%02d", prefix, account, region, start+i))
	}
	return names
}

// Plan 生成 dry-run 计划，不发任何 API 请求。
func Plan(o Options) ([]PlanEntry, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	entries := make([]PlanEntry, 0, len(o.Clients))
	for _, ac := range o.Clients {
		entries = append(entries, PlanEntry{
			Account:  ac.Name,
			Provider: ac.ProviderName,
			Count:    o.Count,
			Names:    o.NamesFor(ac.Name),
		})
	}
	return entries, nil
}

// RequestFor 组装某个账号下指定节点的建机请求。批量建机与建机前预检
// （cmd 的 --check）共用这一份，保证预检查的就是将要真发的那份请求。
func (o Options) RequestFor(ac AccountClient, name, batch string) provider.CreateRequest {
	userData := o.UserData
	if ud, ok := o.UserDataByAccount[ac.Name]; ok {
		userData = ud
	}
	if ud, ok := o.UserDataByNode[name]; ok {
		userData = ud
	}
	return provider.CreateRequest{
		Name: name, Region: o.Region, Size: o.Size, Image: o.Image,
		SSHKeys:    o.SSHKeys,
		Tags:       append(append([]string{}, o.ExtraTags...), "batch:"+batch),
		UserData:   userData,
		Monitoring: o.Monitoring,
		Login:      o.LoginByNode[name],
		SSHPort:    o.SSHPort, Tunnel443: o.Tunnel443, AuthorizedKeys: o.AuthorizedKeys,
	}
}

// ServerJSON 是结果 JSON 中的单台节点。
type ServerJSON struct {
	Account      string    `json:"account"`
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Status       string    `json:"status"`
	Region       string    `json:"region"`
	Size         string    `json:"size"`
	Image        string    `json:"image"`
	VCPUs        int       `json:"vcpus"`
	MemoryMB     int       `json:"memory_mb"`
	DiskGB       int       `json:"disk_gb"`
	PriceMonthly float64   `json:"price_monthly"`
	PriceHourly  float64   `json:"price_hourly,omitempty"` // 按量节点每小时的单价；包年包月 / 问不到价的不带
	Billing      string    `json:"billing,omitempty"`      // hourly 按量 / monthly 包年包月；不带 = 提供商没报
	ExpiresAt    time.Time `json:"expires_at,omitzero"`    // 包年包月节点的到期时间；按量节点不带
	AutoRenew    *bool     `json:"auto_renew,omitempty"`   // 包年包月节点是否自动续费；不带 = 未知
	Currency     string    `json:"currency,omitempty"`     // price_monthly 的币种；空 = USD，不同币种不可相加
	IPv4Public   string    `json:"ipv4_public,omitempty"`
	IPv4Private  string    `json:"ipv4_private,omitempty"`
	SSHPort      int       `json:"ssh_port,omitempty"` // 建机注入的 sshd 端口（缺省 0 = 未指定/22）
	Tags         []string  `json:"tags,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	Lat          float64   `json:"lat,omitempty"` // 等距投影用，未知区域为 0
	Lng          float64   `json:"lng,omitempty"`
}

// ErrorJSON 是结果 JSON 中的单条失败。
type ErrorJSON struct {
	OutcomeUnknown bool   `json:"outcome_unknown,omitempty"`
	Account        string `json:"account"`
	Name           string `json:"name"`
	Index          int    `json:"index"` // 账号内序号（含 StartIndex 偏移）
	Error          string `json:"error"`
}

// Result 是批量创建的完整结果；部分失败时 created 与 errors 并存。
type Result struct {
	Batch     string         `json:"batch"`
	Requested map[string]int `json:"requested"` // account -> 台数
	Created   []ServerJSON   `json:"created"`
	Errors    []ErrorJSON    `json:"errors"`
}

// Create 批量创建。除参数错误外不返回 error，逐台失败记录在 Result.Errors；
// 等待就绪超时的节点已真实存在，会同时出现在 created 与 errors 中。
func Create(ctx context.Context, o Options) (*Result, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	batch := BatchTag(now())
	res := &Result{Batch: batch, Requested: map[string]int{}}

	outs := make([]acctOut, len(o.Clients))
	var wg sync.WaitGroup
	for i, ac := range o.Clients {
		res.Requested[ac.Name] = o.Count
		wg.Add(1)
		go func(i int, ac AccountClient) {
			defer wg.Done()
			outs[i] = createAccount(ctx, o, ac, batch)
		}(i, ac)
	}
	wg.Wait()
	for _, out := range outs {
		res.Created = append(res.Created, out.created...)
		res.Errors = append(res.Errors, out.errs...)
	}
	sort.Slice(res.Created, func(a, b int) bool {
		if res.Created[a].Account != res.Created[b].Account {
			return res.Created[a].Account < res.Created[b].Account
		}
		return res.Created[a].Name < res.Created[b].Name
	})
	sort.Slice(res.Errors, func(a, b int) bool {
		if res.Errors[a].Account != res.Errors[b].Account {
			return res.Errors[a].Account < res.Errors[b].Account
		}
		return res.Errors[a].Name < res.Errors[b].Name
	})
	return res, nil
}

// acctOut 是单账号的创建产出，按账号并发收集后合并。
type acctOut struct {
	created []ServerJSON
	errs    []ErrorJSON
}

func createAccount(ctx context.Context, o Options, ac AccountClient, batch string) acctOut {
	out := acctOut{}
	names := o.NamesFor(ac.Name)
	// 按序号分配结果槽，工作协程数受单账号并发限制；取消后未开始的节点只记错误。
	created := make([]ServerJSON, len(names))
	failures := make([]error, len(names))
	workers := min(len(names), o.concurrency())
	var wg sync.WaitGroup
	var next atomic.Int64
	for range workers {
		wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= len(names) {
					return
				}
				if err := ctx.Err(); err != nil {
					failures[i] = err
					continue
				}
				s, err := ac.Provider.Create(ctx, o.RequestFor(ac, names[i], batch))
				if err != nil {
					failures[i] = err
					continue
				}
				if o.WaitTimeout > 0 {
					ws, werr := waitForActive(ctx, ac.Provider, s.ID, o.WaitTimeout, o.pollEvery())
					if werr != nil {
						failures[i] = fmt.Errorf("节点已创建（ID %s）但未就绪: %w", s.ID, werr)
					}
					if ws.ID != "" {
						s = ws
					}
				}
				created[i] = ToServerJSON(s)
				created[i].SSHPort = o.SSHPort
			}
		})
	}
	wg.Wait()
	for i, err := range failures {
		if err != nil {
			out.errs = append(out.errs, ErrorJSON{
				Account: ac.Name, Name: names[i], Index: o.startIndex() + i, Error: err.Error(),
				OutcomeUnknown: errors.Is(err, provider.ErrOutcomeUnknown),
			})
		}
		if err == nil || created[i].ID != "" {
			out.created = append(out.created, created[i])
		}
	}
	return out
}

// waitForActive 轮询直到 active 且有公网 IPv4，或超时/取消。
// 返回最后已知状态，便于调用方保留已创建节点信息。
func waitForActive(ctx context.Context, p provider.Provider, id string, timeout, every time.Duration) (provider.Server, error) {
	if every <= 0 {
		every = 5 * time.Second
	}
	wait, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last provider.Server
	var lastErr error
	for wait.Err() == nil {
		s, err := p.Get(wait, id)
		if wait.Err() != nil {
			break
		}
		if err == nil {
			last = s
			if s.Status == "active" && s.IPv4Public != "" {
				return s, nil
			}
		}
		lastErr = err
		select {
		case <-wait.Done():
		case <-time.After(every):
		}
	}
	if ctx.Err() != nil {
		return last, ctx.Err()
	}
	if lastErr != nil {
		return last, fmt.Errorf("等待 %v 超时，最近查询失败: %w", timeout, lastErr)
	}
	return last, fmt.Errorf("等待 %v 超时（状态 %q）: %w", timeout, last.Status, wait.Err())
}

// ToServerJSON 把提供商统一视图转为结果 JSON 形态（create 结果、list 子命令与管理台的
// 节点清单共用——管理台不要再抄一份，上次抄的那份漏了到期时间）。
func ToServerJSON(s provider.Server) ServerJSON {
	return ServerJSON{
		Account: s.Account, ID: s.ID, Name: s.Name, Status: s.Status,
		Region: s.Region, Size: s.Size, Image: s.Image,
		VCPUs: s.VCPUs, MemoryMB: s.MemoryMB, DiskGB: s.DiskGB,
		PriceMonthly: s.PriceMonthly,
		PriceHourly:  s.PriceHourly,
		Billing:      s.Billing,
		Currency:     s.Currency,
		ExpiresAt:    s.ExpiresAt,
		AutoRenew:    s.AutoRenew,
		IPv4Public:   s.IPv4Public, IPv4Private: s.IPv4Private,
		Tags: s.Tags, CreatedAt: s.CreatedAt,
		Lat: s.Lat, Lng: s.Lng,
	}
}

func (o Options) validate() error {
	if len(o.Clients) == 0 {
		return errors.New("fleet: 未提供任何账号客户端")
	}
	if o.Count <= 0 {
		return errors.New("fleet: count 必须 > 0")
	}
	if o.Prefix == "" {
		return errors.New("fleet: 命名前缀不能为空")
	}
	if o.Region == "" || o.Size == "" || o.Image == "" {
		return errors.New("fleet: region/size/image 均必填")
	}
	// P75：计划和实际创建必须在首个请求之前校验整批 user-data。
	for _, ac := range o.Clients {
		ud, ok := o.UserDataByAccount[ac.Name]
		if !ok {
			ud = o.UserData
		}
		if err := checkASCII(ud, ac.Name); err != nil {
			return err
		}
		if len(o.UserDataByNode) > 0 {
			for _, name := range o.NamesFor(ac.Name) {
				if err := checkASCII(o.UserDataByNode[name], ac.Name); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (o Options) startIndex() int {
	if o.StartIndex < 1 {
		return 1
	}
	return o.StartIndex
}

func (o Options) concurrency() int {
	if o.Concurrency < 1 {
		return 4
	}
	return o.Concurrency
}

func (o Options) pollEvery() time.Duration {
	if o.PollEvery <= 0 {
		return 5 * time.Second
	}
	return o.PollEvery
}

// checkASCII user-data 按**字节**拦截非 ASCII（P75：DO 链路对非 ASCII 字节做
// latin-1 roundtrip 二次编码，产生控制字符毁掉 cloud-init/YAML；合法 UTF-8 照样
// 中招——utf8.Valid 拦不住，必须按字节）。覆盖 UserData 与 UserDataByAccount 两条路。
func checkASCII(userData, account string) error {
	for i := 0; i < len(userData); i++ {
		if userData[i] > 0x7F {
			return fmt.Errorf("账号 %s 的 user-data 含非 ASCII 字节（offset %d）——P75：DO 链路会二次编码产生控制字符毁掉 cloud-init；请 ASCII 化内容或用 base64 包装", account, i)
		}
	}
	return nil
}
