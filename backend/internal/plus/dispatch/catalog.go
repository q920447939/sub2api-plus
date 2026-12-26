package dispatch

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// CatAccount 账号（只读上游 accounts）。不保存明文 Key，只保存凭证指纹 CredKey。
type CatAccount struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Platform    string    `json:"platform"`
	Type        string    `json:"type"`
	Status      string    `json:"status"`
	Schedulable bool      `json:"schedulable"`
	Concurrency int       `json:"concurrency"`
	BaseURL     string    `json:"base_url"`
	CredKey     string    `json:"-"`
	Rate        float64   `json:"rate_multiplier"`
	CreatedAt   time.Time `json:"created_at"`
	Groups      []int64   `json:"group_ids"`
	Priority    int       `json:"priority"`
	Direct      bool      `json:"direct"`     // 能否账号直连（API Key 类账号）
	DirectWhy   string    `json:"direct_why"` // 不能直连的原因
	Models      []string  `json:"models"`     // 模型映射里写了的模型（空 = 没配映射）

	incidentToken string // one-way digest only; never used for scheduling or serialization
	implicitBase  bool
	proxied       bool
	creds         map[string]any
	extra         map[string]any
	memo          *sync.Map // model → bool（目录快照会被多个请求共用，所以用并发安全的缓存）
}

// Supports 账号支不支持这个模型（和网关选号同一个判断）
func (a *CatAccount) Supports(model string) bool {
	if a.memo == nil {
		return service.PlusAccountSupportsModel(a.Platform, a.Type, a.creds, a.extra, model)
	}
	if v, ok := a.memo.Load(model); ok {
		b, _ := v.(bool)
		return b
	}
	v := service.PlusAccountSupportsModel(a.Platform, a.Type, a.creds, a.extra, model)
	a.memo.Store(model, v)
	return v
}

// Serving 是否参与调度（启用且调度已开启）
func (a *CatAccount) Serving() bool { return a.Status == "active" && a.Schedulable }

// CatGroup 分组（只读上游 groups）
type CatGroup struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Platform string  `json:"platform"`
	Status   string  `json:"status"`
	Accounts []int64 `json:"account_ids"`
}

// Active 分组是否启用（空状态按 active 处理，兼容测试桩）
func (g *CatGroup) Active() bool {
	return g != nil && (g.Status == "" || strings.EqualFold(g.Status, "active"))
}

// Catalog 账号 / 分组目录快照
type Catalog struct {
	Accounts         map[int64]*CatAccount
	Groups           map[int64]*CatGroup
	ArchivedAccounts map[int64]string
	ArchivedGroups   map[int64]string
	GroupIDs         []int64 // 按 id 排序
	complete         bool
	detComplete      bool
	byCred           map[string][]int64
}

func (c *Catalog) AccountName(id int64) string {
	if c == nil {
		return ""
	}
	if a := c.Accounts[id]; a != nil && a.Name != "" {
		return a.Name
	}
	return c.ArchivedAccounts[id]
}

func (c *Catalog) GroupName(id int64) string {
	if c == nil {
		return ""
	}
	if g := c.Groups[id]; g != nil && g.Name != "" {
		return g.Name
	}
	return c.ArchivedGroups[id]
}

// Aliases 和这个账号凭证相同的所有账号（含自己），按 id 升序
func (c *Catalog) Aliases(accountID int64) []int64 {
	a := c.Accounts[accountID]
	if a == nil {
		return nil
	}
	return c.byCred[a.CredKey]
}

// GroupsOf 账号所在分组名
func (c *Catalog) GroupNames(ids []int64) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if g := c.Groups[id]; g != nil {
			out = append(out, g.Name)
		}
	}
	return out
}

// CatalogSource 读取目录
type CatalogSource interface {
	LoadCatalog(ctx context.Context) (*Catalog, error)
	// Credential 账号直连用的凭证（只在执行时读取）
	Credential(ctx context.Context, accountID int64) (Credential, error)
}

