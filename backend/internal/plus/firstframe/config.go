// Package firstframe — [plus] 首帧过滤：剥离上游占位/伪造的首帧事件。
//
// 配置存 plus_settings（key = first_frame）：
//
//	{"enabled": false, "groups": {"<group_id>": true/false}}
//
// 三级开关：全局总开关关闭时一律关闭；开启时优先级 账号 > 分组 > 全局。
// 分组开关存本配置的 groups；账号开关存 accounts.extra["first_frame_filter"]。
package firstframe

import (
	"database/sql"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/plus/plusconfig"
)

// AccountExtraKey 账号级开关在 accounts.extra 里的键。
const AccountExtraKey = "first_frame_filter"

// Config 首帧过滤设置。
type Config struct {
	Enabled bool            `json:"enabled"`
	Groups  map[string]bool `json:"groups,omitempty"`
}

// DefaultConfig 缺省关闭，配置后开启。
func DefaultConfig() Config {
	return Config{Enabled: false, Groups: map[string]bool{}}
}

// Validate 规整分组覆盖表（键必须是正整数分组 ID）。
func (c *Config) Validate() error {
	if c.Groups == nil {
		c.Groups = map[string]bool{}
	}
	normalized := make(map[string]bool, len(c.Groups))
	for k, v := range c.Groups {
		id, err := strconv.ParseInt(strings.TrimSpace(k), 10, 64)
		if err != nil || id <= 0 {
			return errInvalidGroupKey
		}
		normalized[strconv.FormatInt(id, 10)] = v
	}
	c.Groups = normalized
	return nil
}

type errString string

func (e errString) Error() string { return string(e) }

const errInvalidGroupKey = errString("分组 ID 必须是正整数")

// ConfigStore 本模块设置存储。
type ConfigStore = plusconfig.Store[Config]

func NewConfigStore(db *sql.DB) *ConfigStore {
	return plusconfig.New(db, "first_frame", DefaultConfig, (*Config).Validate)
}

// Effective 三级开关判定：全局关 → 一律关；全局开时 账号 > 分组 > 全局。
// groupID 为请求所属分组（0 表示未知）；accountExtra 为账号的 extra 字段。
func Effective(cfg Config, groupID int64, accountExtra map[string]any) bool {
	if !cfg.Enabled {
		return false
	}
	if v, ok := accountExtra[AccountExtraKey].(bool); ok {
		return v
	}
	if groupID > 0 && cfg.Groups != nil {
		if v, ok := cfg.Groups[strconv.FormatInt(groupID, 10)]; ok {
			return v
		}
	}
	return true
}

// GroupOverride 返回分组显式开关；ok=false 表示未设置（继承全局）。
func GroupOverride(cfg Config, groupID int64) (value bool, ok bool) {
	if groupID <= 0 || cfg.Groups == nil {
		return false, false
	}
	v, exists := cfg.Groups[strconv.FormatInt(groupID, 10)]
	return v, exists
}

// AccountOverride 返回账号显式开关；ok=false 表示未设置（继承上级）。
func AccountOverride(accountExtra map[string]any) (value bool, ok bool) {
	v, exists := accountExtra[AccountExtraKey].(bool)
	return v, exists
}
