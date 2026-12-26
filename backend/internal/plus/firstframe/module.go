package firstframe

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/plus/plusconfig"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

// Service 首帧过滤模块服务：配置读写 + 三级开关判定 + 管理端按平台/分组查询与批量设置。
type Service struct {
	db  *sql.DB
	cfg *ConfigStore
}

// NewService 创建服务并缓存配置。
func NewService(db *sql.DB) *Service {
	return &Service{db: db, cfg: NewConfigStore(db)}
}

// Store 返回配置存储。
func (s *Service) Store() *ConfigStore { return s.cfg }

// Config 读取当前全局配置与版本。
func (s *Service) Config(ctx context.Context) (Config, int64, error) {
	cfg, ver, err := s.cfg.Get(ctx)
	if err != nil {
		return DefaultConfig(), 0, err
	}
	return cloneConfig(cfg), ver, nil
}

// cloneConfig 深拷贝 Groups：plusconfig 缓存里返回的是浅拷贝，任何改动都必须
// 在新 map 上做，避免与热路径读取并发读写同一个 map（致命错误）。
func cloneConfig(cfg Config) Config {
	next := Config{Enabled: cfg.Enabled, Groups: make(map[string]bool, len(cfg.Groups))}
	for k, v := range cfg.Groups {
		next.Groups[k] = v
	}
	return next
}

// Effective 纯判定：全局关全关；全局开时 账号 > 分组 > 全局。
func (s *Service) Effective(cfg Config, groupID int64, accountExtra map[string]any) bool {
	return Effective(cfg, groupID, accountExtra)
}

// SaveGlobal 保存全局开关与分组覆盖。
func (s *Service) SaveGlobal(ctx context.Context, req SaveGlobalRequest) (int64, error) {
	cfg, _, err := s.cfg.Get(ctx)
	if err != nil {
		return 0, err
	}
	next := Config{Enabled: req.Enabled, Groups: map[string]bool{}}
	if req.Groups != nil {
		for k, v := range req.Groups {
			next.Groups[strings.TrimSpace(k)] = v
		}
	} else if cfg.Groups != nil {
		// 未传 groups 时保留现有分组覆盖
		for k, v := range cfg.Groups {
			next.Groups[k] = v
		}
	}
	return s.cfg.Save(ctx, next, req.Version)
}

// SetGroupOverride 设置/清除单个分组覆盖。value=nil 表示恢复继承。
func (s *Service) SetGroupOverride(ctx context.Context, groupID int64, value *bool) error {
	if groupID <= 0 {
		return errInvalidGroupID
	}
	return s.SetGroupsOverrideBatch(ctx, []int64{groupID}, value)
}

