// Package firstframe — [plus] 首帧过滤：剥离上游占位/伪造的首帧事件。
//
// 配置统一存 plus_settings（key = first_frame）：
//
//	{
//	  "enabled": false,
//	  "groups": {"<group_id>": true},
//	  "group_accounts": {"<group_id>": {"<account_id>": true}},
//	  "ungrouped_accounts": {"<account_id>": true}
//	}
//
// 安全默认关闭 + 按「分组 × 账号」彻底隔离的 AND 三级门禁：
//   - 全局总开关关闭 → 一律不过滤（总闸门）；
//   - 分组与「分组下的账号」缺省均为关闭（新建/复制出的分组与账号默认均不开启）；
//   - 多分组共用同一账号时按 (group_id, account_id) 独立存储开关，A 分组下开启某账号绝不影响 B 分组；
//   - 总开关开启时：有分组请求需「该分组已开启 ∧ 该分组下此账号已开启」才过滤；无分组请求需「未分组下此账号已开启」才过滤。
package firstframe

import (
	"database/sql"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/plus/plusconfig"
)

// AccountExtraKey 早期版本曾写入 accounts.extra 的键名，仅用于一次性自动迁移与清理。
const AccountExtraKey = "first_frame_filter"

// UngroupedScopeKey 管理端表示“未分组账号作用域”的固定参数值。
const UngroupedScopeKey = "ungrouped"

// Config 首帧过滤设置（仅持久化显式开启为 true 的正整数 ID，缺省一律视为关闭）。
type Config struct {
	Enabled                bool                       `json:"enabled"`
	Groups                 map[string]bool            `json:"groups,omitempty"`
	GroupAccounts          map[string]map[string]bool `json:"group_accounts,omitempty"`
	UngroupedAccounts      map[string]bool            `json:"ungrouped_accounts,omitempty"`
	Accounts               map[string]bool            `json:"accounts,omitempty"` // 旧版全局账号表，自动迁移至 GroupAccounts 后清空
	LegacyExtraMigrated    bool                       `json:"legacy_extra_migrated,omitempty"`
	ScopedAccountsMigrated bool                       `json:"scoped_accounts_migrated,omitempty"`
}

// DefaultConfig 缺省全部关闭。
func DefaultConfig() Config {
	return Config{
		Enabled:           false,
		Groups:            map[string]bool{},
		GroupAccounts:     map[string]map[string]bool{},
		UngroupedAccounts: map[string]bool{},
	}
}

// Validate 规整分组与分组×账号开关表：键必须是正整数 ID，且仅保留 true 条目（空子表自动剔除防膨胀）。
func (c *Config) Validate() error {
	normGroups, err := normalizeEnabledMap(c.Groups, errInvalidGroupKey)
	if err != nil {
		return err
	}
	normGroupAccounts, err := normalizeScopedEnabledMap(c.GroupAccounts)
	if err != nil {
		return err
	}
	normUngrouped, err := normalizeEnabledMap(c.UngroupedAccounts, errInvalidAccountKey)
	if err != nil {
		return err
	}
	normLegacyAccounts, err := normalizeEnabledMap(c.Accounts, errInvalidAccountKey)
	if err != nil {
		return err
	}
	c.Groups = normGroups
	c.GroupAccounts = normGroupAccounts
	c.UngroupedAccounts = normUngrouped
	if len(normLegacyAccounts) > 0 {
		c.Accounts = normLegacyAccounts
	} else {
		c.Accounts = nil
	}
	return nil
}

func normalizeEnabledMap(src map[string]bool, invalidErr error) (map[string]bool, error) {
	normalized := make(map[string]bool, len(src))
	for k, v := range src {
		id, err := strconv.ParseInt(strings.TrimSpace(k), 10, 64)
		if err != nil || id <= 0 {
			return nil, invalidErr
		}
		if v {
			normalized[strconv.FormatInt(id, 10)] = true
		}
	}
	return normalized, nil
}

func normalizeScopedEnabledMap(src map[string]map[string]bool) (map[string]map[string]bool, error) {
	normalized := make(map[string]map[string]bool, len(src))
	for gk, inner := range src {
		gid, err := strconv.ParseInt(strings.TrimSpace(gk), 10, 64)
		if err != nil || gid <= 0 {
			return nil, errInvalidGroupKey
		}
		normInner, err := normalizeEnabledMap(inner, errInvalidAccountKey)
		if err != nil {
			return nil, err
		}
		if len(normInner) > 0 {
			normalized[strconv.FormatInt(gid, 10)] = normInner
		}
	}
	return normalized, nil
}

type errString string

func (e errString) Error() string { return string(e) }

const (
	errInvalidGroupKey   = errString("分组 ID 必须是正整数")
	errInvalidAccountKey = errString("账号 ID 必须是正整数")
)

// ConfigStore 本模块设置存储。
type ConfigStore = plusconfig.Store[Config]

func NewConfigStore(db *sql.DB) *ConfigStore {
	return plusconfig.New(db, "first_frame", DefaultConfig, (*Config).Validate)
}

// GroupEnabled 返回分组是否显式开启（未配置或非法 ID 一律默认关闭）。
func GroupEnabled(cfg Config, groupID int64) bool {
	if groupID <= 0 || cfg.Groups == nil {
		return false
	}
	return cfg.Groups[strconv.FormatInt(groupID, 10)]
}

// GroupAccountEnabled 返回指定分组作用域（groupID > 0）或未分组作用域（groupID == 0）下该账号是否显式开启。
// 影子子账号传入 parentAccountID > 0 时实时跟随母账号在该分组下的开关。
func GroupAccountEnabled(cfg Config, groupID int64, accountID int64, parentAccountID int64) bool {
	targetID := accountID
	if parentAccountID > 0 {
		targetID = parentAccountID
	}
	if targetID <= 0 {
		return false
	}
	aidKey := strconv.FormatInt(targetID, 10)
	if groupID == 0 {
		return cfg.UngroupedAccounts != nil && cfg.UngroupedAccounts[aidKey]
	}
	if groupID < 0 || cfg.GroupAccounts == nil {
		return false
	}
	m := cfg.GroupAccounts[strconv.FormatInt(groupID, 10)]
	return m != nil && m[aidKey]
}

// Effective 三级 AND 判定（按分组 × 账号隔离）：
//  1. 全局总开关关闭 → 一律不过滤；
//  2. 请求带分组（groupID > 0）→ 需「该分组已开启 ∧ 该分组下此账号已开启」；
//  3. 无分组请求（groupID == 0）→ 需「未分组作用域下此账号已开启」。
func Effective(cfg Config, groupID int64, accountID int64, parentAccountID int64) bool {
	if !cfg.Enabled {
		return false
	}
	if groupID > 0 {
		return GroupEnabled(cfg, groupID) && GroupAccountEnabled(cfg, groupID, accountID, parentAccountID)
	}
	return GroupAccountEnabled(cfg, 0, accountID, parentAccountID)
}
