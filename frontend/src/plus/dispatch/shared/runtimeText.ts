// [plus] 故障处置的文字和汇总：当前状态、结论、时间。从旧的自动处置页抽出来，都是纯函数，便于单测
import type { RuntimeItem, RuntimeView } from '../api'

export const pct = (x: number) => Math.round(x * 100)
const two = (n: number) => String(n).padStart(2, '0')

export function clock(iso: string): string {
  const d = new Date(iso)
  return `${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}`
}

export function ago(iso: string, nowMs = Date.now()): string {
  const t = new Date(iso).getTime()
  if (!iso || Number.isNaN(t) || t < Date.UTC(2000, 0, 1)) return '还没有请求' // 空时间（0001-01-01）
  const s = Math.max(0, Math.round((nowMs - t) / 1000))
  if (s < 60) return `${s} 秒前`
  if (s < 3600) return `${Math.round(s / 60)} 分钟前`
  return `${Math.round(s / 3600)} 小时前`
}

// 次数和失败数实际往前看了多久：请求多的账号就是统计窗口，请求少的账号会往前多看一会儿凑够证据
export function spanText(x: RuntimeItem, windowSeconds = 120): string {
  const s = x.span_seconds || windowSeconds
  return s % 60 === 0 ? `${s / 60} 分钟` : `${s} 秒`
}

// 份额被压低的账号 × 模型（在任一分组里被压低就算）：状态列不能还写「常规调度」
export const squeezedKeys = (v: RuntimeView | null): Set<string> => new Set((v?.squeezed ?? []).map((x) => `${x.account_id}|${x.model}`))

export interface NowState {
  text: string
  cls: string
}

export function nowState(x: RuntimeItem, squeezed: Set<string>): NowState {
  if (x.avoid_until) return { text: `暂停分配至 ${clock(x.avoid_until)}`, cls: 'badge-danger' }
  if (x.ramping && x.fresh) return { text: `新接入放量 第 ${x.tier}/${x.tiers} 档 · 分配上限 ${pct(x.tier_cap ?? 1)}%${x.stalled ? '（流量少，成功次数攒得慢）' : ''}`, cls: 'badge-primary' }
  if (x.ramping && x.stalled) return { text: `恢复期 第 ${x.tier}/${x.tiers} 档（${pct(x.tier_cap ?? 1)}%）· 久未升档，需要人处理`, cls: 'badge-danger' }
  if (x.ramping) return { text: `恢复期 第 ${x.tier}/${x.tiers} 档 · 分配上限 ${pct(x.tier_cap ?? 1)}%`, cls: 'badge-warning' }
  if (squeezed.has(`${x.account_id}|${x.model}`)) return { text: '故障降权（见下表）', cls: 'badge-warning' }
  return { text: '常规调度', cls: 'badge-success' }
}

export interface RuntimeSummary {
  headline: string
  tone: string
  paused: number
  reduced: number
  pausedRecent: number
  pausedDay: number
}

// 结论和几个数：暂停分配中的、已故障降权的（恢复期里的加上被压低份额的，同一个账号 × 模型只算一次）
export function runtimeSummary(v: RuntimeView | null): RuntimeSummary {
  const items = v?.items ?? []
  const paused = items.filter((x) => x.avoid_until).length
  const keys = new Set<string>()
  for (const x of items) if (!x.avoid_until && x.ramping && !x.fresh) keys.add(`${x.account_id}|${x.model}`)
  for (const k of squeezedKeys(v)) keys.add(k)
  const reduced = keys.size
  const pausedRecent = items.reduce((s, x) => s + x.avoids_hour, 0)
  const pausedDay = (v?.events ?? []).filter((e) => e.kind === 'avoid').length
  const base = { paused, reduced, pausedRecent, pausedDay }
  if (!v) return { ...base, headline: '', tone: '' }
  if (!v.config.enabled) return { ...base, headline: '故障保护已关闭', tone: 'text-gray-500' }
  if (!v.apply) return { ...base, headline: '「权重设置生效」已关闭：故障保护不起作用，401/402/403 交回上游处置', tone: 'text-amber-600' }
  if (paused) return { ...base, headline: `${paused} 个账号 × 模型暂停分配中${reduced ? `，${reduced} 个已故障降权` : ''}`, tone: 'text-red-600' }
  if (reduced) return { ...base, headline: `${reduced} 个账号 × 模型已故障降权`, tone: 'text-amber-600' }
  return { ...base, headline: '运行正常，没有账号被故障降权或暂停分配', tone: 'text-emerald-600' }
}