// SetGroupsOverrideBatch 批量设置/清除分组覆盖（原子更新 plus_settings，乐观锁冲突时自动重试有限次）。
func (s *Service) SetGroupsOverrideBatch(ctx context.Context, groupIDs []int64, value *bool) error {
	ids, err := normalizePositiveIDs(groupIDs, errInvalidGroupID)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(platform, '')
		FROM groups
		WHERE id = ANY($1) AND deleted_at IS NULL`, pq.Array(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	found := make(map[int64]string, len(ids))
	for rows.Next() {
		var id int64
		var platform string
		if err := rows.Scan(&id, &platform); err != nil {
			return err
		}
		found[id] = platform
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(found) != len(ids) {
		return errGroupNotFound
	}
	for _, id := range ids {
		if !isGroupApplicable(found[id]) {
			return errPlatformNotApplicable
		}
	}

	for attempt := 0; attempt < 3; attempt++ {
		cfg, ver, err := s.cfg.Get(ctx)
		if err != nil {
			return err
		}
		next := cloneConfig(cfg)
		for _, id := range ids {
			key := strconv.FormatInt(id, 10)
			if value == nil {
				delete(next.Groups, key)
			} else {
				next.Groups[key] = *value
			}
		}
		if _, err := s.cfg.Save(ctx, next, ver); err != nil {
			if errors.Is(err, plusconfig.ErrVersionMismatch) && attempt < 2 {
				continue
			}
			return err
		}
		return nil
	}
	return nil
}

// SetAccountOverride 设置/清除单个账号覆盖（accounts.extra["first_frame_filter"]）。value=nil 表示删除 key 恢复继承。
func (s *Service) SetAccountOverride(ctx context.Context, accountID int64, value *bool) error {
	if accountID <= 0 {
		return errInvalidAccountID
	}
	return s.SetAccountsOverrideBatch(ctx, []int64{accountID}, value)
}

// SetAccountsOverrideBatch 批量设置/清除账号覆盖，同步更新关联的影子子账号（parent_account_id）并入队 scheduler_outbox。
func (s *Service) SetAccountsOverrideBatch(ctx context.Context, accountIDs []int64, value *bool) error {
	ids, err := normalizePositiveIDs(accountIDs, errInvalidAccountID)
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(platform, '')
		FROM accounts
		WHERE id = ANY($1) AND parent_account_id IS NULL AND deleted_at IS NULL`, pq.Array(ids))
	if err != nil {
		return err
	}
	defer rows.Close()
	found := make(map[int64]string, len(ids))
	for rows.Next() {
		var id int64
		var platform string
		if err := rows.Scan(&id, &platform); err != nil {
			return err
		}
		found[id] = platform
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(found) != len(ids) {
		return errAccountNotFound
	}
	for _, id := range ids {
		if !isAccountApplicable(found[id]) {
			return errPlatformNotApplicable
		}
	}

	// 一并更新父账号及其挂载的影子子账号（如 spark 维度影子号），并返回全部被更新的账号 ID 用于通知调度缓存刷新。
	var query string
	var args []any
	if value == nil {
		query = `
			UPDATE accounts
			SET extra = COALESCE(extra, '{}'::jsonb) - $2, updated_at = NOW()
			WHERE (id = ANY($1) OR parent_account_id = ANY($1)) AND deleted_at IS NULL
			RETURNING id`
		args = []any{pq.Array(ids), AccountExtraKey}
	} else {
		raw, _ := json.Marshal(*value)
		query = `
			UPDATE accounts
			SET extra = jsonb_set(COALESCE(extra, '{}'::jsonb), $2, $3::jsonb, true), updated_at = NOW()
			WHERE (id = ANY($1) OR parent_account_id = ANY($1)) AND deleted_at IS NULL
			RETURNING id`
		args = []any{pq.Array(ids), "{" + AccountExtraKey + "}", string(raw)}
	}
	uRows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	var affected []int64
	for uRows.Next() {
		var id int64
		if err := uRows.Scan(&id); err != nil {
			_ = uRows.Close()
			return err
		}
		affected = append(affected, id)
	}
	if err := uRows.Err(); err != nil {
		_ = uRows.Close()
		return err
	}
	_ = uRows.Close()
	if len(affected) == 0 {
		return errAccountNotFound
	}
	for _, id := range affected {
		if err := s.enqueueAccountChanged(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func normalizePositiveIDs(raw []int64, invalidErr error) ([]int64, error) {
	if len(raw) == 0 || len(raw) > 500 {
		return nil, invalidErr
	}
	seen := make(map[int64]struct{}, len(raw))
	out := make([]int64, 0, len(raw))
	for _, id := range raw {
		if id <= 0 {
			return nil, invalidErr
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

// enqueueAccountChanged 向 scheduler_outbox 写入 account_changed 事件，
// dedup_key 与 repository.enqueueSchedulerOutbox 的格式保持一致。
func (s *Service) enqueueAccountChanged(ctx context.Context, accountID int64) error {
	h := sha256.New()
	_, _ = h.Write([]byte(service.SchedulerOutboxEventAccountChanged))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.FormatInt(accountID, 10)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte{0})
	dedupKey := "scheduler_outbox:" + hex.EncodeToString(h.Sum(nil))
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO scheduler_outbox (event_type, account_id, dedup_key)
		VALUES ($1, $2, $3)
		ON CONFLICT (dedup_key) WHERE dedup_key IS NOT NULL DO NOTHING`,
		service.SchedulerOutboxEventAccountChanged, accountID, dedupKey)
	return err
}

// PlatformSummary 平台统计摘要（按 domain.Platforms 固定展示优先级返回全量平台 + composite，由 Applicable 标识是否支持首帧过滤）。
type PlatformSummary struct {
	Platform             string `json:"platform"`
	DisplayName          string `json:"display_name"`
	Applicable           bool   `json:"applicable"`
	SupportsGroups       bool   `json:"supports_groups"`
	SupportsAccounts     bool   `json:"supports_accounts"`
	GroupCount           int    `json:"group_count"`
	ActiveGroupCount     int    `json:"active_group_count"`
	GroupOverrideCount   int    `json:"group_override_count"`
	AccountCount         int    `json:"account_count"`
	ActiveAccountCount   int    `json:"active_account_count"`
	AccountOverrideCount int    `json:"account_override_count"`
}

// SettingsOverview 管理端总开关与适用平台概览。
type SettingsOverview struct {
	Config    Config            `json:"config"`
	Version   int64             `json:"version"`
	Platforms []PlatformSummary `json:"platforms"`
}

// GroupQuery 分组 Tab 查询条件（platform 必填且必须为适用平台）。
type GroupQuery struct {
	Platform string
	Status   string // "" | "active" | "inactive"
	Override string // "" | "inherit" | "on" | "off" | "overridden"
	Search   string
	Page     int
	PageSize int
}

// GroupRow 分组开关行。
type GroupRow struct {
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	Platform             string `json:"platform"`
	Applicable           bool   `json:"applicable"`
	Status               string `json:"status"`
	AccountCount         int    `json:"account_count"`
	AccountOverrideCount int    `json:"account_override_count"`
	Explicit             *bool  `json:"explicit"`         // nil = 继承全局（不适用平台恒为 nil）
	Effective            bool   `json:"effective"`        // 最终是否过滤
	EffectiveSource      string `json:"effective_source"` // global_off | group_on | group_off | inherit_global | not_applicable
}

// GroupListView 分组 Tab 分页返回。
type GroupListView struct {
	Config     Config     `json:"config"`
	Version    int64      `json:"version"`
	Platform   string     `json:"platform"`
	Applicable bool       `json:"applicable"`
	Items      []GroupRow `json:"items"`
	Total      int        `json:"total"`
	Page       int        `json:"page"`
	PageSize   int        `json:"page_size"`
}

// AccountGroupBrief 账号所属的有效（未软删除）分组摘要。
type AccountGroupBrief struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Status    string `json:"status"`
	Effective bool   `json:"effective"`
}

// AccountQuery 账号 Tab 查询条件（platform 必填且必须为适用平台）。
type AccountQuery struct {
	Platform string
	Group    string // ""(全部) | "ungrouped"(未分组) | "<group_id>"
	Status   string // "" | "active"(正常可调度) | "unschedulable"(未启用调度) | "throttled"(限流/临时不可调度) | "error" | "inactive"(停用/已过期)
	Override string // "" | "inherit" | "on" | "off" | "overridden"
	Search   string
	Page     int
	PageSize int
}

// AccountRow 账号开关行。
type AccountRow struct {
	ID              int64               `json:"id"`
	Name            string              `json:"name"`
	Platform        string              `json:"platform"`
	Applicable      bool                `json:"applicable"`
	Type            string              `json:"type"`
	Status          string              `json:"status"`
	Schedulable     bool                `json:"schedulable"`
	RuntimeStatus   string              `json:"runtime_status"` // active | unschedulable | temp_unschedulable | rate_limited | error | expired | inactive
	Groups          []AccountGroupBrief `json:"groups"`
	Explicit        *bool               `json:"explicit"`         // nil = 继承上级（不适用平台恒为 nil）
	Effective       bool                `json:"effective"`        // 最终是否过滤
	EffectiveMode   string              `json:"effective_mode"`   // on | off | partial
	EffectiveSource string              `json:"effective_source"` // global_off | account_on | account_off | inherit_group | inherit_group_partial | inherit_global | not_applicable
}

// PlatformGroupOption 账号 Tab 所属分组筛选器候选项。
type PlatformGroupOption struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	Status       string `json:"status"`
	AccountCount int    `json:"account_count"`
}

// AccountListView 账号 Tab 分页返回。
type AccountListView struct {
	Config         Config                `json:"config"`
	Version        int64                 `json:"version"`
	Platform       string                `json:"platform"`
	Applicable     bool                  `json:"applicable"`
	PlatformGroups []PlatformGroupOption `json:"platform_groups"`
	Items          []AccountRow          `json:"items"`
	Total          int                   `json:"total"`
	Page           int                   `json:"page"`
	PageSize       int                   `json:"page_size"`
}

// isGroupApplicable 判断分组是否支持首帧过滤（Anthropic、OpenAI 网关族平台及可路由至它们的 composite 组合分组）。
func isGroupApplicable(platform string) bool {
	p := strings.TrimSpace(platform)
	return isAccountApplicable(p) || p == domain.PlatformComposite
}

// isAccountApplicable 判断账号平台是否支持首帧过滤（Anthropic /v1/messages 网关与 OpenAI 多协议网关）。
func isAccountApplicable(platform string) bool {
	p := strings.TrimSpace(platform)
	return domain.UsesOpenAIGateway(p) || p == domain.PlatformAnthropic
}

// Overview 读取全局总开关配置与全量平台列表统计（严格对齐「创建分组」平台下拉框的展示优先级顺序）。
func (s *Service) Overview(ctx context.Context) (SettingsOverview, error) {
	cfg, ver, err := s.Config(ctx)
	if err != nil {
		return SettingsOverview{}, err
	}

	// 严格按 domain.Platforms() 固定展示顺序输出全量具体平台 + 分组专用的 composite，与「创建分组」下拉框保持完全一致。
	allSpecs := domain.Platforms()
	platforms := make([]PlatformSummary, 0, len(allSpecs)+1)
	idxByPlatform := make(map[string]int, len(allSpecs)+1)
	for _, spec := range allSpecs {
		idxByPlatform[spec.ID] = len(platforms)
		platforms = append(platforms, PlatformSummary{
			Platform:         spec.ID,
			DisplayName:      spec.DisplayName,
			Applicable:       isAccountApplicable(spec.ID),
			SupportsGroups:   true,
			SupportsAccounts: true,
		})
	}
	idxByPlatform[domain.PlatformComposite] = len(platforms)
	platforms = append(platforms, PlatformSummary{
		Platform:         domain.PlatformComposite,
		DisplayName:      "Composite",
		Applicable:       true,
		SupportsGroups:   true,
		SupportsAccounts: false,
	})

	// 聚合各平台下的未删除分组数量与单独覆盖数量。
	gRows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(platform, ''), COALESCE(status, 'active')
		FROM groups
		WHERE deleted_at IS NULL`)
	if err != nil {
		return SettingsOverview{}, err
	}
	defer gRows.Close()
	for gRows.Next() {
		var id int64
		var p, st string
		if err := gRows.Scan(&id, &p, &st); err != nil {
			return SettingsOverview{}, err
		}
		i, ok := idxByPlatform[strings.TrimSpace(p)]
		if !ok {
			continue
		}
		platforms[i].GroupCount++
		if st == domain.StatusActive {
			platforms[i].ActiveGroupCount++
		}
		if platforms[i].Applicable {
			if _, overridden := GroupOverride(cfg, id); overridden {
				platforms[i].GroupOverrideCount++
			}
		}
	}
	if err := gRows.Err(); err != nil {
		return SettingsOverview{}, err
	}

	// 聚合各平台下的未删除主账号数量与单独覆盖数量（排除影子子账号）。
	aRows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(platform, ''),
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'active' AND schedulable = TRUE),
			COUNT(*) FILTER (WHERE jsonb_typeof(extra -> $1) = 'boolean')
		FROM accounts
		WHERE deleted_at IS NULL AND parent_account_id IS NULL
		GROUP BY 1`, AccountExtraKey)
	if err != nil {
		return SettingsOverview{}, err
	}
	defer aRows.Close()
	for aRows.Next() {
		var p string
		var total, active, overridden int
		if err := aRows.Scan(&p, &total, &active, &overridden); err != nil {
			return SettingsOverview{}, err
		}
		i, ok := idxByPlatform[strings.TrimSpace(p)]
		if !ok || !platforms[i].SupportsAccounts {
			continue
		}
		platforms[i].AccountCount = total
		platforms[i].ActiveAccountCount = active
		if platforms[i].Applicable {
			platforms[i].AccountOverrideCount = overridden
		}
	}
	if err := aRows.Err(); err != nil {
		return SettingsOverview{}, err
	}

	return SettingsOverview{
		Config:    cfg,
		Version:   ver,
		Platforms: platforms,
	}, nil
}

// ListGroups 按平台分页查询分组开关列表（允许查询暂不适用平台以便只读展示，写操作仍在 SetGroupsOverrideBatch 拦截）。
func (s *Service) ListGroups(ctx context.Context, q GroupQuery) (GroupListView, error) {
	platform := strings.TrimSpace(q.Platform)
	if platform == "" {
		return GroupListView{}, errPlatformRequired
	}
	if !domain.IsGroupPlatform(platform) {
		return GroupListView{}, errInvalidPlatform
	}
	applicable := isGroupApplicable(platform)
	cfg, ver, err := s.Config(ctx)
	if err != nil {
		return GroupListView{}, err
	}
	page, pageSize := normalizePagination(q.Page, q.PageSize)

	conds := []string{`g.deleted_at IS NULL`, `g.platform = $1`}
	args := []any{platform}
	addArg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}

	switch strings.TrimSpace(q.Status) {
	case "active":
		conds = append(conds, `g.status = `+addArg(domain.StatusActive))
	case "inactive":
		conds = append(conds, `g.status <> `+addArg(domain.StatusActive))
	}
	if kw := strings.TrimSpace(q.Search); kw != "" {
		conds = append(conds, `g.name ILIKE `+addArg("%"+kw+"%"))
	}

	onIDs, offIDs := splitGroupOverrides(cfg)
	switch strings.TrimSpace(q.Override) {
	case "on":
		if !applicable || len(onIDs) == 0 {
			return emptyGroupListView(cfg, ver, platform, applicable, page, pageSize), nil
		}
		conds = append(conds, `g.id = ANY(`+addArg(pq.Array(onIDs))+`)`)
	case "off":
		if !applicable || len(offIDs) == 0 {
			return emptyGroupListView(cfg, ver, platform, applicable, page, pageSize), nil
		}
		conds = append(conds, `g.id = ANY(`+addArg(pq.Array(offIDs))+`)`)
	case "overridden":
		allIDs := append(append([]int64(nil), onIDs...), offIDs...)
		if !applicable || len(allIDs) == 0 {
			return emptyGroupListView(cfg, ver, platform, applicable, page, pageSize), nil
		}
		conds = append(conds, `g.id = ANY(`+addArg(pq.Array(allIDs))+`)`)
	case "inherit":
		if applicable {
			allIDs := append(append([]int64(nil), onIDs...), offIDs...)
			if len(allIDs) > 0 {
				conds = append(conds, `NOT (g.id = ANY(`+addArg(pq.Array(allIDs))+`))`)
			}
		}
	}

	where := `WHERE ` + strings.Join(conds, ` AND `)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM groups g `+where, args...).Scan(&total); err != nil {
		return GroupListView{}, err
	}

	extraKeyPH := addArg(AccountExtraKey)
	limitPH := addArg(pageSize)
	offsetPH := addArg((page - 1) * pageSize)

	sqlQuery := fmt.Sprintf(`
		SELECT g.id, g.name, COALESCE(g.platform, ''), COALESCE(g.status, 'active'),
			COALESCE((
				SELECT COUNT(*)
				FROM account_groups ag
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = g.id
			), 0) AS account_count,
			COALESCE((
				SELECT COUNT(*)
				FROM account_groups ag
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = g.id AND jsonb_typeof(a.extra -> %s) = 'boolean'
			), 0) AS account_override_count
		FROM groups g
		%s
		ORDER BY CASE WHEN g.status = 'active' THEN 0 ELSE 1 END, g.name ASC, g.id ASC
		LIMIT %s OFFSET %s`, extraKeyPH, where, limitPH, offsetPH)

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return GroupListView{}, err
	}
	defer rows.Close()

	items := make([]GroupRow, 0, pageSize)
	for rows.Next() {
		var r GroupRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Platform, &r.Status, &r.AccountCount, &r.AccountOverrideCount); err != nil {
			return GroupListView{}, err
		}
		r.Applicable = applicable
		if !applicable {
			r.AccountOverrideCount = 0
			r.Effective = false
			r.EffectiveSource = "not_applicable"
			items = append(items, r)
			continue
		}
		if v, ok := GroupOverride(cfg, r.ID); ok {
			vv := v
			r.Explicit = &vv
		}
		r.Effective, r.EffectiveSource = evaluateGroupEffective(cfg, r.Explicit)
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return GroupListView{}, err
	}

	return GroupListView{
		Config:     cfg,
		Version:    ver,
		Platform:   platform,
		Applicable: applicable,
		Items:      items,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
	}, nil
}

