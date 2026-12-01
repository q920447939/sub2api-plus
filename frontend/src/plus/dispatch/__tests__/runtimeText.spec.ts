import { describe, expect, it } from 'vitest'
import type { RuntimeItem, RuntimeView } from '../api'
import { ago, nowState, runtimeSummary, spanText, squeezedKeys } from '../shared/runtimeText'

const item = (p: Partial<RuntimeItem>): RuntimeItem =>
  ({ span_seconds: 120, account_id: 1, model: 'm', attempts: 0, failures: 0, ramping: false, avoids_hour: 0, last_seen: '2026-11-29T00:00:00Z', ok24: 0, fail24: 0, ...p }) as RuntimeItem

const view = (o: { enabled?: boolean; apply?: boolean; items?: RuntimeItem[]; squeezed?: { account_id: number; model: string }[]; events?: { kind: string }[] }): RuntimeView =>
  ({
    apply: o.apply ?? true,
    config: { enabled: o.enabled ?? true, window_seconds: 120, escalate_minutes: 60 },
    items: o.items ?? [],
    squeezed: o.squeezed ?? [],
    events: o.events ?? [],
    names: { accounts: {}, groups: {} },
    now_unix: 0
  }) as unknown as RuntimeView

describe('相对时间和统计窗口', () => {
  const now = Date.parse('2026-11-29T12:00:00Z')
  it('ago：秒、分钟、小时；时间在未来也不会出现负数', () => {
    expect(ago('2026-11-29T11:59:30Z', now)).toBe('30 秒前')
    expect(ago('2026-11-29T11:55:00Z', now)).toBe('5 分钟前')
    expect(ago('2026-11-29T09:00:00Z', now)).toBe('3 小时前')
    expect(ago('0001-01-01T00:00:00Z', now)).toBe('还没有请求')
    expect(ago('2026-11-29T12:00:30Z', now)).toBe('0 秒前')
  })
  it('spanText：整分钟写分钟，否则写秒；没有实际跨度时用统计窗口', () => {
    expect(spanText(item({ span_seconds: 120 }))).toBe('2 分钟')
    expect(spanText(item({ span_seconds: 90 }))).toBe('90 秒')
    expect(spanText(item({ span_seconds: 0 }), 60)).toBe('1 分钟')
    expect(spanText(item({ span_seconds: 0 }))).toBe('2 分钟')
  })
})

describe('当前状态 nowState', () => {
  const none = new Set<string>()
  it('暂停分配优先于恢复期', () => {
    const s = nowState(item({ avoid_until: '2026-11-29T12:00:00Z', ramping: true, tier: 1, tiers: 4, tier_cap: 0.01 }), none)
    expect(s.text.startsWith('暂停分配至')).toBe(true)
    expect(s.cls).toBe('badge-danger')
  })
  it('恢复期久未升档要人处理，红色', () => {
    const s = nowState(item({ ramping: true, stalled: true, tier: 2, tiers: 4, tier_cap: 0.05 }), none)
    expect(s.text).toBe('恢复期 第 2/4 档（5%）· 久未升档，需要人处理')
    expect(s.cls).toBe('badge-danger')
  })
  it('恢复期里写第几档和分配上限', () => {
    const s = nowState(item({ ramping: true, tier: 1, tiers: 4, tier_cap: 0.01 }), none)
    expect(s).toEqual({ text: '恢复期 第 1/4 档 · 分配上限 1%', cls: 'badge-warning' })
  })
  it('份额被压低的账号 × 模型写故障降权，不能再写常规调度', () => {
    const keys = squeezedKeys(view({ squeezed: [{ account_id: 1, model: 'm' }] }))
    expect(nowState(item({}), keys)).toEqual({ text: '故障降权（见下表）', cls: 'badge-warning' })
    expect(nowState(item({ model: 'other' }), keys)).toEqual({ text: '常规调度', cls: 'badge-success' })
  })
})

describe('结论 runtimeSummary', () => {
  it('还没有数据：结论为空', () => {
    expect(runtimeSummary(null).headline).toBe('')
  })
  it('故障保护关了、权重设置没生效，分别写明', () => {
    expect(runtimeSummary(view({ enabled: false })).headline).toBe('故障保护已关闭')
    expect(runtimeSummary(view({ apply: false })).headline).toContain('权重设置生效')
  })
  it('一切正常', () => {
    const s = runtimeSummary(view({ items: [item({})] }))
    expect(s.headline).toBe('运行正常，没有账号被故障降权或暂停分配')
    expect(s.tone).toBe('text-emerald-600')
  })
  it('暂停分配中的和故障降权的一起写', () => {
    const s = runtimeSummary(view({
      items: [item({ avoid_until: '2026-11-29T12:00:00Z', avoids_hour: 2 }), item({ account_id: 2, avoids_hour: 1 })],
      squeezed: [{ account_id: 2, model: 'm' }]
    }))
    expect(s.headline).toBe('1 个账号 × 模型暂停分配中，1 个已故障降权')
    expect(s.tone).toBe('text-red-600')
    expect(s.pausedRecent).toBe(3)
  })
  it('恢复期里的和被压低份额的是同一个账号 × 模型，只算一次', () => {
    const s = runtimeSummary(view({ items: [item({ ramping: true })], squeezed: [{ account_id: 1, model: 'm' }] }))
    expect(s.reduced).toBe(1)
    expect(s.headline).toBe('1 个账号 × 模型已故障降权')
  })
  it('近 24 小时暂停分配次数只数暂停，不数反复暂停', () => {
    const s = runtimeSummary(view({ events: [{ kind: 'avoid' }, { kind: 'avoid' }, { kind: 'escalate' }] }))
    expect(s.pausedDay).toBe(2)
  })
})

describe('新接入放量', () => {
  const none = new Set<string>()
  it('写新接入放量和第几档；流量少只说明攒得慢，不是要人处理', () => {
    const s = nowState(item({ ramping: true, fresh: true, tier: 1, tiers: 4, tier_cap: 0.01 }), none)
    expect(s).toEqual({ text: '新接入放量 第 1/4 档 · 分配上限 1%', cls: 'badge-primary' })
    const slow = nowState(item({ ramping: true, fresh: true, stalled: true, tier: 1, tiers: 4, tier_cap: 0.01 }), none)
    expect(slow.text).toBe('新接入放量 第 1/4 档 · 分配上限 1%（流量少，成功次数攒得慢）')
    expect(slow.cls).toBe('badge-primary')
  })
  it('不计入已故障降权', () => {
    const s = runtimeSummary(view({ items: [item({ ramping: true, fresh: true })] }))
    expect(s.reduced).toBe(0)
    expect(s.headline).toBe('运行正常，没有账号被故障降权或暂停分配')
  })
})
