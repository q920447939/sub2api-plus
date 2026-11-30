import { describe, expect, it } from 'vitest'
import { devText, devTone, okRate, rateStatus, rateText, shareText, weightText } from '../shared/rate'

const MINUS = '−'

describe('成功率', () => {
  it('没有请求算不出来，不能写成 0% 或 100%', () => {
    expect(okRate(0, 0)).toBeNull()
    expect(rateText(null)).toBe('—')
    expect(rateStatus(null)).toBe('unknown')
  })
  it('成功 90、失败 10 是 90%', () => {
    expect(okRate(90, 10)).toBe(90)
    expect(rateText(92.54)).toBe('92.5%')
  })
  it('99.95% 以上写 100%', () => {
    expect(rateText(99.96)).toBe('100%')
  })
  it('98% 以上正常、90% 以上降级、再低异常', () => {
    expect(rateStatus(98)).toBe('up')
    expect(rateStatus(90)).toBe('warn')
    expect(rateStatus(89.9)).toBe('down')
  })
})

describe('份额和偏差', () => {
  it('不到 1% 写 <1%，0 就是 0%', () => {
    expect(shareText(0.4)).toBe('<1%')
    expect(shareText(0)).toBe('0%')
    expect(shareText(97.4)).toBe('97%')
  })
  it('偏差不到半个百分点不写', () => {
    expect(devText(0.4)).toBe('—')
    expect(devText(-0.3)).toBe('—')
  })
  it('偏差带正负号，单位是百分点、不带 %', () => {
    expect(devText(5)).toBe('+5')
    expect(devText(-6.2)).toBe(`${MINUS}6`)
  })
  it('偏差 10 个点以上红、3 个点以上黄，其余灰', () => {
    expect(devTone(-10)).toContain('red')
    expect(devTone(3)).toContain('amber')
    expect(devTone(2.9)).toContain('gray')
  })
})

describe('基准权重', () => {
  it('最多两位小数，很小的写 <0.01，0 就是 0', () => {
    expect(weightText(3.744)).toBe('3.74')
    expect(weightText(0.004)).toBe('<0.01')
    expect(weightText(0)).toBe('0')
  })
})
