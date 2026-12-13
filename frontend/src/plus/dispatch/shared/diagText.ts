// [plus] 上游调度台 · 分组诊断：格式化、状态配色、Ops 深链参数与 Token 加权缓存均率计算
import type { DiagLevel, OverviewGroup, OverviewModelStat, TrendPoint, WindowSec } from '../api'
import { num } from './format'

export const DIAG_WINDOWS: readonly WindowSec[] = [900, 3600, 86400]

export function normalizeWindowSec(raw: unknown): WindowSec {
  const n = Number(raw)
  if (n === 3600) return 3600
  if (n === 86400) return 86400
  return 900
}

export function opsTimeRange(win: number): '30m' | '1h' | '24h' {
  if (win === 86400) return '24h'
  if (win === 3600) return '1h'
  return '30m'
}

export interface OpsLinkQueryOptions {
  platform?: string
  groupId?: number
  accountId?: number
  userId?: number
  windowSec: number
  errorType?: 'request' | 'upstream'
}

export function buildOpsLinkQuery(opts: OpsLinkQueryOptions): Record<string, string> {
  const q: Record<string, string> = {}
  const plat = (opts.platform || '').trim()
  if (plat && plat !== 'composite') {
    q.platform = plat
  }
  if (opts.groupId != null && opts.groupId > 0) {
    q.group_id = String(opts.groupId)
  }
  if (opts.accountId != null && opts.accountId > 0) {
    q.account_id = String(opts.accountId)
  }
  if (opts.userId != null && opts.userId > 0) {
    q.user_id = String(opts.userId)
  }
  q.tr = opsTimeRange(opts.windowSec)
  q.open_error_details = '1'
  q.error_type = opts.errorType ?? 'upstream'
  return q
}

export function isHideableIdleGroup(g: OverviewGroup): boolean {
  const total = g.client_total ?? (g.ok + g.fail)
  if (total > 0) return false
  if (g.level !== 'idle') return false
  if ((g.dead_lanes ?? 0) > 0) return false
  if (g.serving === 0 && ((g.keys ?? 0) > 0 || (g.users ?? 0) > 0)) return false
  return true
}

/**
 * 计算 24 小时 Token 加权缓存命中率（SUM(cache_read) / SUM(cache_total) * 100，保留 1 位小数）。
 * 禁止按请求数加权平均。
 */
export function calcTokenWeightedCacheRate(
  points: Pick<TrendPoint, 'cache_read' | 'cache_total'>[]
): number | null {
  let totalRead = 0
  let totalTokens = 0
  for (const p of points) {
    if (Number.isFinite(p.cache_total) && p.cache_total > 0) {
      totalTokens += p.cache_total
      if (Number.isFinite(p.cache_read) && p.cache_read > 0) {
        totalRead += p.cache_read
      }
    }
  }
  if (totalTokens <= 0) return null
  return Math.round((totalRead * 1000) / totalTokens) / 10
}

export type DiagTagTone = 'red' | 'amber' | 'green' | 'gray'

export function diagLevelTone(level?: DiagLevel): DiagTagTone {
  switch (level) {
    case 'bad':
      return 'red'
    case 'warn':
      return 'amber'
    case 'good':
      return 'green'
    default:
      return 'gray'
  }
}

export function diagStripeClass(level?: DiagLevel): string {
  switch (level) {
    case 'bad':
      return 'bg-red-500'
    case 'warn':
      return 'bg-amber-500'
    case 'good':
      return 'bg-emerald-500'
    default:
      return 'bg-gray-300 dark:bg-dark-600'
  }
}

export function failRateTone(rate?: number | null): string {
  if (rate == null || !Number.isFinite(rate)) return 'text-gray-400'
  if (rate >= 10) return 'text-red-600 dark:text-red-400'
  if (rate >= 3) return 'text-amber-600 dark:text-amber-400'
  return 'text-emerald-600 dark:text-emerald-400'
}

export function ttftTone(ms?: number | null, alert?: boolean): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return 'text-gray-400'
  if (alert) return 'text-amber-600 dark:text-amber-400'
  return ''
}

