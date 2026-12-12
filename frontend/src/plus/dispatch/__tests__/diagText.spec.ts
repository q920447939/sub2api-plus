// [plus] 分组诊断纯函数单测：Token 加权 24h 缓存均值、Ops 深链参数、时间窗口与分级着色
import { describe, expect, it } from 'vitest'
import {
  blockReasonI18nKey,
  buildOpsLinkQuery,
  cacheDeltaText,
  cacheDeltaTone,
  calcTokenWeightedCacheRate,
  concurrencyTone,
  diagLevelTone,
  diagStripeClass,
  failRateTone,
  formatPct1,
  formatTps,
  formatTtftMs,
  formatUsd,
  normalizeWindowSec,
  opsTimeRange,
  ttftTone
} from '../shared/diagText'

describe('diagText · 分组诊断格式化与口径工具', () => {
  it('normalizeWindowSec 仅接受 900/3600/86400，其余回退 900', () => {
    expect(normalizeWindowSec(undefined)).toBe(900)
    expect(normalizeWindowSec('3600')).toBe(3600)
    expect(normalizeWindowSec(86400)).toBe(86400)
    expect(normalizeWindowSec('123')).toBe(900)
  })

  it('opsTimeRange 按规范映射 900 -> 30m, 3600 -> 1h, 86400 -> 24h', () => {
    expect(opsTimeRange(900)).toBe('30m')
    expect(opsTimeRange(3600)).toBe('1h')
    expect(opsTimeRange(86400)).toBe('24h')
  })

  it('buildOpsLinkQuery 对普通平台保留 platform，对 composite 省略 platform', () => {
    expect(
      buildOpsLinkQuery({
        platform: 'anthropic',
        groupId: 12,
        accountId: 7,
        windowSec: 900
      })
    ).toEqual({
      platform: 'anthropic',
      group_id: '12',
      account_id: '7',
      tr: '30m',
      open_error_details: '1',
      error_type: 'upstream'
    })

    const compositeQuery = buildOpsLinkQuery({
      platform: 'composite',
      groupId: 99,
      accountId: 5,
      windowSec: 86400
    })
    expect(compositeQuery).toEqual({
      group_id: '99',
      account_id: '5',
      tr: '24h',
      open_error_details: '1',
      error_type: 'upstream'
    })
    expect('platform' in compositeQuery).toBe(false)
  })

  it('calcTokenWeightedCacheRate 严格按 Token 加权 (SUM(cache_read)/SUM(cache_total))，而非按请求数加权', () => {
    // 小时 1: 请求多但 token 少，缓存率 10% (1,000 / 10,000)
    // 小时 2: 请求少但 token 极大，缓存率 90% (891,000 / 990,000)
    // 请求数均值会是 50%，Token 加权均值应为 892,000 / 1,000,000 = 89.2%
    const rate = calcTokenWeightedCacheRate([
      { cache_read: 1000, cache_total: 10000 },
      { cache_read: 891000, cache_total: 990000 }
    ])
    expect(rate).toBe(89.2)
    expect(calcTokenWeightedCacheRate([{ cache_read: 0, cache_total: 0 }])).toBeNull()
    expect(calcTokenWeightedCacheRate([])).toBeNull()
  })

  it('格式与色阶映射覆盖阈值边界', () => {
    expect(formatTtftMs(null)).toBe('—')
    expect(formatTtftMs(450)).toBe('450ms')
    expect(formatTtftMs(2950)).toBe('3.0s')
    expect(formatPct1(1.23)).toBe('1.2%')
    expect(formatPct1(undefined)).toBe('—')
    expect(formatTps(42.56, 10)).toBe('42.6')
    expect(formatTps(0, 0)).toBe('—')
    expect(cacheDeltaText(-14.2)).toBe('↓ 14.2pt')
    expect(cacheDeltaText(3.4)).toBe('↑ 3.4pt')
    expect(cacheDeltaText(0)).toBe('0.0pt')
    expect(cacheDeltaText(null)).toBe('')
    expect(formatUsd(4.25)).toBe('$4.25')
    expect(formatUsd(0.0042)).toBe('$0.0042')

    expect(diagLevelTone('bad')).toBe('red')
    expect(diagLevelTone('warn')).toBe('amber')
    expect(diagLevelTone('good')).toBe('green')
    expect(diagLevelTone('idle')).toBe('gray')
    expect(diagStripeClass('bad')).toContain('red')

    expect(failRateTone(10)).toContain('red')
    expect(failRateTone(3)).toContain('amber')
    expect(failRateTone(0.5)).toContain('emerald')

    expect(ttftTone(12000)).toContain('red')
    expect(ttftTone(6000)).toContain('amber')
    expect(cacheDeltaTone(-20)).toContain('red')
    expect(cacheDeltaTone(-10, true)).toContain('amber')
    expect(concurrencyTone(9, 10, 0)).toContain('red')
    expect(concurrencyTone(5, 10, 2)).toContain('amber')
    expect(blockReasonI18nKey('guard_paused')).toBe('plus.dispatchDiag.blockReason.guard_paused')
    expect(blockReasonI18nKey('not_serving')).toBe('plus.dispatchDiag.blockReason.not_serving')
    expect(blockReasonI18nKey('zero_weight')).toBe('plus.dispatchDiag.blockReason.zero_weight')
  })
})