// SQLCatalog 用原生 SQL 只读上游表
type SQLCatalog struct{ DB *sql.DB }

var _ CatalogSource = SQLCatalog{}

// directTypes 能直连的账号类型
var directTypes = map[string]bool{"apikey": true, "upstream": true}

// defaultBaseURL 各平台 API Key 账号不填地址时的官方地址
func defaultBaseURL(platform string) string {
	switch platform {
	case "anthropic":
		return "https://api.anthropic.com"
	case "openai":
		return "https://api.openai.com"
	case "gemini":
		return "https://generativelanguage.googleapis.com"
	}
	return ""
}

// credKey 凭证指纹：同一个地址 + Key 只测一次
func credKey(accountID int64, typ, baseURL, apiKey string) string {
	if !directTypes[typ] || apiKey == "" {
		return "acct:" + itoa(accountID)
	}
	sum := sha256.Sum256([]byte(normalizeBaseURL(baseURL) + "|" + apiKey))
	return hex.EncodeToString(sum[:8])
}

// normalizeBaseURL 去掉末尾的 / 和 /v1（请求路径由协议编解码器补全）
func normalizeBaseURL(u string) string {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	for _, suf := range []string{"/v1beta", "/v1"} {
		if strings.HasSuffix(strings.ToLower(u), suf) {
			u = u[:len(u)-len(suf)]
		}
	}
	return strings.TrimRight(u, "/")
}