export function tpsTone(tps?: number | null, samples?: number, alert?: boolean): string {
  if (tps == null || !Number.isFinite(tps) || tps <= 0 || (samples != null && samples <= 0)) {
    return 'text-gray-400'
  }
  if (alert) return 'text-amber-600 dark:text-amber-400'
  return ''
}

export function formatPct1(v?: number | null): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v.toFixed(1)}%`
}

export function formatTtftMs(ms?: number | null): string {
  if (ms == null || !Number.isFinite(ms) || ms <= 0) return '—'
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.round(ms)}ms`
}

export function formatTps(tps?: number | null, samples?: number): string {
  if (tps == null || !Number.isFinite(tps) || tps <= 0 || (samples != null && samples <= 0)) {
    return '—'
  }
  return tps.toFixed(1)
}

export function formatTpsWithUnit(tps?: number | null, samples?: number): string {
  const formatted = formatTps(tps, samples)
  return formatted === '—' ? '—' : `${formatted} tok/s`
}

export function formatConcurrencyLimit(conc: number, maxConc: number, unlimitedSuffix = '（不限）'): string {
  if (maxConc >= 999 || maxConc <= 0) {
    return `${num(conc)}${unlimitedSuffix}`
  }
  return `${num(conc)} / ${num(maxConc)}`
}

export function formatModelTooltip(models?: OverviewModelStat[] | null): string {
  const list = models ?? []
  if (!list.length) return ''
  return list
    .slice(0, 3)
    .map(
      (m) =>
        `${m.model} (${formatPct1(m.share)}) · ${formatTtftMs(m.ttft_ms)} · ${formatTpsWithUnit(m.tps)} · ${formatPct1(m.cache_rate)}`
    )
    .join('\n')
}

export function cacheDeltaText(delta?: number | null): string {
  if (delta == null || !Number.isFinite(delta)) return ''
  if (Math.abs(delta) < 0.05) return '0.0pt'
  const arrow = delta > 0 ? '↑' : '↓'
  return `${arrow} ${Math.abs(delta).toFixed(1)}pt`
}

export function cacheDeltaTone(delta?: number | null, alert?: boolean): string {
  if (delta == null || !Number.isFinite(delta)) return 'text-gray-400'
  if (delta <= -20) return 'text-red-600 dark:text-red-400'
  if (delta <= -10 || alert) return 'text-amber-600 dark:text-amber-400'
  if (delta < 0) return 'text-amber-600 dark:text-amber-400'
  return 'text-emerald-600 dark:text-emerald-400'
}

export function concurrencyTone(conc: number, cap: number, waiting = 0): string {
  if (cap > 0 && cap < 999 && conc / cap >= 0.85) return 'text-red-600 dark:text-red-400'
  if (waiting > 0) return 'text-amber-600 dark:text-amber-400'
  return ''
}

export function formatUsd(v?: number | null): string {
  if (v == null || !Number.isFinite(v)) return '$0.00'
  if (v > 0 && v < 0.01) return `$${v.toFixed(4)}`
  return `$${v.toFixed(2)}`
}

export function failureCategoryColor(category: string): string {
  switch (category) {
    case 'rate_limit':
      return '#ef4444'
    case 'auth':
      return '#dc2626'
    case 'upstream_5xx':
      return '#f97316'
    case 'timeout':
      return '#f59e0b'
    case 'no_account':
      return '#991b1b'
    default:
      return '#94a3b8'
  }
}

export function blockReasonI18nKey(reason?: string): string {
  switch (reason) {
    case 'gate_balance':
      return 'plus.dispatchDiag.blockReason.gate_balance'
    case 'gate_key':
      return 'plus.dispatchDiag.blockReason.gate_key'
    case 'gate_balance_fallback':
      return 'plus.dispatchDiag.blockReason.gate_balance_fallback'
    case 'gate_key_fallback':
      return 'plus.dispatchDiag.blockReason.gate_key_fallback'
    case 'hard_block':
      return 'plus.dispatchDiag.blockReason.hard_block'
    case 'guard_paused':
      return 'plus.dispatchDiag.blockReason.guard_paused'
    case 'not_serving':
      return 'plus.dispatchDiag.blockReason.not_serving'
    case 'zero_weight':
      return 'plus.dispatchDiag.blockReason.zero_weight'
    default:
      return ''
  }
}
