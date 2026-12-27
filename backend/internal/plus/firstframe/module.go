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

// Service 首帧过滤模块服务：配置读写 + 分组×账号隔离 AND 门禁判定 + 存量迁移/孤儿清理 + 管理端查询与批量设置。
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

// Config 读取当前全局配置与版本（首次读取时自动执行存量 accounts.extra 及全局 accounts -> group_accounts 迁移）。
func (s *Service) Config(ctx context.Context) (Config, int64, error) {
	s.ensureMigrations(ctx)
	cfg, ver, err := s.cfg.Get(ctx)
	if err != nil {
		return DefaultConfig(), 0, err
	}
	return cloneConfig(cfg), ver, nil
}

// RuntimeConfig 网关热路径读取配置（出错回退默认全关；首次迁移完成后走 atomic 快路径零锁开销）。
func (s *Service) RuntimeConfig(ctx context.Context) Config {
	s.ensureMigrations(ctx)
	return s.cfg.Cfg(ctx)
}

// cloneConfig 深拷贝所有 map，避免与 plusconfig 内存缓存共享引用引起并发读写 panic。
func cloneConfig(cfg Config) Config {
	next := Config{
		Enabled:                cfg.Enabled,
		Groups:                 make(map[string]bool, len(cfg.Groups)),
		GroupAccounts:          make(map[string]map[string]bool, len(cfg.GroupAccounts)),
		UngroupedAccounts:      make(map[string]bool, len(cfg.UngroupedAccounts)),
		LegacyExtraMigrated:    cfg.LegacyExtraMigrated,
		ScopedAccountsMigrated: cfg.ScopedAccountsMigrated,
	}
	for k, v := range cfg.Groups {
		if v {
			next.Groups[k] = true
		}
	}
	for gk, inner := range cfg.GroupAccounts {
		if len(inner) == 0 {
			continue
		}
		cp := make(map[string]bool, len(inner))
		for ak, v := range inner {
			if v {
				cp[ak] = true
			}
		}
		if len(cp) > 0 {
			next.GroupAccounts[gk] = cp
		}
	}
	for k, v := range cfg.UngroupedAccounts {
		if v {
			next.UngroupedAccounts[k] = true
		}
	}
	if len(cfg.Accounts) > 0 {
		next.Accounts = make(map[string]bool, len(cfg.Accounts))
		for k, v := range cfg.Accounts {
			if v {
				next.Accounts[k] = true
			}
		}
	}
	return next
}

// Effective 纯判定：总开关关全关；总开关开时按 (groupID, accountID) 独立校验。
func (s *Service) Effective(cfg Config, groupID, accountID, parentAccountID int64) bool {
	return Effective(cfg, groupID, accountID, parentAccountID)
}

// ensureMigrations 一次性执行两步平滑升级：
//  1. 旧版 accounts.extra["first_frame_filter"] = true 的主账号收集并清理 extra 列；
//  2. 旧版全局 cfg.Accounts 中的开启账号，仅收敛绑定到“当前已开启的所属分组” cfg.GroupAccounts[gid][aid]（若账号无任何有效分组则归入 UngroupedAccounts），
//     并清空 cfg.Accounts，消除多分组共用账号的跨组串扰。
func (s *Service) ensureMigrations(ctx context.Context) {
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
	if cfg.LegacyExtraMigrated && cfg.ScopedAccountsMigrated && len(cfg.Accounts) == 0 {
		s.migratedFast.Store(true)
		return
	}

	var extraEnabledIDs []int64
	hasLegacyExtraRows := false
	if !cfg.LegacyExtraMigrated {
		rows, qErr := s.db.QueryContext(ctx, `
			SELECT id, COALESCE(platform, ''), deleted_at IS NULL AND parent_account_id IS NULL,
				COALESCE((extra -> $1) = 'true'::jsonb, FALSE)
			FROM accounts
			WHERE extra ? $1`, AccountExtraKey)
		if qErr != nil {
			return
		}
		for rows.Next() {
			hasLegacyExtraRows = true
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
				extraEnabledIDs = append(extraEnabledIDs, id)
			}
		}
		if rErr := rows.Err(); rErr != nil {
			_ = rows.Close()
			return
		}
		_ = rows.Close()
	}

	if !hasLegacyExtraRows && len(cfg.Accounts) == 0 && ver == 0 {
		s.migratedFast.Store(true)
		return
	}

	saved := false
	for attempt := 0; attempt < 3; attempt++ {
		curCfg, curVer, gErr := s.cfg.Get(ctx)
		if gErr != nil {
			return
		}
		if curCfg.LegacyExtraMigrated && curCfg.ScopedAccountsMigrated && len(curCfg.Accounts) == 0 {
			saved = true
			break
		}
		next := cloneConfig(curCfg)
		legacyGlobalSet := make(map[int64]struct{}, len(next.Accounts)+len(extraEnabledIDs))
		for _, id := range enabledIDsFromMap(next.Accounts) {
			legacyGlobalSet[id] = struct{}{}
		}
		for _, id := range extraEnabledIDs {
			legacyGlobalSet[id] = struct{}{}
		}

		if len(legacyGlobalSet) > 0 {
			legacyIDs := make([]int64, 0, len(legacyGlobalSet))
			for id := range legacyGlobalSet {
				legacyIDs = append(legacyIDs, id)
			}
			if err := s.migrateGlobalAccountsToScoped(ctx, &next, legacyIDs); err != nil {
				return
			}
		}
		next.Accounts = nil
		next.LegacyExtraMigrated = true
		next.ScopedAccountsMigrated = true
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

	if hasLegacyExtraRows {
		s.cleanupLegacyAccountExtraColumn(ctx)
	}
	s.migratedFast.Store(true)
}

