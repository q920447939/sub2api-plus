import { describe, expect, it } from 'vitest'
import type { GroupLaneRow } from '../api'
import { sourceText, whyText } from '../shared/laneText'

const row = (p: Partial<GroupLaneRow>): GroupLaneRow => ({
  account_id: 1, weight: 1, base_source: '', state: 'normal', base_pct: 50, target: 50, actual: 50, dev: 0, ok: 10, fail: 0, ...p
})

describe('线路明细的说法（分组页和账号详情共用）', () => {
  it('权重来源', () => {
    expect(sourceText('manual')).toBe('人工设定')
    expect(sourceText('migrate')).toBe('初始基线')
    expect(sourceText('')).toBe('默认权重')
  })
  it('全停写明不接任何请求', () => {
    expect(whyText(row({ hard: true, weight: 0, state: 'zero' }))).toContain('全停')
  })
  it('零权重写明来源和排在名单最后', () => {
    const manual = whyText(row({ weight: 0, state: 'zero', base_source: 'manual' }))
    expect(manual).toContain('人工设成了零权重')
    expect(manual).toContain('排在名单最后')
    expect(whyText(row({ weight: 0, state: 'zero', base_source: 'migrate' }))).toContain('初始基线')
  })
  it('新接入写明从低档起步', () => {
    expect(whyText(row({ state: 'fresh' }))).toContain('从低档起步')
  })
  it('常规调度不写', () => {
    expect(whyText(row({}))).toBe('')
  })
})
