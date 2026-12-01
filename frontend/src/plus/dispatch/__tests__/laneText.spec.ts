import { describe, expect, it } from 'vitest'
import type { AutoDetail, GroupLaneRow } from '../api'
import { autoText, autoTip, expiresText, sourceText, whyText } from '../shared/laneText'

const row = (p: Partial<GroupLaneRow>): GroupLaneRow => ({
  account_id: 1, weight: 1, base_source: '', state: 'normal', base_pct: 50, target: 50, actual: 50, dev: 0, ok: 10, fail: 0, ...p
})

const detail: AutoDetail = {
  strategy: 'balanced', samples: 1234.5, ttft_sec: 2.1, gen_sec: 9.4, fail_sec: 0.6, wait_sec: 12.1, lane_wait: 14.3,
  rate: 0.05, rate_source: 'measured', cache_hit: 0.62, eff_rate: 0.048, lane_rate: 0.07, score: 1.4, target: 1.38, smoothed: true
}

describe('线路明细的说法（分组页和账号详情共用）', () => {
  it('权重来源', () => {
    expect(sourceText('manual')).toBe('人工设定')
    expect(sourceText('auto')).toBe('自动权重')
    expect(sourceText('')).toBe('普通份额')
  })
  it('自动权重写明等待时间和有效倍率各比线路平均怎样', () => {
    const s = autoText(detail)
    expect(s).toContain('均衡')
    expect(s).toContain('等 12 秒（线路平均 14）')
    expect(s).toContain('实测 0.05')
    expect(autoTip(detail)).toContain('首字 2.1 + 生成 9.4 + 失败折算 0.6')
    expect(autoTip(detail)).toContain('逐步靠过去')
    expect(autoText(undefined)).toBe('')
  })
  it('人工设定的到期时间', () => {
    expect(expiresText('2026-12-08T10:30:00+08:00')).toMatch(/^到 12-0[78] \d\d:30$/)
    expect(expiresText(undefined)).toBe('')
  })
  it('全停写明不接任何请求', () => {
    expect(whyText(row({ hard: true, weight: 0, state: 'zero' }))).toContain('全停')
  })
  it('零权重写明来源和排在名单最后', () => {
    const manual = whyText(row({ weight: 0, state: 'zero', base_source: 'manual' }))
    expect(manual).toContain('人工设成了零权重')
    expect(manual).toContain('排在名单最后')
  })
  it('放量验证写明从低档起步和原因', () => {
    const s = whyText(row({ state: 'fresh' }))
    expect(s).toContain('从低档起步')
    expect(s).toContain('最近 24 小时没有成功过')
  })
  it('常规调度不写', () => {
    expect(whyText(row({}))).toBe('')
  })
})
