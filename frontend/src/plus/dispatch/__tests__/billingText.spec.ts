import { describe, expect, it } from 'vitest'
import { hoursText, rateText, readToast, urgent, usd } from '../shared/billingText'

describe('上游余额的说法', () => {
  it('金额：100 美元以上不写小数', () => {
    expect(usd(312.014)).toBe('$312')
    expect(usd(16.21)).toBe('$16.21')
    expect(usd(undefined)).toBe('—')
  })
  it('超大额度换成万、亿', () => {
    expect(usd(929036.59)).toBe('$929037')
    expect(usd(9874927.72)).toBe('$987.5 万')
    expect(usd(999999959723.6)).toBe('$10000 亿')
  })
  it('还能用多久：分钟、小时、天', () => {
    expect(hoursText(0.4)).toBe('24 分钟')
    expect(hoursText(5.1)).toBe('5 小时')
    expect(hoursText(72)).toBe('3 天')
    expect(hoursText(1e9)).toBe('一年以上')
  })
  it('倍率最多三位小数', () => {
    expect(rateText(0.05163)).toBe('0.052')
    expect(rateText(undefined)).toBe('—')
  })
  it('已用完或 6 小时内用完算紧急', () => {
    expect(urgent({ empty: true })).toBe(true)
    expect(urgent({ hours_left: 5 })).toBe(true)
    expect(urgent({ hours_left: 20 })).toBe(false)
  })

  it('读取余额的结果如实说：读到才算成功，失败和没去读都不报成功', () => {
    expect(readToast({ status: 'ok' })).toEqual({ kind: 'success', text: '已读取上游余额' })
    const failed = readToast({ status: 'failed', message: '上游拒绝了这个 Key（HTTP 401）' })
    expect(failed.kind).toBe('warning')
    expect(failed.text).toContain('HTTP 401')
    const skipped = readToast({ status: 'skipped', message: '上游不是 Sub2API 或 New API，读不了余额' })
    expect(skipped.kind).toBe('info')
    expect(skipped.text).toContain('读不了余额')
    expect(readToast({ status: 'failed' }).text).toContain('读取失败')
  })
})
