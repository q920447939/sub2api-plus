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
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/plus/plusconfig"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

// Service 首帧过滤模块服务：配置读写 + AND 三级门禁判定 + 存量迁移/孤儿清理 + 管理端按平台/分组查询与批量设置。
type Service struct {
	db           *sql.DB
	cfg          *ConfigStore
	migrateMu    sync.Mutex
	migratedFast atomic.Bool
}

// NewService 创建服务并缓存配置。
func NewService(db *sql.DB) *Service {
	return &Service{db: db, cfg: NewConfigStore(db)}
}

// Store 返回配置存储。
func (s *Service) Store() *ConfigStore { return s.cfg }

// Config 读取当前全局配置与版本（首次读取时自动执行一次存量 accounts.extra 迁移与清理）。
func (s *Service) Config(ctx context.Context) (Config, int64, error) {
	s.ensureLegacyExtraMigrated(ctx)
	cfg, ver, err := s.cfg.Get(ctx)
	if err != nil {
		return DefaultConfig(), 0, err
	}
	return cloneConfig(cfg), ver, nil
}

// RuntimeConfig 网关热路径读取配置（出错回退默认全关；首次读取后走 atomic 快路径零锁开销）。
func (s *Service) RuntimeConfig(ctx context.Context) Config {
	s.ensureLegacyExtraMigrated(ctx)
	return s.cfg.Cfg(ctx)
}

// cloneConfig 深拷贝 Groups / Accounts：plusconfig 缓存里返回的是浅拷贝，任何改动都必须
// 在新 map 上做，避免与热路径读取并发读写同一个 map（致命错误）。
func cloneConfig(cfg Config) Config {
	next := Config{
		Enabled:             cfg.Enabled,
		Groups:              make(map[string]bool, len(cfg.Groups)),
		Accounts:            make(map[string]bool, len(cfg.Accounts)),
		LegacyExtraMigrated: cfg.LegacyExtraMigrated,
	}
	for k, v := range cfg.Groups {
		if v {
			next.Groups[k] = true
		}
	}
	for k, v := range cfg.Accounts {
		if v {
			next.Accounts[k] = true
		}
	}
	return next
}

// Effective 纯判定：总开关关全关；总开关开时需 账号开启 ∧（无分组 或 分组开启）。
func (s *Service) Effective(cfg Config, groupID, accountID, parentAccountID int64) bool {
	return Effective(cfg, groupID, accountID, parentAccountID)
}

