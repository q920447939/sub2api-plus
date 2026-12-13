import { describe, expect, it } from 'vitest'
import type { Rule } from '../api'
import { LV, flowText, ruleText } from '../shared/format'

const rule = (p: Partial<Rule>): Rule => ({ account_id: 1, group_id: 1, model: '', weight: 1, hard: false, source: 'manual', created_at: '', ...p })

describe('flowText', () => {
  it('账号行：只在某个模型上调过，不能写「正常」', () => {
    const rs = [3, 6, 11].map((g) => rule({ group_id: g, model: 'gpt-6.1-sol', weight: 1.5, pct: 91 }))
    expect(flowText(rs, 5, null)).toEqual({ text: 'gpt-6.1-sol 91%', tone: 'part' })
  })
  it('账号行：调了几个模型', () => {
    const rs = [rule({ model: 'a', weight: 0 }), rule({ model: 'b', weight: 0.3 })]
    expect(flowText(rs, 2, null)).toEqual({ text: '已调 2 个模型', tone: 'part' })
  })
  it('同一个模型在各分组设置不一样', () => {
    const rs = [rule({ group_id: 1, model: 'a', weight: 1.5, pct: 90 }), rule({ group_id: 2, model: 'a', weight: 1.5, pct: 91 })]
    expect(flowText(rs, 2, null).text).toBe('a 已调')
  })
  it('没有任何设置还是「正常」，全部模型的设置优先显示', () => {
    expect(flowText([], 2, null)).toEqual({ text: '正常', tone: '' })
    expect(flowText([rule({ weight: 1.5, pct: 20 }), rule({ model: 'a', weight: 0 })], 1, null).text).toBe('20%')
  })
})

describe('权重 0 的叫法：「暂停分配」只留给故障保护', () => {
  it('ruleText：不分份额的叫零权重，连零权重也不接的叫全停', () => {
    expect(ruleText(rule({ weight: 0 }))).toBe('零权重')
    expect(ruleText(rule({ weight: 0, hard: true }))).toBe('全停')
    expect(ruleText(null)).toBe('正常')
  })
  it('flowText：所有分组都设成权重 0 时按钮上的字', () => {
    expect(flowText([rule({ weight: 0 })], 1, null)).toEqual({ text: '零权重', tone: 'off' })
    expect(flowText([rule({ weight: 0, hard: true })], 1, null)).toEqual({ text: '全停', tone: 'off' })
    expect(flowText([rule({ group_id: 1, weight: 0, hard: true }), rule({ group_id: 2, weight: 0 })], 2, null).text).toBe('零权重')
  })
})

describe('LV 指标色阶：TTFT 与缓存命中率不标故障红', () => {
  it('LV.ttft：null 为灰，<=3s 为绿，>3s（含 >10s）为琥珀色而非红', () => {
    expect(LV.ttft(null)).toBe('text-gray-400')
    expect(LV.ttft(undefined)).toBe('text-gray-400')
    expect(LV.ttft(1.2)).toBe('text-emerald-600')
    expect(LV.ttft(3)).toBe('text-emerald-600')
    expect(LV.ttft(5.4)).toBe('text-amber-600')
    expect(LV.ttft(18.5)).toBe('text-amber-600')
    expect(LV.ttft(60)).not.toContain('red')
  })

  it('LV.cache：null 为灰，>=60 为绿，>=30 为琥珀色，<30 为中性灰而非红', () => {
    expect(LV.cache(null)).toBe('text-gray-400')
    expect(LV.cache(undefined)).toBe('text-gray-400')
    expect(LV.cache(60)).toBe('text-emerald-600')
    expect(LV.cache(85.2)).toBe('text-emerald-600')
    expect(LV.cache(30)).toBe('text-amber-600')
    expect(LV.cache(45)).toBe('text-amber-600')
    expect(LV.cache(12)).toBe('text-gray-500 dark:text-dark-300')
    expect(LV.cache(0)).toBe('text-gray-500 dark:text-dark-300')
    expect(LV.cache(0)).not.toContain('red')
  })
})
