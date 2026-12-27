// Package firstframe — [plus] 首帧过滤：剥离上游占位/伪造的首帧事件。
//
// 配置统一存 plus_settings（key = first_frame）：
//
//	{"enabled": false, "groups": {"<group_id>": true}, "accounts": {"<account_id>": true}}
//
// 安全默认关闭 + AND 三级门禁：
//   - 全局总开关关闭 → 一律不过滤（总闸门）；
//   - 分组与账号缺省均为关闭（新建/复制出的分组与账号默认均不开启）；
//   - 总开关开启时：有分组请求需「分组已开启 ∧ 账号已开启」才过滤；无分组请求需「账号已开启」才过滤。
package firstframe

import (
	"database/sql"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/plus/plusconfig"
)

// AccountExtraKey 早期版本曾写入 accounts.extra 的键名，仅用于一次性自动迁移与清理。
const AccountExtraKey = "first_frame_filter"

// Config 首帧过滤设置（groups / accounts 仅持久化显式开启为 true 的正整数 ID，缺省一律视为关闭）。
type Config struct {
	Enabled             bool            `json:"enabled"`
	Groups              map[string]bool `json:"groups,omitempty"`
	Accounts            map[string]bool `json:"accounts,omitempty"`
	LegacyExtraMigrated bool            `json:"legacy_extra_migrated,omitempty"`
}

// DefaultConfig 缺省全部关闭。
func DefaultConfig() Config {
	return Config{
		Enabled:  false,
		Groups:   map[string]bool{},
		Accounts: map[string]bool{},
	}
}

// Validate 规整分组与账号开关表：键必须是正整数 ID，且仅保留 true 条目（false 等同缺省关闭，自动剔除防膨胀）。
func (c *Config) Validate() error {
	normGroups, err := normalizeEnabledMap(c.Groups, errInvalidGroupKey)
	if err != nil {
		return err
	}
	normAccounts, err := normalizeEnabledMap(c.Accounts, errInvalidAccountKey)
	if err != nil {
		return err
	}
	c.Groups = normGroups
	c.Accounts = normAccounts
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

// AccountEnabled 返回账号是否显式开启（未配置默认关闭；影子子账号传入 parentAccountID > 0 时实时跟随母账号开关）。
func AccountEnabled(cfg Config, accountID int64, parentAccountID int64) bool {
	targetID := accountID
	if parentAccountID > 0 {
		targetID = parentAccountID
	}
	if targetID <= 0 || cfg.Accounts == nil {
		return false
	}
	return cfg.Accounts[strconv.FormatInt(targetID, 10)]
}

// Effective 三级 AND 判定：
//  1. 全局总开关关闭 → 一律不过滤；
//  2. 账号未显式开启 → 一律不过滤；
//  3. 请求所属分组 groupID > 0 时，该分组也必须显式开启；无分组请求（groupID == 0）仅需总开关 + 账号开启。
func Effective(cfg Config, groupID int64, accountID int64, parentAccountID int64) bool {
	if !cfg.Enabled {
		return false
	}
	if !AccountEnabled(cfg, accountID, parentAccountID) {
		return false
	}
	if groupID > 0 && !GroupEnabled(cfg, groupID) {
		return false
	}
	return true
}