func emptyGroupListView(cfg Config, ver int64, platform string, applicable bool, page, pageSize int) GroupListView {
	return GroupListView{
		Config:     cfg,
		Version:    ver,
		Platform:   platform,
		Applicable: applicable,
		Items:      []GroupRow{},
		Total:      0,
		Page:       page,
		PageSize:   pageSize,
	}
}

func splitGroupOverrides(cfg Config) (onIDs, offIDs []int64) {
	for k, v := range cfg.Groups {
		id, err := strconv.ParseInt(strings.TrimSpace(k), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		if v {
			onIDs = append(onIDs, id)
		} else {
			offIDs = append(offIDs, id)
		}
	}
	return onIDs, offIDs
}

func evaluateGroupEffective(cfg Config, explicit *bool) (bool, string) {
	if !cfg.Enabled {
		return false, "global_off"
	}
	if explicit != nil {
		if *explicit {
			return true, "group_on"
		}
		return false, "group_off"
	}
	return true, "inherit_global"
}

// ListAccounts 按平台与分组分页查询账号开关列表（允许查询暂不适用平台以便只读展示，写操作仍在 SetAccountsOverrideBatch 拦截）。
func (s *Service) ListAccounts(ctx context.Context, q AccountQuery) (AccountListView, error) {
	platform := strings.TrimSpace(q.Platform)
	if platform == "" {
		return AccountListView{}, errPlatformRequired
	}
	if !domain.IsConcretePlatform(platform) {
		return AccountListView{}, errInvalidPlatform
	}
	applicable := isAccountApplicable(platform)
	cfg, ver, err := s.Config(ctx)
	if err != nil {
		return AccountListView{}, err
	}
	page, pageSize := normalizePagination(q.Page, q.PageSize)

	platformGroups, err := s.listPlatformGroupOptions(ctx, platform)
	if err != nil {
		return AccountListView{}, err
	}

	switch strings.TrimSpace(q.Override) {
	case "on", "off", "overridden":
		if !applicable {
			return AccountListView{
				Config:         cfg,
				Version:        ver,
				Platform:       platform,
				Applicable:     applicable,
				PlatformGroups: platformGroups,
				Items:          []AccountRow{},
				Total:          0,
				Page:           page,
				PageSize:       pageSize,
			}, nil
		}
	}

	conds := []string{
		`a.deleted_at IS NULL`,
		`a.parent_account_id IS NULL`,
		`a.platform = $1`,
	}
	args := []any{platform}
	addArg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}

	var filterGroupID int64
	groupParam := strings.TrimSpace(q.Group)
	if groupParam == "ungrouped" {
		// 仅看无任何有效（未软删除）分组关联的账号
		conds = append(conds, `NOT EXISTS (
			SELECT 1 FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
			WHERE ag.account_id = a.id
		)`)
	} else if groupParam != "" {
		gid, err := strconv.ParseInt(groupParam, 10, 64)
		if err != nil || gid <= 0 {
			return AccountListView{}, errInvalidGroupID
		}
		filterGroupID = gid
		conds = append(conds, `EXISTS (
			SELECT 1 FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
			WHERE ag.account_id = a.id AND ag.group_id = `+addArg(gid)+`
		)`)
	}

	switch strings.TrimSpace(q.Status) {
	case "active":
		conds = append(conds,
			`a.status = 'active'`,
			`a.schedulable = TRUE`,
			`(a.expires_at IS NULL OR a.expires_at > NOW() OR a.auto_pause_on_expired = FALSE)`,
			`(a.temp_unschedulable_until IS NULL OR a.temp_unschedulable_until <= NOW())`,
			`(a.rate_limit_reset_at IS NULL OR a.rate_limit_reset_at <= NOW())`,
			`(a.overload_until IS NULL OR a.overload_until <= NOW())`,
		)
	case "unschedulable":
		conds = append(conds, `a.status = 'active'`, `a.schedulable = FALSE`)
	case "throttled":
		conds = append(conds,
			`a.status = 'active'`,
			`a.schedulable = TRUE`,
			`((a.temp_unschedulable_until IS NOT NULL AND a.temp_unschedulable_until > NOW())
			  OR (a.rate_limit_reset_at IS NOT NULL AND a.rate_limit_reset_at > NOW())
			  OR (a.overload_until IS NOT NULL AND a.overload_until > NOW()))`,
		)
	case "error":
		conds = append(conds, `a.status = 'error'`)
	case "inactive":
		conds = append(conds, `(a.status NOT IN ('active', 'error') OR (a.expires_at IS NOT NULL AND a.expires_at <= NOW() AND a.auto_pause_on_expired = TRUE))`)
	}

	switch strings.TrimSpace(q.Override) {
	case "on":
		conds = append(conds, `a.extra -> `+addArg(AccountExtraKey)+` = 'true'::jsonb`)
	case "off":
		conds = append(conds, `a.extra -> `+addArg(AccountExtraKey)+` = 'false'::jsonb`)
	case "overridden":
		conds = append(conds, `jsonb_typeof(a.extra -> `+addArg(AccountExtraKey)+`) = 'boolean'`)
	case "inherit":
		conds = append(conds, `(a.extra IS NULL OR NOT (a.extra ? `+addArg(AccountExtraKey)+`) OR jsonb_typeof(a.extra -> `+addArg(AccountExtraKey)+`) <> 'boolean')`)
	}

	if kw := strings.TrimSpace(q.Search); kw != "" {
		conds = append(conds, `a.name ILIKE `+addArg("%"+kw+"%"))
	}

	where := `WHERE ` + strings.Join(conds, ` AND `)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts a `+where, args...).Scan(&total); err != nil {
		return AccountListView{}, err
	}

	limitPH := addArg(pageSize)
	offsetPH := addArg((page - 1) * pageSize)

	// 严格 JOIN groups g AND g.deleted_at IS NULL，彻底剔除已软删除幽灵分组 ID，既防止前端渲染 #id，也避免已删分组污染账号生效计算。
	sqlQuery := fmt.Sprintf(`
		SELECT a.id, a.name, COALESCE(a.platform, ''), COALESCE(a.type, ''), COALESCE(a.status, 'active'),
			a.schedulable, a.expires_at, a.auto_pause_on_expired,
			a.temp_unschedulable_until, a.rate_limit_reset_at, a.overload_until,
			COALESCE(a.extra, '{}'::jsonb),
			COALESCE((
				SELECT json_agg(
					json_build_object(
						'id', g.id,
						'name', g.name,
						'platform', COALESCE(g.platform, ''),
						'status', COALESCE(g.status, 'active')
					) ORDER BY g.name ASC, g.id ASC
				)
				FROM account_groups ag
				JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
				WHERE ag.account_id = a.id
			), '[]'::json)
		FROM accounts a
		%s
		ORDER BY CASE WHEN a.status = 'active' AND a.schedulable = TRUE THEN 0 WHEN a.status = 'active' THEN 1 ELSE 2 END, a.name ASC, a.id ASC
		LIMIT %s OFFSET %s`, where, limitPH, offsetPH)

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return AccountListView{}, err
	}
	defer rows.Close()

	now := time.Now()
	items := make([]AccountRow, 0, pageSize)
	for rows.Next() {
		var (
			r                   AccountRow
			expiresAt           sql.NullTime
			autoPauseOnExpired  bool
			tempUnschedUntil    sql.NullTime
			rateLimitResetAt    sql.NullTime
			overloadUntil       sql.NullTime
			extraBytes          []byte
			groupsBytes         []byte
		)
		if err := rows.Scan(
			&r.ID, &r.Name, &r.Platform, &r.Type, &r.Status,
			&r.Schedulable, &expiresAt, &autoPauseOnExpired,
			&tempUnschedUntil, &rateLimitResetAt, &overloadUntil,
			&extraBytes, &groupsBytes,
		); err != nil {
			return AccountListView{}, err
		}
		r.Applicable = applicable
		var extra map[string]any
		if len(extraBytes) > 0 {
			_ = json.Unmarshal(extraBytes, &extra)
		}
		_ = json.Unmarshal(groupsBytes, &r.Groups)
		if r.Groups == nil {
			r.Groups = []AccountGroupBrief{}
		}
		for i := range r.Groups {
			if isGroupApplicable(r.Groups[i].Platform) {
				r.Groups[i].Effective = Effective(cfg, r.Groups[i].ID, nil)
			}
		}
		r.RuntimeStatus = resolveAccountRuntimeStatus(
			now, r.Status, r.Schedulable, autoPauseOnExpired,
			nullTimePtr(expiresAt), nullTimePtr(tempUnschedUntil),
			nullTimePtr(rateLimitResetAt), nullTimePtr(overloadUntil),
		)
		if !applicable {
			r.Effective = false
			r.EffectiveMode = "off"
			r.EffectiveSource = "not_applicable"
			items = append(items, r)
			continue
		}
		if v, ok := AccountOverride(extra); ok {
			vv := v
			r.Explicit = &vv
		}
		r.Effective, r.EffectiveMode, r.EffectiveSource = evaluateAccountEffective(cfg, r.Explicit, r.Groups, filterGroupID)
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return AccountListView{}, err
	}

	return AccountListView{
		Config:         cfg,
		Version:        ver,
		Platform:       platform,
		Applicable:     applicable,
		PlatformGroups: platformGroups,
		Items:          items,
		Total:          total,
		Page:           page,
		PageSize:       pageSize,
	}, nil
}

// listPlatformGroupOptions 返回当前平台账号可挂载的分组列表（含该平台分组及关联了该平台账号的 composite 组合分组）。
func (s *Service) listPlatformGroupOptions(ctx context.Context, platform string) ([]PlatformGroupOption, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT g.id, g.name, COALESCE(g.platform, ''), COALESCE(g.status, 'active'),
			COUNT(a.id) AS account_count
		FROM groups g
		LEFT JOIN account_groups ag ON ag.group_id = g.id
		LEFT JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL AND a.platform = $1
		WHERE g.deleted_at IS NULL
		  AND (g.platform = $1 OR (g.platform = $2 AND EXISTS (
			SELECT 1 FROM account_groups ag2
			JOIN accounts a2 ON a2.id = ag2.account_id AND a2.deleted_at IS NULL AND a2.parent_account_id IS NULL
			WHERE ag2.group_id = g.id AND a2.platform = $1
		  )))
		GROUP BY g.id, g.name, g.platform, g.status
		ORDER BY CASE WHEN g.status = 'active' THEN 0 ELSE 1 END, g.name ASC, g.id ASC`,
		platform, domain.PlatformComposite)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PlatformGroupOption{}
	for rows.Next() {
		var item PlatformGroupOption
		if err := rows.Scan(&item.ID, &item.Name, &item.Platform, &item.Status, &item.AccountCount); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func nullTimePtr(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	t := nt.Time
	return &t
}

func resolveAccountRuntimeStatus(
	now time.Time,
	status string,
	schedulable bool,
	autoPauseOnExpired bool,
	expiresAt, tempUnschedUntil, rateLimitResetAt, overloadUntil *time.Time,
) string {
	switch strings.TrimSpace(status) {
	case "error":
		return "error"
	case "expired":
		return "expired"
	case "active":
		if autoPauseOnExpired && expiresAt != nil && !expiresAt.After(now) {
			return "expired"
		}
		if !schedulable {
			return "unschedulable"
		}
		if tempUnschedUntil != nil && tempUnschedUntil.After(now) {
			return "temp_unschedulable"
		}
		if (rateLimitResetAt != nil && rateLimitResetAt.After(now)) || (overloadUntil != nil && overloadUntil.After(now)) {
			return "rate_limited"
		}
		return "active"
	default:
		return "inactive"
	}
}

// evaluateAccountEffective 计算账号在当前视图（指定分组或跨分组）下的生效结果、模式与来源。
func evaluateAccountEffective(cfg Config, explicit *bool, groups []AccountGroupBrief, filterGroupID int64) (bool, string, string) {
	if !cfg.Enabled {
		return false, "off", "global_off"
	}
	if explicit != nil {
		if *explicit {
			return true, "on", "account_on"
		}
		return false, "off", "account_off"
	}
	if filterGroupID > 0 {
		if Effective(cfg, filterGroupID, nil) {
			return true, "on", "inherit_group"
		}
		return false, "off", "inherit_group"
	}
	if len(groups) == 0 {
		return true, "on", "inherit_global"
	}
	onCount := 0
	for _, g := range groups {
		if Effective(cfg, g.ID, nil) {
			onCount++
		}
	}
	switch {
	case onCount == len(groups):
		return true, "on", "inherit_group"
	case onCount == 0:
		return false, "off", "inherit_group"
	default:
		return true, "partial", "inherit_group_partial"
	}
}

// effectiveForAccount 账号的无过滤上下文生效状态（兼容单测调用）。
func effectiveForAccount(cfg Config, groupIDs []int64, extra map[string]any) bool {
	if !cfg.Enabled {
		return false
	}
	if v, ok := AccountOverride(extra); ok {
		return v
	}
	if len(groupIDs) == 0 {
		return true
	}
	for _, gid := range groupIDs {
		if v, ok := GroupOverride(cfg, gid); !ok || v {
			return true
		}
	}
	return false
}

func normalizePagination(page, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	} else if pageSize > 200 {
		pageSize = 200
	}
	return page, pageSize
}