func (s SQLCatalog) LoadCatalog(ctx context.Context) (*Catalog, error) {
	cat := &Catalog{Accounts: map[int64]*CatAccount{}, Groups: map[int64]*CatGroup{}, byCred: map[string][]int64{}}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT a.id, a.name, a.platform, a.type, a.status, a.schedulable, COALESCE(a.concurrency, 0),
		       COALESCE(a.credentials->>'base_url', ''), COALESCE(a.credentials->>'api_key', ''),
		       COALESCE(a.rate_multiplier, 1), a.created_at,
		       COALESCE(ARRAY(SELECT ag.group_id FROM account_groups ag WHERE ag.account_id = a.id ORDER BY ag.group_id), '{}'),
		       a.priority,
		       COALESCE(a.credentials, '{}'::jsonb) - ARRAY['api_key', 'access_token', 'refresh_token', 'id_token', 'session_key', 'cookie'],
		       COALESCE(a.extra, '{}'::jsonb), a.proxy_id IS NOT NULL,
               `+incidentIdentitySQL+`
		FROM accounts a WHERE a.deleted_at IS NULL ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			a           CatAccount
			key         string
			groups      pq.Int64Array
			creds, extr []byte
		)
		if err := rows.Scan(&a.ID, &a.Name, &a.Platform, &a.Type, &a.Status, &a.Schedulable, &a.Concurrency, &a.BaseURL, &key, &a.Rate, &a.CreatedAt, &groups,
			&a.Priority, &creds, &extr, &a.proxied, &a.incidentToken); err != nil {
			return nil, err
		}
		a.memo = &sync.Map{}
		_ = json.Unmarshal(creds, &a.creds)
		_ = json.Unmarshal(extr, &a.extra)
		if mm, ok := a.creds["model_mapping"].(map[string]any); ok {
			for k := range mm {
				a.Models = append(a.Models, k)
			}
			sort.Strings(a.Models)
		}
		a.Groups = []int64(groups)
		a.CredKey = credKey(a.ID, a.Type, a.BaseURL, key)
		switch {
		case !directTypes[a.Type]:
			a.DirectWhy = "不是 API Key 账号，暂不支持直连检测"
		case key == "":
			a.DirectWhy = "账号没有配置 API Key"
		case a.BaseURL == "" && defaultBaseURL(a.Platform) == "":
			a.DirectWhy = "账号没有配置地址"
		default:
			a.Direct = true
		}
		if a.BaseURL == "" {
			a.implicitBase = true
			a.BaseURL = defaultBaseURL(a.Platform)
		}
		acc := a
		cat.Accounts[a.ID] = &acc
		cat.byCred[a.CredKey] = append(cat.byCred[a.CredKey], a.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	grows, err := s.DB.QueryContext(ctx, `SELECT id, name, platform, COALESCE(status, 'active') FROM groups WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = grows.Close() }()
	for grows.Next() {
		var g CatGroup
		if err := grows.Scan(&g.ID, &g.Name, &g.Platform, &g.Status); err != nil {
			return nil, err
		}
		gg := g
		cat.Groups[g.ID] = &gg
		cat.GroupIDs = append(cat.GroupIDs, g.ID)
	}
	if err := grows.Err(); err != nil {
		return nil, err
	}
	for _, a := range cat.Accounts {
		for _, gid := range a.Groups {
			if g := cat.Groups[gid]; g != nil {
				g.Accounts = append(g.Accounts, a.ID)
			}
		}
	}
	for _, g := range cat.Groups {
		sort.Slice(g.Accounts, func(i, j int) bool { return g.Accounts[i] < g.Accounts[j] })
	}
	cat.complete = true
	return cat, nil
}

// Credential 账号直连用的凭证
type Credential struct {
	BaseURL     string
	APIKey      string
	Platform    string
	Type        string
	Credentials map[string]any // 原始凭证（用来按账号的模型映射换算模型名）
}

func (s SQLCatalog) Credential(ctx context.Context, accountID int64) (Credential, error) {
	var (
		c   Credential
		raw []byte
	)
	err := s.DB.QueryRowContext(ctx, `
		SELECT platform, type, COALESCE(credentials, '{}'::jsonb) FROM accounts WHERE id = $1 AND deleted_at IS NULL`, accountID).
		Scan(&c.Platform, &c.Type, &raw)
	if err == sql.ErrNoRows {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c.Credentials); err != nil {
		return c, err
	}
	c.BaseURL, _ = c.Credentials["base_url"].(string)
	c.APIKey, _ = c.Credentials["api_key"].(string)
	if strings.TrimSpace(c.BaseURL) == "" {
		c.BaseURL = defaultBaseURL(c.Platform)
	}
	return c, nil
}

// IsNew 账号是否在创建后 days 天内（新接入）
func (a *CatAccount) IsNew(days int, now time.Time) bool {
	return days > 0 && !a.CreatedAt.IsZero() && now.Sub(a.CreatedAt) < time.Duration(days)*24*time.Hour
}

// Account 按 id 取账号（目录为空时返回 nil）
func (c *Catalog) Account(id int64) *CatAccount {
	if c == nil {
		return nil
	}
	return c.Accounts[id]
}

// RealtimeUserRow 实时高并发/排队用户（基于 Redis 活跃用户索引）
type RealtimeUserRow struct {
	UserID      int64   `json:"user_id"`
	Email       string  `json:"email"`
	Username    string  `json:"username"`
	Keys        int     `json:"keys"`
	Concurrency int     `json:"concurrency"`
	Max         int     `json:"max"`
	Waiting     int     `json:"waiting"`
	LoadRate    float64 `json:"load_rate"`
}

// GroupConcurrency 分组与账号的实时并发快照（Redis 只读）
type GroupConcurrency struct {
	GroupSlots    map[int64]int
	GroupUsers    map[int64]int
	GroupKeys     map[int64]int
	AccountLoads  map[int64]*service.AccountLoadInfo
	RealtimeUsers map[int64][]RealtimeUserRow
}

type activeUserKeyRow struct {
	keyID    int64
	userID   int64
	groupID  int64
	email    string
	username string
	maxConc  int
}

type concurrencySource interface {
	ActiveUserIDs(ctx context.Context) []int64
	AccountsLoadBatch(ctx context.Context, accounts []service.AccountWithConcurrency) map[int64]*service.AccountLoadInfo
	APIKeyConcurrencyBatch(ctx context.Context, keyIDs []int64) map[int64]int
	UsersLoadBatch(ctx context.Context, users []service.UserWithConcurrency) map[int64]*service.UserLoadInfo
	QueryActiveUserKeys(ctx context.Context, activeUserIDs, groupIDs []int64) ([]activeUserKeyRow, error)
}

type opsConcurrencySource struct {
	db  *sql.DB
	ops *service.OpsService
}

func (s opsConcurrencySource) ActiveUserIDs(ctx context.Context) []int64 {
	return service.PlusActiveUserIDs(ctx, s.ops)
}

func (s opsConcurrencySource) AccountsLoadBatch(ctx context.Context, accounts []service.AccountWithConcurrency) map[int64]*service.AccountLoadInfo {
	return service.PlusAccountsLoadBatch(ctx, s.ops, accounts)
}

func (s opsConcurrencySource) APIKeyConcurrencyBatch(ctx context.Context, keyIDs []int64) map[int64]int {
	return service.PlusAPIKeyConcurrencyBatch(ctx, s.ops, keyIDs)
}

func (s opsConcurrencySource) UsersLoadBatch(ctx context.Context, users []service.UserWithConcurrency) map[int64]*service.UserLoadInfo {
	return service.PlusUsersLoadBatch(ctx, s.ops, users)
}

func (s opsConcurrencySource) QueryActiveUserKeys(ctx context.Context, activeUserIDs, groupIDs []int64) ([]activeUserKeyRow, error) {
	if s.db == nil || len(activeUserIDs) == 0 || len(groupIDs) == 0 {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT k.id, k.user_id, k.group_id, COALESCE(u.email, ''), COALESCE(u.username, ''), COALESCE(u.concurrency, 0)
		FROM api_keys k
		JOIN users u ON u.id = k.user_id
		WHERE k.deleted_at IS NULL
		  AND u.deleted_at IS NULL
		  AND k.status = 'active'
		  AND k.user_id = ANY($1)
		  AND k.group_id = ANY($2)`, pq.Array(activeUserIDs), pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []activeUserKeyRow
	for rows.Next() {
		var r activeUserKeyRow
		if err := rows.Scan(&r.keyID, &r.userID, &r.groupID, &r.email, &r.username, &r.maxConc); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Concurrency 读取指定分组的实时并发快照：
//  1. 上游账号侧并发通过 PlusAccountsLoadBatch 读取；
//  2. 用户/Key 侧并发先从 Redis concurrency:user:active_index 获取活跃用户 ID，
//     仅查询这些活跃用户在目标分组下的 api_keys；若活跃用户为空，零次 DB/Redis Key 批查。
func (c *Catalog) Concurrency(ctx context.Context, db *sql.DB, ops *service.OpsService, groupIDs []int64, withUsers bool) GroupConcurrency {
	if c == nil || ops == nil || len(groupIDs) == 0 {
		return GroupConcurrency{
			GroupSlots:    map[int64]int{},
			GroupUsers:    map[int64]int{},
			GroupKeys:     map[int64]int{},
			AccountLoads:  map[int64]*service.AccountLoadInfo{},
			RealtimeUsers: map[int64][]RealtimeUserRow{},
		}
	}
	return c.concurrencyWithSource(ctx, opsConcurrencySource{db: db, ops: ops}, groupIDs, withUsers)
}

func (c *Catalog) concurrencyWithSource(ctx context.Context, src concurrencySource, groupIDs []int64, withUsers bool) GroupConcurrency {
	out := GroupConcurrency{
		GroupSlots:    map[int64]int{},
		GroupUsers:    map[int64]int{},
		GroupKeys:     map[int64]int{},
		AccountLoads:  map[int64]*service.AccountLoadInfo{},
		RealtimeUsers: map[int64][]RealtimeUserRow{},
	}
	if c == nil || src == nil || len(groupIDs) == 0 {
		return out
	}

	// 1. 读取目标分组关联账号的上游槽位与排队数
	seenAcc := map[int64]bool{}
	accReqs := make([]service.AccountWithConcurrency, 0)
	for _, gid := range groupIDs {
		g := c.Groups[gid]
		if g == nil {
			continue
		}
		for _, aid := range g.Accounts {
			if seenAcc[aid] {
				continue
			}
			seenAcc[aid] = true
			if a := c.Accounts[aid]; a != nil {
				accReqs = append(accReqs, service.AccountWithConcurrency{ID: a.ID, MaxConcurrency: a.Concurrency})
			}
		}
	}
	if len(accReqs) > 0 {
		if m := src.AccountsLoadBatch(ctx, accReqs); m != nil {
			out.AccountLoads = m
		}
	}

	// 2. 先取活跃用户索引；无活跃用户时直接跳过 api_keys 查询和 Key/User 批查
	activeUserIDs := src.ActiveUserIDs(ctx)
	if len(activeUserIDs) == 0 {
		return out
	}

	keys, err := src.QueryActiveUserKeys(ctx, activeUserIDs, groupIDs)
	if err != nil {
		log.Printf("[plus.dispatch] query active user keys: %v", err)
		return out
	}
	if len(keys) == 0 {
		return out
	}

	keyIDs := make([]int64, 0, len(keys))
	userMax := map[int64]int{}
	userMeta := map[int64][2]string{}
	for _, k := range keys {
		keyIDs = append(keyIDs, k.keyID)
		userMax[k.userID] = k.maxConc
		userMeta[k.userID] = [2]string{k.email, k.username}
	}

	keyConcs := src.APIKeyConcurrencyBatch(ctx, keyIDs)
	userReqs := make([]service.UserWithConcurrency, 0, len(userMax))
	for uid, mc := range userMax {
		userReqs = append(userReqs, service.UserWithConcurrency{ID: uid, MaxConcurrency: mc})
	}
	userLoads := src.UsersLoadBatch(ctx, userReqs)

	type groupUserAgg struct {
		keys        int
		concurrency int
	}
	byGroupUser := map[int64]map[int64]*groupUserAgg{}
	for _, k := range keys {
		cval := keyConcs[k.keyID]
		out.GroupSlots[k.groupID] += cval
		if cval > 0 {
			out.GroupKeys[k.groupID]++
		}
		gu := byGroupUser[k.groupID]
		if gu == nil {
			gu = map[int64]*groupUserAgg{}
			byGroupUser[k.groupID] = gu
		}
		ua := gu[k.userID]
		if ua == nil {
			ua = &groupUserAgg{}
			gu[k.userID] = ua
		}
		ua.keys++
		ua.concurrency += cval
	}

	for gid, users := range byGroupUser {
		var rt []RealtimeUserRow
		for uid, ua := range users {
			waiting := 0
			if ul := userLoads[uid]; ul != nil {
				waiting = ul.WaitingCount
			}
			if ua.concurrency == 0 && waiting == 0 {
				continue
			}
			out.GroupUsers[gid]++
			if withUsers {
				maxC := userMax[uid]
				var lr float64
				if maxC > 0 {
					lr = round1(float64(ua.concurrency+waiting) * 100 / float64(maxC))
				}
				meta := userMeta[uid]
				rt = append(rt, RealtimeUserRow{
					UserID:      uid,
					Email:       meta[0],
					Username:    meta[1],
					Keys:        ua.keys,
					Concurrency: ua.concurrency,
					Max:         maxC,
					Waiting:     waiting,
					LoadRate:    lr,
				})
			}
		}
		if withUsers && len(rt) > 0 {
			sort.Slice(rt, func(i, j int) bool {
				li, lj := rt[i].Concurrency+rt[i].Waiting, rt[j].Concurrency+rt[j].Waiting
				if li != lj {
					return li > lj
				}
				if rt[i].Waiting != rt[j].Waiting {
					return rt[i].Waiting > rt[j].Waiting
				}
				if rt[i].Concurrency != rt[j].Concurrency {
					return rt[i].Concurrency > rt[j].Concurrency
				}
				return rt[i].UserID < rt[j].UserID
			})
			if len(rt) > 20 {
				rt = rt[:20]
			}
			out.RealtimeUsers[gid] = rt
		}
	}
	return out
}