// migrateGlobalAccountsToScoped 将旧全局开启的账号收敛到其所属且当前已开启的分组（未绑定任何有效分组的账号迁入 UngroupedAccounts）。
func (s *Service) migrateGlobalAccountsToScoped(ctx context.Context, cfg *Config, accountIDs []int64) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, COALESCE(g.id, 0), COALESCE(g.platform, '')
		FROM accounts a
		LEFT JOIN account_groups ag ON ag.account_id = a.id
		LEFT JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
		WHERE a.id = ANY($1) AND a.deleted_at IS NULL AND a.parent_account_id IS NULL`, pq.Array(accountIDs))
	if err != nil {
		return err
	}
	defer rows.Close()

	hasAnyActiveGroup := make(map[int64]bool, len(accountIDs))
	for rows.Next() {
		var aid, gid int64
		var gPlatform string
		if err := rows.Scan(&aid, &gid, &gPlatform); err != nil {
			return err
		}
		if gid <= 0 {
			if _, seen := hasAnyActiveGroup[aid]; !seen {
				hasAnyActiveGroup[aid] = false
			}
			continue
		}
		hasAnyActiveGroup[aid] = true
		// 仅挂载到当前已开启的适用分组下，未开启的其他共用分组保持默认关闭，彻底消除跨组污染。
		if isGroupApplicable(gPlatform) && GroupEnabled(*cfg, gid) {
			gKey := strconv.FormatInt(gid, 10)
			if cfg.GroupAccounts[gKey] == nil {
				cfg.GroupAccounts[gKey] = map[string]bool{}
			}
			cfg.GroupAccounts[gKey][strconv.FormatInt(aid, 10)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for aid, grouped := range hasAnyActiveGroup {
		if !grouped {
			cfg.UngroupedAccounts[strconv.FormatInt(aid, 10)] = true
		}
	}
	return nil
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

// SaveGlobal 保存全局总开关（若显式携带 groups / group_accounts / ungrouped_accounts 则校验存在性、绑定关系与平台适用性）。
func (s *Service) SaveGlobal(ctx context.Context, req SaveGlobalRequest) (int64, error) {
	s.ensureMigrations(ctx)
	cfg, _, err := s.cfg.Get(ctx)
	if err != nil {
		return 0, err
	}
	next := cloneConfig(cfg)
	next.Enabled = req.Enabled
	next.Accounts = nil
	next.LegacyExtraMigrated = true
	next.ScopedAccountsMigrated = true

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
	}

	if req.GroupAccounts != nil {
		normGA, err := normalizeScopedEnabledMap(req.GroupAccounts)
		if err != nil {
			return 0, err
		}
		for gk, inner := range normGA {
			gid, _ := strconv.ParseInt(gk, 10, 64)
			aids := enabledIDsFromMap(inner)
			if len(aids) > 0 {
				if err := s.validateScopedAccountsExist(ctx, gid, aids); err != nil {
					return 0, err
				}
			}
		}
		next.GroupAccounts = normGA
	}

	if req.UngroupedAccounts != nil {
		normUngrouped, err := normalizeEnabledMap(req.UngroupedAccounts, errInvalidAccountKey)
		if err != nil {
			return 0, err
		}
		if aids := enabledIDsFromMap(normUngrouped); len(aids) > 0 {
			if err := s.validateUngroupedAccountsExist(ctx, aids); err != nil {
				return 0, err
			}
		}
		next.UngroupedAccounts = normUngrouped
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

// SetGroupsOverrideBatch 批量设置分组开关（原子更新 plus_settings 并清理孤儿 ID）。
func (s *Service) SetGroupsOverrideBatch(ctx context.Context, groupIDs []int64, value *bool) error {
	s.ensureMigrations(ctx)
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
		next.Accounts = nil
		next.LegacyExtraMigrated = true
		next.ScopedAccountsMigrated = true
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

// SetAccountOverride 在指定分组作用域（"<group_id>" 或 "ungrouped"）下设置单个账号开关。
func (s *Service) SetAccountOverride(ctx context.Context, scopeGroup string, accountID int64, value *bool) error {
	if accountID <= 0 {
		return errInvalidAccountID
	}
	return s.SetAccountsOverrideBatch(ctx, scopeGroup, []int64{accountID}, value)
}

// SetAccountsOverrideBatch 在指定分组作用域（"<group_id>" 或 "ungrouped"）下批量设置账号开关，不同分组之间彻底隔离互不影响。
func (s *Service) SetAccountsOverrideBatch(ctx context.Context, scopeGroup string, accountIDs []int64, value *bool) error {
	s.ensureMigrations(ctx)
	scopeGroup = strings.TrimSpace(scopeGroup)
	if scopeGroup == "" {
		return errGroupScopeRequired
	}
	ids, err := normalizePositiveIDs(accountIDs, errInvalidAccountID)
	if err != nil {
		return err
	}

	var scopeGroupID int64
	if scopeGroup == UngroupedScopeKey {
		if err := s.validateUngroupedAccountsExist(ctx, ids); err != nil {
			return err
		}
	} else {
		gid, err := strconv.ParseInt(scopeGroup, 10, 64)
		if err != nil || gid <= 0 {
			return errInvalidGroupID
		}
		scopeGroupID = gid
		if err := s.validateScopedAccountsExist(ctx, scopeGroupID, ids); err != nil {
			return err
		}
	}

	enable := value != nil && *value
	for attempt := 0; attempt < 3; attempt++ {
		cfg, ver, err := s.cfg.Get(ctx)
		if err != nil {
			return err
		}
		next := cloneConfig(cfg)
		next.Accounts = nil
		next.LegacyExtraMigrated = true
		next.ScopedAccountsMigrated = true

		if scopeGroupID == 0 {
			for _, id := range ids {
				key := strconv.FormatInt(id, 10)
				if enable {
					next.UngroupedAccounts[key] = true
				} else {
					delete(next.UngroupedAccounts, key)
				}
			}
		} else {
			gKey := strconv.FormatInt(scopeGroupID, 10)
			if enable && next.GroupAccounts[gKey] == nil {
				next.GroupAccounts[gKey] = make(map[string]bool, len(ids))
			}
			for _, id := range ids {
				aKey := strconv.FormatInt(id, 10)
				if enable {
					next.GroupAccounts[gKey][aKey] = true
				} else if next.GroupAccounts[gKey] != nil {
					delete(next.GroupAccounts[gKey], aKey)
				}
			}
			if len(next.GroupAccounts[gKey]) == 0 {
				delete(next.GroupAccounts, gKey)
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

// validateScopedAccountsExist 校验分组存在且适用、账号存在且适用，并且全部属于该分组。
func (s *Service) validateScopedAccountsExist(ctx context.Context, groupID int64, accountIDs []int64) error {
	if err := s.validateApplicableGroupsExist(ctx, []int64{groupID}); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, COALESCE(a.platform, ''),
			EXISTS (SELECT 1 FROM account_groups ag WHERE ag.group_id = $2 AND ag.account_id = a.id)
		FROM accounts a
		WHERE a.id = ANY($1) AND a.parent_account_id IS NULL AND a.deleted_at IS NULL`,
		pq.Array(accountIDs), groupID)
	if err != nil {
		return err
	}
	defer rows.Close()

	foundCount := 0
	for rows.Next() {
		var id int64
		var platform string
		var inGroup bool
		if err := rows.Scan(&id, &platform, &inGroup); err != nil {
			return err
		}
		foundCount++
		if !isAccountApplicable(platform) {
			return errPlatformNotApplicable
		}
		if !inGroup {
			return errAccountNotInGroup
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if foundCount != len(accountIDs) {
		return errAccountNotFound
	}
	return nil
}

// validateUngroupedAccountsExist 校验未分组账号存在、适用且当前确实未绑定任何有效分组。
func (s *Service) validateUngroupedAccountsExist(ctx context.Context, accountIDs []int64) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, COALESCE(a.platform, ''),
			EXISTS (
				SELECT 1 FROM account_groups ag
				JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
				WHERE ag.account_id = a.id
			)
		FROM accounts a
		WHERE a.id = ANY($1) AND a.parent_account_id IS NULL AND a.deleted_at IS NULL`,
		pq.Array(accountIDs))
	if err != nil {
		return err
	}
	defer rows.Close()

	foundCount := 0
	for rows.Next() {
		var id int64
		var platform string
		var hasGroup bool
		if err := rows.Scan(&id, &platform, &hasGroup); err != nil {
			return err
		}
		foundCount++
		if !isAccountApplicable(platform) {
			return errPlatformNotApplicable
		}
		if hasGroup {
			return errAccountHasGroups
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if foundCount != len(accountIDs) {
		return errAccountNotFound
	}
	return nil
}

// pruneConfigInPlace 移除已软删除、解绑分组、变成影子子账号、或已切换为不适用平台的孤儿记录。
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

	if len(cfg.GroupAccounts) > 0 {
		gaGroupIDs := make([]int64, 0, len(cfg.GroupAccounts))
		for gk, inner := range cfg.GroupAccounts {
			if len(inner) == 0 {
				continue
			}
			if gid, err := strconv.ParseInt(strings.TrimSpace(gk), 10, 64); err == nil && gid > 0 {
				gaGroupIDs = append(gaGroupIDs, gid)
			}
		}
		validGA := make(map[string]map[string]bool, len(gaGroupIDs))
		if len(gaGroupIDs) > 0 {
			rows, err := s.db.QueryContext(ctx, `
				SELECT ag.group_id, ag.account_id, COALESCE(g.platform, ''), COALESCE(a.platform, '')
				FROM account_groups ag
				JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = ANY($1)`, pq.Array(gaGroupIDs))
			if err != nil {
				return err
			}
			for rows.Next() {
				var gid, aid int64
				var gp, ap string
				if err := rows.Scan(&gid, &aid, &gp, &ap); err != nil {
					_ = rows.Close()
					return err
				}
				if !isGroupApplicable(gp) || !isAccountApplicable(ap) {
					continue
				}
				gKey := strconv.FormatInt(gid, 10)
				aKey := strconv.FormatInt(aid, 10)
				if cfg.GroupAccounts[gKey] != nil && cfg.GroupAccounts[gKey][aKey] {
					if validGA[gKey] == nil {
						validGA[gKey] = map[string]bool{}
					}
					validGA[gKey][aKey] = true
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			_ = rows.Close()
		}
		cfg.GroupAccounts = validGA
	}

	if uIDs := enabledIDsFromMap(cfg.UngroupedAccounts); len(uIDs) > 0 {
		rows, err := s.db.QueryContext(ctx, `
			SELECT a.id, COALESCE(a.platform, '')
			FROM accounts a
			WHERE a.id = ANY($1)
			  AND a.deleted_at IS NULL
			  AND a.parent_account_id IS NULL
			  AND NOT EXISTS (
				SELECT 1 FROM account_groups ag
				JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
				WHERE ag.account_id = a.id
			  )`, pq.Array(uIDs))
		if err != nil {
			return err
		}
		validUngrouped := make(map[string]bool, len(uIDs))
		for rows.Next() {
			var id int64
			var platform string
			if err := rows.Scan(&id, &platform); err != nil {
				_ = rows.Close()
				return err
			}
			if isAccountApplicable(platform) {
				validUngrouped[strconv.FormatInt(id, 10)] = true
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		cfg.UngroupedAccounts = validUngrouped
	}
	return nil
}

func configMapsEqual(a, b Config) bool {
	if len(a.Groups) != len(b.Groups) || len(a.UngroupedAccounts) != len(b.UngroupedAccounts) || len(a.GroupAccounts) != len(b.GroupAccounts) {
		return false
	}
	for k, v := range a.Groups {
		if b.Groups[k] != v {
			return false
		}
	}
	for k, v := range a.UngroupedAccounts {
		if b.UngroupedAccounts[k] != v {
			return false
		}
	}
	for gk, innerA := range a.GroupAccounts {
		innerB := b.GroupAccounts[gk]
		if len(innerA) != len(innerB) {
			return false
		}
		for ak, v := range innerA {
			if innerB[ak] != v {
				return false
			}
		}
	}
	return true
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

// PlatformSummary 平台统计摘要（按 domain.Platforms 固定展示优先级返回全量平台 + composite）。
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
	AccountEnabledCount int    `json:"account_enabled_count"` // 至少在一个分组（或未分组）下开启了首帧过滤的去重账号数
}

// SettingsOverview 管理端总开关与适用平台概览。
type SettingsOverview struct {
	Config    Config            `json:"config"`
	Version   int64             `json:"version"`
	Platforms []PlatformSummary `json:"platforms"`
}

// GroupQuery 分组 Tab 查询条件。
type GroupQuery struct {
	Platform string
	Status   string // "" | "active" | "inactive"
	Override string // "" | "on" | "off"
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
	AccountCount        int    `json:"account_count"`
	EnabledAccountCount int    `json:"enabled_account_count"` // 仅统计“在当前分组下”开启了首帧过滤的适用账号数
	Enabled             bool   `json:"enabled"`
	Effective           bool   `json:"effective"`
	EffectiveMode       string `json:"effective_mode"`   // on | partial | pending_account | off
	EffectiveSource     string `json:"effective_source"` // global_off | group_off | need_account_on | partial_accounts | both_on | not_applicable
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

// AccountGroupBrief 账号所属的有效（未软删除）分组摘要及该账号在各分组下的独立状态。
type AccountGroupBrief struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Platform       string `json:"platform"`
	Status         string `json:"status"`
	Enabled        bool   `json:"enabled"`         // 该分组自身的分组开关是否已开启
	AccountEnabled bool   `json:"account_enabled"` // 此账号在该分组下是否已开启
	Effective      bool   `json:"effective"`       // 此账号走该分组流量时是否最终执行过滤（总开关 && 分组开 && 该组下账号开）
}

// AccountQuery 账号 Tab 查询条件（platform 必填；group 为空时自动选中当前平台首个分组或 ungrouped）。
type AccountQuery struct {
	Platform string
	Group    string // ""(自动选默认分组) | "ungrouped"(未分组) | "<group_id>"
	Status   string
	Override string // "" | "on" | "off"（按当前所选分组作用域过滤开关状态）
	Search   string
	Page     int
	PageSize int
}

// AccountRow 账号在当前所选分组作用域下的开关行。
type AccountRow struct {
	ID              int64               `json:"id"`
	Name            string              `json:"name"`
	Platform        string              `json:"platform"`
	Applicable      bool                `json:"applicable"`
	Type            string              `json:"type"`
	Status          string              `json:"status"`
	Schedulable     bool                `json:"schedulable"`
	RuntimeStatus   string              `json:"runtime_status"`
	Groups          []AccountGroupBrief `json:"groups"`
	Enabled         bool                `json:"enabled"`          // 当前所选分组（或未分组）作用域下，此账号开关是否开启
	Effective       bool                `json:"effective"`        // 当前所选分组（或未分组）流量命中此账号时，最终是否过滤
	EffectiveMode   string              `json:"effective_mode"`   // on | off
	EffectiveSource string              `json:"effective_source"` // global_off | account_off | need_group_on | both_on | ungrouped_account_on | not_applicable
}

// PlatformGroupOption 账号 Tab 所属分组必选下拉框候选项。
type PlatformGroupOption struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	Status       string `json:"status"`
	Enabled      bool   `json:"enabled"` // 该分组开关是否已开启
	AccountCount int    `json:"account_count"`
}

// AccountListView 账号 Tab 分页返回。
type AccountListView struct {
	Config                Config                `json:"config"`
	Version               int64                 `json:"version"`
	Platform              string                `json:"platform"`
	Applicable            bool                  `json:"applicable"`
	SelectedGroup         string                `json:"selected_group"`          // 实际生效的分组作用域："<group_id>" 或 "ungrouped"
	SelectedGroupName     string                `json:"selected_group_name"`     // 当前所选分组名称
	SelectedGroupEnabled  bool                  `json:"selected_group_enabled"`  // 当前所选分组的分组级开关是否已开启（ungrouped 恒为 true）
	UngroupedAccountCount int                   `json:"ungrouped_account_count"` // 当前平台未绑定任何有效分组的账号数
	PlatformGroups        []PlatformGroupOption `json:"platform_groups"`
	Items                 []AccountRow          `json:"items"`
	Total                 int                   `json:"total"`
	Page                  int                   `json:"page"`
	PageSize              int                   `json:"page_size"`
}

func isGroupApplicable(platform string) bool {
	p := strings.TrimSpace(platform)
	return isAccountApplicable(p) || p == domain.PlatformComposite
}

func isAccountApplicable(platform string) bool {
	p := strings.TrimSpace(platform)
	return domain.UsesOpenAIGateway(p) || p == domain.PlatformAnthropic
}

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

// Overview 读取全局总开关配置与全量平台列表统计（同时静默清理孤儿与解绑记录）。
func (s *Service) Overview(ctx context.Context) (SettingsOverview, error) {
	cfg, ver, err := s.Config(ctx)
	if err != nil {
		return SettingsOverview{}, err
	}

	cleaned := cloneConfig(cfg)
	if err := s.pruneConfigInPlace(ctx, &cleaned); err != nil {
		return SettingsOverview{}, err
	}
	if ver > 0 && !configMapsEqual(cfg, cleaned) {
		if newVer, sErr := s.cfg.Save(ctx, cleaned, ver); sErr == nil {
			ver = newVer
		}
	}
	cfg = cleaned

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
		}
	}
	if err := gRows.Err(); err != nil {
		return SettingsOverview{}, err
	}

	// 收集在任一分组（或未分组）下开启了首帧过滤的去重账号 ID 集合，用于统计各平台已开启账号数。
	distinctEnabledAccountSet := make(map[int64]struct{})
	for _, inner := range cfg.GroupAccounts {
		for _, aid := range enabledIDsFromMap(inner) {
			distinctEnabledAccountSet[aid] = struct{}{}
		}
	}
	for _, aid := range enabledIDsFromMap(cfg.UngroupedAccounts) {
		distinctEnabledAccountSet[aid] = struct{}{}
	}
	distinctEnabledAccountIDs := make([]int64, 0, len(distinctEnabledAccountSet))
	for aid := range distinctEnabledAccountSet {
		distinctEnabledAccountIDs = append(distinctEnabledAccountIDs, aid)
	}

	aRows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(platform, ''),
			COUNT(*),
			COUNT(*) FILTER (WHERE status = 'active' AND schedulable = TRUE),
			COUNT(*) FILTER (WHERE id = ANY($1))
		FROM accounts
		WHERE deleted_at IS NULL AND parent_account_id IS NULL
		GROUP BY 1`, pq.Array(distinctEnabledAccountIDs))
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

	return SettingsOverview{
		Config:    cfg,
		Version:   ver,
		Platforms: platforms,
	}, nil
}