var (
	errInvalidGroupID        = errors.New("无效的分组")
	errInvalidAccountID      = errors.New("无效的账号")
	errGroupNotFound         = errors.New("分组不存在")
	errAccountNotFound       = errors.New("账号不存在")
	errPlatformRequired      = errors.New("请先选择要查询的平台")
	errInvalidPlatform       = errors.New("未知的平台")
	errPlatformNotApplicable = errors.New("该平台不支持首帧过滤")
)

// Register 装配模块：挂管理端路由并注册 service 钩子。
func Register(db *sql.DB, admin *gin.RouterGroup) *Service {
	svc := NewService(db)
	NewHandler(svc).RegisterAdminRoutes(admin)
	service.SetPlusFirstFrameFilter(&serviceFilter{svc: svc})
	return svc
}

// serviceFilter 把模块能力暴露给 service 包（避免 service 反向依赖本包）。
type serviceFilter struct{ svc *Service }

func (f *serviceFilter) Enabled(ctx context.Context, groupID int64, accountExtra map[string]any) bool {
	if f == nil || f.svc == nil {
		return false
	}
	return Effective(f.svc.cfg.Cfg(ctx), groupID, accountExtra)
}

func (f *serviceFilter) NewSession(enabled bool) service.PlusFirstFrameSession {
	return NewSession(enabled)
}
