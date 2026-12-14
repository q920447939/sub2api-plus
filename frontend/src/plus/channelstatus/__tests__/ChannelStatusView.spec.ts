import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import ChannelStatusView from '../ChannelStatusView.vue'
import type { Snapshot } from '../api'
import { formatCacheRate, formatTTFT } from '../status'

const getSnapshot = vi.fn()
// 用普通函数转发：失败场景直接返回 rejected promise，不经过 vi.fn 的结果追踪
let failWith: unknown = null
vi.mock('../api', () => ({
  getSnapshot: (...a: unknown[]) => (failWith ? Promise.reject(failWith) : getSnapshot(...a))
}))

const bucket = (status: 'up' | 'unknown', kind: 'judged' | 'no_traffic' | 'low_sample' | 'missing' = status === 'up' ? 'judged' : 'no_traffic', requests = status === 'up' ? 100 : 0) => ({
  t: '2026-11-04T10:00:00+08:00',
  score: status === 'up' ? 97 : null,
  status,
  kind,
  requests
})

const LONG_NAME = 'cursor反代cc   备用 缓存有点炸，优先用另外一个分组，这里只是兜底使用'

const snap: Snapshot = {
  granularity: 'hour',
  refresh_seconds: 60,
  data_through: null,
  platforms: [
    {
      platform: 'anthropic',
      name: 'Claude',
      groups: [
        { group_id: 1, name: 'Claude Max', subtitle: '官方直连', rate_multiplier: 1.4, status: 'up', score: 97, window_minutes: 15, requests: 120, ttft_p50_ms: 2667, cache_rate: 78.4, history: [bucket('up'), bucket('unknown', 'low_sample', 3)] },
        { group_id: 2, name: LONG_NAME, subtitle: '', rate_multiplier: 1, status: 'unknown', score: null, window_minutes: 0, requests: 0, ttft_p50_ms: null, cache_rate: null, history: [bucket('unknown'), bucket('unknown')] }
      ]
    },
    {
      platform: 'openai',
      name: 'OpenAI',
      groups: [{ group_id: 3, name: 'GPT', subtitle: '', rate_multiplier: 0.08, status: 'down', score: 12, window_minutes: 60, requests: 88, ttft_p50_ms: 620, cache_rate: null, history: [bucket('up'), bucket('up')] }]
    }
  ]
}

const mountView = () => mount(ChannelStatusView, { global: { stubs: { AppLayout: { template: '<div><slot /></div>' } } } })