// ListGroups 按平台分页查询分组开关列表（组内已开启账号数严格按 cfg.GroupAccounts[g.id] 隔离统计）。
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

	var accountSubSQL string
	if applicable {
		appPlatformsPH := addArg(pq.Array(applicableAccountPlatforms()))
		accountSubSQL = fmt.Sprintf(`
			COALESCE((
				SELECT array_agg(a.id)
				FROM account_groups ag
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = g.id AND a.platform = ANY(%s)
			), '{}'::bigint[])`, appPlatformsPH)
	} else {
		accountSubSQL = `
			COALESCE((
				SELECT array_agg(a.id)
				FROM account_groups ag
				JOIN accounts a ON a.id = ag.account_id AND a.deleted_at IS NULL AND a.parent_account_id IS NULL
				WHERE ag.group_id = g.id
			), '{}'::bigint[])`
	}

	limitPH := addArg(pageSize)
	offsetPH := addArg((page - 1) * pageSize)

	sqlQuery := fmt.Sprintf(`
		SELECT g.id, g.name, COALESCE(g.platform, ''), COALESCE(g.status, 'active'),
			%s AS account_ids
		FROM groups g
		%s
		ORDER BY CASE WHEN g.status = 'active' THEN 0 ELSE 1 END, g.name ASC, g.id ASC
		LIMIT %s OFFSET %s`, accountSubSQL, where, limitPH, offsetPH)

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return GroupListView{}, err
	}
	defer rows.Close()

	items := make([]GroupRow, 0, pageSize)
	for rows.Next() {
		var r GroupRow
		var accountIDs pq.Int64Array
		if err := rows.Scan(&r.ID, &r.Name, &r.Platform, &r.Status, &accountIDs); err != nil {
			return GroupListView{}, err
		}
		r.AccountCount = len(accountIDs)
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
		for _, aid := range accountIDs {
			if GroupAccountEnabled(cfg, r.ID, aid, 0) {
				r.EnabledAccountCount++
			}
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

// ListAccounts 按「平台 + 必选分组（或未分组）」分页查询账号在该分组下的独立开关列表。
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

	platformGroups, ungroupedCount, err := s.listPlatformGroupOptions(ctx, cfg, platform)
	if err != nil {
		return AccountListView{}, err
	}

	// 解析当前必选分组作用域：未传或所传分组不属于当前平台候选项时，自动回落到首个分组（无分组时回落 ungrouped）。
	selectedGroup, scopeGroupID, selectedGroupName, selectedGroupEnabled, err := resolveAccountGroupScope(
		cfg, applicable, q.Group, platformGroups,
	)
	if err != nil {
		return AccountListView{}, err
	}

	var scopedEnabledAccountIDs []int64
	if scopeGroupID == 0 {
		scopedEnabledAccountIDs = enabledIDsFromMap(cfg.UngroupedAccounts)
	} else {
		scopedEnabledAccountIDs = enabledIDsFromMap(cfg.GroupAccounts[strconv.FormatInt(scopeGroupID, 10)])
	}

	switch strings.TrimSpace(q.Override) {
	case "on", "overridden":
		if !applicable || len(scopedEnabledAccountIDs) == 0 {
			return AccountListView{
				Config:                cfg,
				Version:               ver,
				Platform:              platform,
				Applicable:            applicable,
				SelectedGroup:         selectedGroup,
				SelectedGroupName:     selectedGroupName,
				SelectedGroupEnabled:  selectedGroupEnabled,
				UngroupedAccountCount: ungroupedCount,
				PlatformGroups:        platformGroups,
				Items:                 []AccountRow{},
				Total:                 0,
				Page:                  page,
				PageSize:              pageSize,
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

	if scopeGroupID == 0 {
		conds = append(conds, `NOT EXISTS (
			SELECT 1 FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
			WHERE ag.account_id = a.id
		)`)
	} else {
		conds = append(conds, `EXISTS (
			SELECT 1 FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
			WHERE ag.account_id = a.id AND ag.group_id = `+addArg(scopeGroupID)+`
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
		conds = append(conds, `a.id = ANY(`+addArg(pq.Array(scopedEnabledAccountIDs))+`)`)
	case "off", "inherit":
		if applicable && len(scopedEnabledAccountIDs) > 0 {
			conds = append(conds, `NOT (a.id = ANY(`+addArg(pq.Array(scopedEnabledAccountIDs))+`))`)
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
		for i := range r.Groups {
			if isGroupApplicable(r.Groups[i].Platform) {
				r.Groups[i].Enabled = GroupEnabled(cfg, r.Groups[i].ID)
				r.Groups[i].AccountEnabled = GroupAccountEnabled(cfg, r.Groups[i].ID, r.ID, 0)
				r.Groups[i].Effective = cfg.Enabled && r.Groups[i].Enabled && r.Groups[i].AccountEnabled
			}
		}
		r.Enabled = GroupAccountEnabled(cfg, scopeGroupID, r.ID, 0)
		r.Effective, r.EffectiveMode, r.EffectiveSource = evaluateScopedAccountEffective(
			cfg, r.Enabled, scopeGroupID, selectedGroupEnabled,
		)
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return AccountListView{}, err
	}

	return AccountListView{
		Config:                cfg,
		Version:               ver,
		Platform:              platform,
		Applicable:            applicable,
		SelectedGroup:         selectedGroup,
		SelectedGroupName:     selectedGroupName,
		SelectedGroupEnabled:  selectedGroupEnabled,
		UngroupedAccountCount: ungroupedCount,
		PlatformGroups:        platformGroups,
		Items:                 items,
		Total:                 total,
		Page:                  page,
		PageSize:              pageSize,
	}, nil
}

func resolveAccountGroupScope(
	cfg Config,
	applicable bool,
	rawGroup string,
	platformGroups []PlatformGroupOption,
) (selected string, scopeGroupID int64, groupName string, groupEnabled bool, err error) {
	g := strings.TrimSpace(rawGroup)
	if g == UngroupedScopeKey {
		return UngroupedScopeKey, 0, "未分组账号", true, nil
	}
	if g != "" {
		gid, parseErr := strconv.ParseInt(g, 10, 64)
		if parseErr != nil || gid <= 0 {
			return "", 0, "", false, errInvalidGroupID
		}
		for _, opt := range platformGroups {
			if opt.ID == gid {
				return strconv.FormatInt(gid, 10), gid, opt.Name, opt.Enabled, nil
			}
		}
		// 若显式传入了一个合法正整数分组 ID（例如刚新建或无账号的空组合分组），按该 ID 作用域查询
		return strconv.FormatInt(gid, 10), gid, "", applicable && GroupEnabled(cfg, gid), nil
	}
	if len(platformGroups) > 0 {
		first := platformGroups[0]
		return strconv.FormatInt(first.ID, 10), first.ID, first.Name, first.Enabled, nil
	}
	return UngroupedScopeKey, 0, "未分组账号", true, nil
}

func (s *Service) listPlatformGroupOptions(ctx context.Context, cfg Config, platform string) ([]PlatformGroupOption, int, error) {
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
		return nil, 0, err
	}
	defer rows.Close()
	out := []PlatformGroupOption{}
	for rows.Next() {
		var item PlatformGroupOption
		if err := rows.Scan(&item.ID, &item.Name, &item.Platform, &item.Status, &item.AccountCount); err != nil {
			return nil, 0, err
		}
		if isGroupApplicable(item.Platform) {
			item.Enabled = GroupEnabled(cfg, item.ID)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var ungroupedCount int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM accounts a
		WHERE a.deleted_at IS NULL
		  AND a.parent_account_id IS NULL
		  AND a.platform = $1
		  AND NOT EXISTS (
			SELECT 1 FROM account_groups ag
			JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL
			WHERE ag.account_id = a.id
		  )`, platform).Scan(&ungroupedCount); err != nil {
		return nil, 0, err
	}

	return out, ungroupedCount, nil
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

// evaluateScopedAccountEffective 计算账号在“当前所选分组作用域”下的唯一生效态（彻底告别跨分组混算）。
func evaluateScopedAccountEffective(cfg Config, scopedAccountEnabled bool, scopeGroupID int64, scopeGroupEnabled bool) (bool, string, string) {
	if !cfg.Enabled {
		return false, "off", "global_off"
	}
	if !scopedAccountEnabled {
		return false, "off", "account_off"
	}
	if scopeGroupID == 0 {
		return true, "on", "ungrouped_account_on"
	}
	if !scopeGroupEnabled {
		return false, "off", "need_group_on"
	}
	return true, "on", "both_on"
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
	errGroupScopeRequired    = errors.New("请先选择所属分组")
	errAccountNotInGroup     = errors.New("该账号不属于所选分组")
	errAccountHasGroups      = errors.New("该账号已绑定分组，请在对应分组下配置")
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