// ensureLegacyExtraMigrated 将旧版写入 accounts.extra["first_frame_filter"] 的显式开启主账号
// 一次性迁移进 plus_settings.accounts，并清除 accounts.extra 上的残留键，彻底消除上游编辑覆盖/复制继承/影子漏同步隐患。
func (s *Service) ensureLegacyExtraMigrated(ctx context.Context) {
	if s == nil || s.db == nil || s.migratedFast.Load() {
		return
	}
	s.migrateMu.Lock()
	defer s.migrateMu.Unlock()
	if s.migratedFast.Load() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	cfg, ver, err := s.cfg.Get(ctx)
	if err != nil {
		return
	}
	if cfg.LegacyExtraMigrated {
		s.migratedFast.Store(true)
		return
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(platform, ''), deleted_at IS NULL AND parent_account_id IS NULL,
			COALESCE((extra -> $1) = 'true'::jsonb, FALSE)
		FROM accounts
		WHERE extra ? $1`, AccountExtraKey)
	if err != nil {
		return
	}
	var migrateIDs []int64
	hasLegacyRows := false
	for rows.Next() {
		hasLegacyRows = true
		var (
			id              int64
			platform        string
			isActivePrimary bool
			enabled         bool
		)
		if scanErr := rows.Scan(&id, &platform, &isActivePrimary, &enabled); scanErr != nil {
			_ = rows.Close()
			return
		}
		if isActivePrimary && enabled && isAccountApplicable(platform) {
			migrateIDs = append(migrateIDs, id)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return
	}
	_ = rows.Close()

	// 若库中既无存量 extra 键、plus_settings 也尚未初始化（ver == 0），无需强行插入空配置行，直接置内存完成位即可；
	// 若已有配置行或确实存在需要迁移的旧 extra 键，则持久化 LegacyExtraMigrated=true。
	if !hasLegacyRows && ver == 0 {
		s.migratedFast.Store(true)
		return
	}

	saved := false
	for attempt := 0; attempt < 3; attempt++ {
		curCfg, curVer, gErr := s.cfg.Get(ctx)
		if gErr != nil {
			return
		}
		if curCfg.LegacyExtraMigrated {
			saved = true
			break
		}
		next := cloneConfig(curCfg)
		for _, id := range migrateIDs {
			next.Accounts[strconv.FormatInt(id, 10)] = true
		}
		next.LegacyExtraMigrated = true
		_ = s.pruneConfigInPlace(ctx, &next)
		if _, sErr := s.cfg.Save(ctx, next, curVer); sErr != nil {
			if errors.Is(sErr, plusconfig.ErrVersionMismatch) && attempt < 2 {
				continue
			}
			return
		}
		saved = true
		break
	}
	if !saved {
		return
	}

	if hasLegacyRows {
		s.cleanupLegacyAccountExtraColumn(ctx)
	}
	s.migratedFast.Store(true)
}

func (s *Service) cleanupLegacyAccountExtraColumn(ctx context.Context) {
	uRows, err := s.db.QueryContext(ctx, `
		UPDATE accounts
		SET extra = COALESCE(extra, '{}'::jsonb) - $1, updated_at = NOW()
		WHERE extra ? $1
		RETURNING id`, AccountExtraKey)
	if err != nil {
		return
	}
	var cleanedIDs []int64
	for uRows.Next() {
		var id int64
		if err := uRows.Scan(&id); err != nil {
			_ = uRows.Close()
			return
		}
		cleanedIDs = append(cleanedIDs, id)
	}
	_ = uRows.Close()
	for _, id := range cleanedIDs {
		_ = s.enqueueAccountChanged(ctx, id)
	}
}

// SaveGlobal 保存全局总开关（若显式携带 groups/accounts 则校验存在性与平台适用性，未携带则保留现值；保存前自动清理已删除/切走平台的孤儿 ID）。
func (s *Service) SaveGlobal(ctx context.Context, req SaveGlobalRequest) (int64, error) {
	s.ensureLegacyExtraMigrated(ctx)
	cfg, _, err := s.cfg.Get(ctx)
	if err != nil {
		return 0, err
	}
	next := Config{
		Enabled:             req.Enabled,
		Groups:              map[string]bool{},
		Accounts:            map[string]bool{},
		LegacyExtraMigrated: true,
	}
	if req.Groups != nil {
		normGroups, err := normalizeEnabledMap(req.Groups, errInvalidGroupKey)
		if err != nil {
			return 0, err
		}
		if ids := enabledIDsFromMap(normGroups); len(ids) > 0 {
			if err := s.validateApplicableGroupsExist(ctx, ids); err != nil {
				return 0, err
			}
		}
		next.Groups = normGroups
	} else {
		for k, v := range cfg.Groups {
			if v {
				next.Groups[k] = true
			}
		}
	}

	if req.Accounts != nil {
		normAccounts, err := normalizeEnabledMap(req.Accounts, errInvalidAccountKey)
		if err != nil {
			return 0, err
		}
		if ids := enabledIDsFromMap(normAccounts); len(ids) > 0 {
			if err := s.validateApplicableAccountsExist(ctx, ids); err != nil {
				return 0, err
			}
		}
		next.Accounts = normAccounts
	} else {
		for k, v := range cfg.Accounts {
			if v {
				next.Accounts[k] = true
			}
		}
	}

	if err := s.pruneConfigInPlace(ctx, &next); err != nil {
		return 0, err
	}
	return s.cfg.Save(ctx, next, req.Version)
}

// SetGroupOverride 设置单个分组开关（value != nil && *value 为开启；false 或 nil 均为关闭）。
func (s *Service) SetGroupOverride(ctx context.Context, groupID int64, value *bool) error {
	if groupID <= 0 {
		return errInvalidGroupID
	}
	return s.SetGroupsOverrideBatch(ctx, []int64{groupID}, value)
}

// SetGroupsOverrideBatch 批量设置分组开关（原子更新 plus_settings 并顺带清理孤儿 ID，乐观锁冲突自动重试）。
func (s *Service) SetGroupsOverrideBatch(ctx context.Context, groupIDs []int64, value *bool) error {
	s.ensureLegacyExtraMigrated(ctx)
	ids, err := normalizePositiveIDs(groupIDs, errInvalidGroupID)
	if err != nil {
		return err
	}
	if err := s.validateApplicableGroupsExist(ctx, ids); err != nil {
		return err
	}
	enable := value != nil && *value

	for attempt := 0; attempt < 3; attempt++ {
		cfg, ver, err := s.cfg.Get(ctx)
		if err != nil {
			return err
		}
		next := cloneConfig(cfg)
		next.LegacyExtraMigrated = true
		for _, id := range ids {
			key := strconv.FormatInt(id, 10)
			if enable {
				next.Groups[key] = true
			} else {
				delete(next.Groups, key)
			}
		}
		if err := s.pruneConfigInPlace(ctx, &next); err != nil {
			return err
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

// SetAccountOverride 设置单个账号开关（value != nil && *value 为开启；false 或 nil 均为关闭）。
func (s *Service) SetAccountOverride(ctx context.Context, accountID int64, value *bool) error {
	if accountID <= 0 {
		return errInvalidAccountID
	}
	return s.SetAccountsOverrideBatch(ctx, []int64{accountID}, value)
}

// SetAccountsOverrideBatch 批量设置账号开关（统一存 plus_settings.accounts，影子子账号在网关热路径按 parent_account_id 实时跟随母账号）。
func (s *Service) SetAccountsOverrideBatch(ctx context.Context, accountIDs []int64, value *bool) error {
	s.ensureLegacyExtraMigrated(ctx)
	ids, err := normalizePositiveIDs(accountIDs, errInvalidAccountID)
	if err != nil {
		return err
	}
	if err := s.validateApplicableAccountsExist(ctx, ids); err != nil {
		return err
	}
	enable := value != nil && *value

	for attempt := 0; attempt < 3; attempt++ {
		cfg, ver, err := s.cfg.Get(ctx)
		if err != nil {
			return err
		}
		next := cloneConfig(cfg)
		next.LegacyExtraMigrated = true
		for _, id := range ids {
			key := strconv.FormatInt(id, 10)
			if enable {
				next.Accounts[key] = true
			} else {
				delete(next.Accounts, key)
			}
		}
		if err := s.pruneConfigInPlace(ctx, &next); err != nil {
			return err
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

func (s *Service) validateApplicableGroupsExist(ctx context.Context, ids []int64) error {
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
	return nil
}

func (s *Service) validateApplicableAccountsExist(ctx context.Context, ids []int64) error {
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
	return nil
}

// pruneConfigInPlace 移除已软删除、变成影子子账号、或已修改为不适用平台的孤儿分组/账号 ID，
// 防止删除分组/账号或跨平台改组后残留脏配置甚至切回平台时“幽灵恢复”。
func (s *Service) pruneConfigInPlace(ctx context.Context, cfg *Config) error {
	if s == nil || s.db == nil || cfg == nil {
		return nil
	}
	if gIDs := enabledIDsFromMap(cfg.Groups); len(gIDs) > 0 {
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, COALESCE(platform, '')
			FROM groups
			WHERE id = ANY($1) AND deleted_at IS NULL`, pq.Array(gIDs))
		if err != nil {
			return err
		}
		validGroups := make(map[string]bool, len(gIDs))
		for rows.Next() {
			var id int64
			var platform string
			if err := rows.Scan(&id, &platform); err != nil {
				_ = rows.Close()
				return err
			}
			if isGroupApplicable(platform) {
				validGroups[strconv.FormatInt(id, 10)] = true
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		cfg.Groups = validGroups
	}

	if aIDs := enabledIDsFromMap(cfg.Accounts); len(aIDs) > 0 {
		rows, err := s.db.QueryContext(ctx, `
			SELECT id, COALESCE(platform, '')
			FROM accounts
			WHERE id = ANY($1) AND deleted_at IS NULL AND parent_account_id IS NULL`, pq.Array(aIDs))
		if err != nil {
			return err
		}
		validAccounts := make(map[string]bool, len(aIDs))
		for rows.Next() {
			var id int64
			var platform string
			if err := rows.Scan(&id, &platform); err != nil {
				_ = rows.Close()
				return err
			}
			if isAccountApplicable(platform) {
				validAccounts[strconv.FormatInt(id, 10)] = true
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		cfg.Accounts = validAccounts
	}
	return nil
}

// maybePrunePersistedStaleIDs 在管理端读取发现存量配置含有已删除/平台已变更的孤儿 ID 时做一次静默 CAS 回收。
func (s *Service) maybePrunePersistedStaleIDs(ctx context.Context, cfg Config, ver int64, validGroupIDs, validAccountIDs map[string]bool) (Config, int64) {
	if s == nil || s.db == nil || ver <= 0 {
		return cfg, ver
	}
	dirty := false
	for k, v := range cfg.Groups {
		if !v || !validGroupIDs[k] {
			dirty = true
			break
		}
	}
	if !dirty {
		for k, v := range cfg.Accounts {
			if !v || !validAccountIDs[k] {
				dirty = true
				break
			}
		}
	}
	if !dirty {
		return cfg, ver
	}
	next := cloneConfig(cfg)
	next.Groups = make(map[string]bool, len(validGroupIDs))
	for k := range cfg.Groups {
		if validGroupIDs[k] {
			next.Groups[k] = true
		}
	}
	next.Accounts = make(map[string]bool, len(validAccountIDs))
	for k := range cfg.Accounts {
		if validAccountIDs[k] {
			next.Accounts[k] = true
		}
	}
	if newVer, err := s.cfg.Save(ctx, next, ver); err == nil {
		return next, newVer
	}
	return next, ver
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

func enabledIDsFromMap(m map[string]bool) []int64 {
	if len(m) == 0 {
		return nil
	}
	out := make([]int64, 0, len(m))
	for k, v := range m {
		if !v {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimSpace(k), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		out = append(out, id)
	}
	return out
}

// enqueueAccountChanged 仅用于一次性清理旧版 accounts.extra["first_frame_filter"] 后通知刷新调度快照。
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
	Platform            string `json:"platform"`
	DisplayName         string `json:"display_name"`
	Applicable          bool   `json:"applicable"`
	SupportsGroups      bool   `json:"supports_groups"`
	SupportsAccounts    bool   `json:"supports_accounts"`
	GroupCount          int    `json:"group_count"`
	ActiveGroupCount    int    `json:"active_group_count"`
	GroupEnabledCount   int    `json:"group_enabled_count"`
	AccountCount        int    `json:"account_count"`
	ActiveAccountCount  int    `json:"active_account_count"`
	AccountEnabledCount int    `json:"account_enabled_count"`
}

// SettingsOverview 管理端总开关与适用平台概览。
type SettingsOverview struct {
	Config    Config            `json:"config"`
	Version   int64             `json:"version"`
	Platforms []PlatformSummary `json:"platforms"`
}

// GroupQuery 分组 Tab 查询条件（platform 必填）。
type GroupQuery struct {
	Platform string
	Status   string // "" | "active" | "inactive"
	Override string // "" | "on" | "off"（兼容 "overridden" -> "on", "inherit" -> "off"）
	Search   string
	Page     int
	PageSize int
}

// GroupRow 分组开关行。
type GroupRow struct {
	ID                  int64  `json:"id"`
	Name                string `json:"name"`
	Platform            string `json:"platform"`
	Applicable          bool   `json:"applicable"`
	Status              string `json:"status"`
	AccountCount        int    `json:"account_count"`         // 适用分组下仅统计适用平台主账号数（消除 composite / 混绑下非适用平台干扰）
	EnabledAccountCount int    `json:"enabled_account_count"` // 组内已开启过滤的适用主账号数
	Enabled             bool   `json:"enabled"`               // 本分组过滤开关（默认 false）
	Effective           bool   `json:"effective"`             // 当前是否已有可触发过滤的账号（总开关 && 本分组开 && 组内已开启账号 > 0）
	EffectiveMode       string `json:"effective_mode"`        // on | partial | pending_account | off
	EffectiveSource     string `json:"effective_source"`      // global_off | group_off | need_account_on | partial_accounts | both_on | not_applicable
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
	Enabled   bool   `json:"enabled"`   // 该分组开关是否已开启
	Effective bool   `json:"effective"` // 该账号走此分组流量时是否最终执行过滤（总开关 && 分组开 && 账号开）
}

// AccountQuery 账号 Tab 查询条件（platform 必填）。
type AccountQuery struct {
	Platform string
	Group    string // ""(全部) | "ungrouped"(未分组) | "<group_id>"
	Status   string // "" | "active"(正常可调度) | "unschedulable"(未启用调度) | "throttled"(限流/临时不可调度) | "error" | "inactive"(停用/已过期)
	Override string // "" | "on" | "off"（兼容 "overridden" -> "on", "inherit" -> "off"）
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
	Enabled         bool                `json:"enabled"`          // 本账号过滤开关（默认 false）
	Effective       bool                `json:"effective"`        // 最终是否过滤
	EffectiveMode   string              `json:"effective_mode"`   // on | partial | off
	EffectiveSource string              `json:"effective_source"` // global_off | account_off | need_group_on | partial_groups | both_on | ungrouped_account_on | not_applicable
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

// applicableAccountPlatforms 动态收集当前支持首帧过滤的全量具体账号平台。
func applicableAccountPlatforms() []string {
	specs := domain.Platforms()
	out := make([]string, 0, len(specs))
	for _, spec := range specs {
		if isAccountApplicable(spec.ID) {
			out = append(out, spec.ID)
		}
	}
	return out
}

// Overview 读取全局总开关配置与全量平台列表统计（同时静默清理已软删除或已切换至不适用平台的孤儿 ID）。
func (s *Service) Overview(ctx context.Context) (SettingsOverview, error) {
	cfg, ver, err := s.Config(ctx)
	if err != nil {
		return SettingsOverview{}, err
	}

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

	validEnabledGroups := make(map[string]bool, len(cfg.Groups))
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
		if platforms[i].Applicable && GroupEnabled(cfg, id) {
			platforms[i].GroupEnabledCount++
			validEnabledGroups[strconv.FormatInt(id, 10)] = true
		}
	}
	if err := gRows.Err(); err != nil {
		return SettingsOverview{}, err
	}

	validEnabledAccounts := make(map[string]bool, len(cfg.Accounts))
	enabledAccountIDs := enabledIDsFromMap(cfg.Accounts)
	aRows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(platform, ''),
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'active' AND schedulable = TRUE),
			COUNT(*) FILTER (WHERE id = ANY($1))
		FROM accounts
		WHERE deleted_at IS NULL AND parent_account_id IS NULL
		GROUP BY 1`, pq.Array(enabledAccountIDs))
	if err != nil {
		return SettingsOverview{}, err
	}
	defer aRows.Close()
	for aRows.Next() {
		var p string
		var total, active, enabledCnt int
		if err := aRows.Scan(&p, &total, &active, &enabledCnt); err != nil {
			return SettingsOverview{}, err
		}
		i, ok := idxByPlatform[strings.TrimSpace(p)]
		if !ok || !platforms[i].SupportsAccounts {
			continue
		}
		platforms[i].AccountCount = total
		platforms[i].ActiveAccountCount = active
		if platforms[i].Applicable {
			platforms[i].AccountEnabledCount = enabledCnt
		}
	}
	if err := aRows.Err(); err != nil {
		return SettingsOverview{}, err
	}

	if len(enabledAccountIDs) > 0 {
		vRows, err := s.db.QueryContext(ctx, `
			SELECT id, COALESCE(platform, '')
			FROM accounts
			WHERE id = ANY($1) AND deleted_at IS NULL AND parent_account_id IS NULL`, pq.Array(enabledAccountIDs))
		if err != nil {
			return SettingsOverview{}, err
		}
		defer vRows.Close()
		for vRows.Next() {
			var id int64
			var p string
			if err := vRows.Scan(&id, &p); err != nil {
				return SettingsOverview{}, err
			}
			if isAccountApplicable(p) {
				validEnabledAccounts[strconv.FormatInt(id, 10)] = true
			}
		}
		if err := vRows.Err(); err != nil {
			return SettingsOverview{}, err
		}
	}

	cfg, ver = s.maybePrunePersistedStaleIDs(ctx, cfg, ver, validEnabledGroups, validEnabledAccounts)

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

	onGroupIDs := enabledIDsFromMap(cfg.Groups)
	switch strings.TrimSpace(q.Override) {
	case "on", "overridden":
		if !applicable || len(onGroupIDs) == 0 {
			return emptyGroupListView(cfg, ver, platform, applicable, page, pageSize), nil
		}
		conds = append(conds, `g.id = ANY(`+addArg(pq.Array(onGroupIDs))+`)`)
	case "off", "inherit":
		if applicable && len(onGroupIDs) > 0 {
			conds = append(conds, `NOT (g.id = ANY(`+addArg(pq.Array(onGroupIDs))+`))`)
		}
	}

	where := `WHERE ` + strings.Join(conds, ` AND `)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM groups g `+where, args...).Scan(&total); err != nil {
		return GroupListView{}, err
	}

	onAccountIDs := enabledIDsFromMap(cfg.Accounts)
	var accountCountSQL string
	if applicable {
		appPlatformsPH := addArg(pq.Array(applicableAccountPlatforms()))
		onAccountsPH := addArg(pq.Array(onAccountIDs))
		accountCountSQL = fmt.Sprintf(`
			COALESCE((
				SELECT COUNT(*)
				FROM account_groups ag
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = g.id AND a.platform = ANY(%s)
			), 0) AS account_count,
			COALESCE((
				SELECT COUNT(*)
				FROM account_groups ag
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = g.id AND a.platform = ANY(%s) AND a.id = ANY(%s)
			), 0) AS enabled_account_count`, appPlatformsPH, appPlatformsPH, onAccountsPH)
	} else {
		accountCountSQL = `
			COALESCE((
				SELECT COUNT(*)
				FROM account_groups ag
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = g.id
			), 0) AS account_count,
			0 AS enabled_account_count`
	}

	limitPH := addArg(pageSize)
	offsetPH := addArg((page - 1) * pageSize)

	sqlQuery := fmt.Sprintf(`
		SELECT g.id, g.name, COALESCE(g.platform, ''), COALESCE(g.status, 'active'),
			%s
		FROM groups g
		%s
		ORDER BY CASE WHEN g.status = 'active' THEN 0 ELSE 1 END, g.name ASC, g.id ASC
		LIMIT %s OFFSET %s`, accountCountSQL, where, limitPH, offsetPH)

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return GroupListView{}, err
	}
	defer rows.Close()

	items := make([]GroupRow, 0, pageSize)
	for rows.Next() {
		var r GroupRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Platform, &r.Status, &r.AccountCount, &r.EnabledAccountCount); err != nil {
			return GroupListView{}, err
		}
		r.Applicable = applicable
		if !applicable {
			r.Enabled = false
			r.EnabledAccountCount = 0
			r.Effective = false
			r.EffectiveMode = "off"
			r.EffectiveSource = "not_applicable"
			items = append(items, r)
			continue
		}
		r.Enabled = GroupEnabled(cfg, r.ID)
		r.Effective, r.EffectiveMode, r.EffectiveSource = evaluateGroupEffective(cfg, r.Enabled, r.AccountCount, r.EnabledAccountCount)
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

// evaluateGroupEffective 计算分组在 AND 门禁规则下的生效态：
// 必须总开关开启 && 本分组开启 && 组内至少有 1 个适用账号也已开启，该分组才会实际产生首帧过滤。
func evaluateGroupEffective(cfg Config, groupEnabled bool, accountCount, enabledAccountCount int) (bool, string, string) {
	if !cfg.Enabled {
		return false, "off", "global_off"
	}
	if !groupEnabled {
		return false, "off", "group_off"
	}
	if enabledAccountCount <= 0 {
		return false, "pending_account", "need_account_on"
	}
	if enabledAccountCount < accountCount {
		return true, "partial", "partial_accounts"
	}
	return true, "on", "both_on"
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

	onAccountIDs := enabledIDsFromMap(cfg.Accounts)
	switch strings.TrimSpace(q.Override) {
	case "on", "overridden":
		if !applicable || len(onAccountIDs) == 0 {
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
	case "on", "overridden":
		conds = append(conds, `a.id = ANY(`+addArg(pq.Array(onAccountIDs))+`)`)
	case "off", "inherit":
		if applicable && len(onAccountIDs) > 0 {
			conds = append(conds, `NOT (a.id = ANY(`+addArg(pq.Array(onAccountIDs))+`))`)
		}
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

	// 严格 JOIN groups g AND g.deleted_at IS NULL，彻底剔除已软删除幽灵分组 ID。
	sqlQuery := fmt.Sprintf(`
		SELECT a.id, a.name, COALESCE(a.platform, ''), COALESCE(a.type, ''), COALESCE(a.status, 'active'),
			a.schedulable, a.expires_at, a.auto_pause_on_expired,
			a.temp_unschedulable_until, a.rate_limit_reset_at, a.overload_until,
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
			r                  AccountRow
			expiresAt          sql.NullTime
			autoPauseOnExpired bool
			tempUnschedUntil   sql.NullTime
			rateLimitResetAt   sql.NullTime
			overloadUntil      sql.NullTime
			groupsBytes        []byte
		)
		if err := rows.Scan(
			&r.ID, &r.Name, &r.Platform, &r.Type, &r.Status,
			&r.Schedulable, &expiresAt, &autoPauseOnExpired,
			&tempUnschedUntil, &rateLimitResetAt, &overloadUntil,
			&groupsBytes,
		); err != nil {
			return AccountListView{}, err
		}
		r.Applicable = applicable
		_ = json.Unmarshal(groupsBytes, &r.Groups)
		if r.Groups == nil {
			r.Groups = []AccountGroupBrief{}
		}
		r.RuntimeStatus = resolveAccountRuntimeStatus(
			now, r.Status, r.Schedulable, autoPauseOnExpired,
			nullTimePtr(expiresAt), nullTimePtr(tempUnschedUntil),
			nullTimePtr(rateLimitResetAt), nullTimePtr(overloadUntil),
		)
		if !applicable {
			r.Enabled = false
			r.Effective = false
			r.EffectiveMode = "off"
			r.EffectiveSource = "not_applicable"
			items = append(items, r)
			continue
		}
		r.Enabled = AccountEnabled(cfg, r.ID, 0)
		for i := range r.Groups {
			if isGroupApplicable(r.Groups[i].Platform) {
				r.Groups[i].Enabled = GroupEnabled(cfg, r.Groups[i].ID)
				r.Groups[i].Effective = cfg.Enabled && r.Enabled && r.Groups[i].Enabled
			}
		}
		r.Effective, r.EffectiveMode, r.EffectiveSource = evaluateAccountEffective(cfg, r.Enabled, r.Groups, filterGroupID)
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

// evaluateAccountEffective 计算账号在当前视图（指定分组或跨分组）下的 AND 生效结果、模式与来源。
func evaluateAccountEffective(cfg Config, accountEnabled bool, groups []AccountGroupBrief, filterGroupID int64) (bool, string, string) {
	if !cfg.Enabled {
		return false, "off", "global_off"
	}
	if !accountEnabled {
		return false, "off", "account_off"
	}
	if filterGroupID > 0 {
		for _, g := range groups {
			if g.ID == filterGroupID {
				if isGroupApplicable(g.Platform) && GroupEnabled(cfg, g.ID) {
					return true, "on", "both_on"
				}
				return false, "off", "need_group_on"
			}
		}
		if GroupEnabled(cfg, filterGroupID) {
			return true, "on", "both_on"
		}
		return false, "off", "need_group_on"
	}
	if len(groups) == 0 {
		return true, "on", "ungrouped_account_on"
	}
	onCount := 0
	for _, g := range groups {
		if isGroupApplicable(g.Platform) && GroupEnabled(cfg, g.ID) {
			onCount++
		}
	}
	switch {
	case onCount == 0:
		return false, "off", "need_group_on"
	case onCount == len(groups):
		return true, "on", "both_on"
	default:
		return true, "partial", "partial_groups"
	}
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

func (f *serviceFilter) Enabled(ctx context.Context, group *service.Group, account *service.Account) bool {
	if f == nil || f.svc == nil || account == nil {
		return false
	}
	if !isAccountApplicable(account.Platform) {
		return false
	}
	var groupID int64
	if group != nil {
		if group.ID <= 0 || !isGroupApplicable(group.Platform) {
			return false
		}
		groupID = group.ID
	}
	var parentID int64
	if account.ParentAccountID != nil {
		parentID = *account.ParentAccountID
	}
	return Effective(f.svc.RuntimeConfig(ctx), groupID, account.ID, parentID)
}

func (f *serviceFilter) NewSession(enabled bool) service.PlusFirstFrameSession {
	return NewSession(enabled)
}