describe('ChannelStatusView', () => {
  beforeEach(() => {
    getSnapshot.mockReset()
    failWith = null
  })

  it('渲染第一个平台的分组', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()

    const rows = w.findAll('[data-testid="cs-group-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Claude Max')
    expect(rows[0].text()).toContain('正常')
    expect(rows[0].text()).toContain('97')
    expect(rows[1].text()).toContain('暂无数据')
    expect(rows[1].text()).toContain('--')
    expect(rows[0].findAll('[data-testid="cs-history"] > div')).toHaveLength(2)
    // 不展示顶部汇总统计
    expect(w.text()).not.toContain('部分异常')
    expect(w.text()).not.toContain('平均健康分')
    w.unmount()
  })

  it('图例只讲正常/降级/异常/暂无数据，不暴露后台口径', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()
    const legend = w.find('[data-testid="cs-legend"]').text()
    for (const label of ['正常', '降级', '异常', '暂无数据']) {
      expect(legend).toContain(label)
    }
    const rows = w.findAll('[data-testid="cs-group-row"]')
    for (const el of [w.text(), ...rows.map((r) => r.text())]) {
      expect(el).not.toContain('次请求')
      expect(el).not.toContain('样本')
      expect(el).not.toContain('数据缺失')
      expect(el).not.toContain('无请求')
      expect(el).not.toContain('数据更新至')
      expect(el).not.toContain('分钟')
    }
    expect(rows[0].find('[data-testid="cs-group-basis"]').exists()).toBe(false)
    w.unmount()
  })

  it('Tab 显示平台 Logo，不再显示汇总状态圆点', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()
    const tabs = w.findAll('[data-testid="cs-tabs"] button')
    expect(tabs).toHaveLength(2)
    for (const tab of tabs) {
      expect(tab.find('svg').exists()).toBe(true)
      expect(tab.find('.rounded-full.h-2').exists()).toBe(false)
    }
    // OpenAI 下有一个「异常」分组，Tab 上也不再标红
    expect(tabs[1].html()).not.toContain('bg-red-500')
    expect(tabs[0].text()).toContain('Claude')
    expect(tabs[0].text()).toContain('2')
    w.unmount()
  })

  it('每个分组显示基础倍率，长名称完整显示不截断', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()
    const rows = w.findAll('[data-testid="cs-group-row"]')
    expect(rows[0].find('[data-testid="cs-group-rate"]').text()).toBe('1.40x')
    expect(rows[1].find('[data-testid="cs-group-rate"]').text()).toBe('1.00x')
    const name = rows[1].find('[data-testid="cs-group-name"]')
    expect(name.text()).toBe(LONG_NAME)
    expect(name.classes()).not.toContain('truncate')

    await w.findAll('[data-testid="cs-tabs"] button')[1].trigger('click')
    expect(w.find('[data-testid="cs-group-rate"]').text()).toBe('0.08x')
    w.unmount()
  })

  it('切换 Tab 显示对应平台的分组', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()
    await w.findAll('[data-testid="cs-tabs"] button')[1].trigger('click')
    const openai = w.findAll('[data-testid="cs-group-row"]')
    expect(openai).toHaveLength(1)
    expect(openai[0].text()).toContain('异常')
    w.unmount()
  })

  it('悬停历史格只显示时段和状态', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()
    const row = w.findAll('[data-testid="cs-group-row"]')[0]
    expect(row.find('[data-testid="cs-history-tip"]').exists()).toBe(false)
    await row.findAll('[data-testid="cs-history"] > div')[0].trigger('pointerover')
    const tip = row.find('[data-testid="cs-history-tip"]')
    expect(tip.text()).toMatch(/\d{2}-\d{2} \d{2}:00 – \d{2}:00/)
    expect(tip.text()).toContain('正常')
    expect(tip.text()).not.toContain('97')
    await row.findAll('[data-testid="cs-history"] > div')[1].trigger('pointerover')
    const tip2 = row.find('[data-testid="cs-history-tip"]').text()
    expect(tip2).toContain('进行中')
    expect(tip2).toContain('暂无数据')
    expect(tip2).not.toContain('次请求')
    expect(tip2).not.toContain('样本')
    await row.find('[data-testid="cs-history"]').element.parentElement!.dispatchEvent(new Event('pointerleave'))
    await w.vm.$nextTick()
    expect(row.find('[data-testid="cs-history-tip"]').exists()).toBe(false)
    w.unmount()
  })

  it('切换粒度会带参数重新请求', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()
    const dayBtn = w.findAll('button').find((b) => b.text() === '按天')!
    await dayBtn.trigger('click')
    await flushPromises()
    expect(getSnapshot).toHaveBeenLastCalledWith('day')
    w.unmount()
  })

  it('功能关闭（404）时显示未开放', async () => {
    failWith = { status: 404 }
    const w = mountView()
    await flushPromises()
    expect(w.text()).toContain('渠道状态暂未开放')
    w.unmount()
  })

  it('首字耗时与缓存率按规则展示与隐藏', async () => {
    getSnapshot.mockResolvedValue(snap)
    const w = mountView()
    await flushPromises()

    const rows = w.findAll('[data-testid="cs-group-row"]')
    expect(rows[0].find('[data-testid="cs-group-metrics"]').text()).toBe('首字 2.7s·缓存 78%')
    expect(rows[1].find('[data-testid="cs-group-metrics"]').exists()).toBe(false)

    await w.findAll('[data-testid="cs-tabs"] button')[1].trigger('click')
    const openaiRow = w.find('[data-testid="cs-group-row"]')
    expect(openaiRow.find('[data-testid="cs-group-ttft"]').text()).toBe('首字 620ms')
    expect(openaiRow.find('[data-testid="cs-group-cache"]').exists()).toBe(false)
    w.unmount()
  })
})

describe('channelstatus formatters', () => {
  it('formatTTFT handles boundaries and null/invalid inputs', () => {
    expect(formatTTFT(null)).toBeNull()
    expect(formatTTFT(undefined)).toBeNull()
    expect(formatTTFT(-1)).toBeNull()
    expect(formatTTFT(Number.NaN)).toBeNull()
    expect(formatTTFT(0)).toBe('0ms')
    expect(formatTTFT(450)).toBe('450ms')
    expect(formatTTFT(999)).toBe('999ms')
    expect(formatTTFT(999.6)).toBe('1.0s')
    expect(formatTTFT(1000)).toBe('1.0s')
    expect(formatTTFT(2667)).toBe('2.7s')
  })

  it('formatCacheRate handles rounding, 0%, and null/invalid inputs', () => {
    expect(formatCacheRate(null)).toBeNull()
    expect(formatCacheRate(undefined)).toBeNull()
    expect(formatCacheRate(-0.1)).toBeNull()
    expect(formatCacheRate(Number.POSITIVE_INFINITY)).toBeNull()
    expect(formatCacheRate(0)).toBe('0%')
    expect(formatCacheRate(78.4)).toBe('78%')
    expect(formatCacheRate(78.6)).toBe('79%')
    expect(formatCacheRate(100)).toBe('100%')
  })
})
