import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import GroupRow from '../components/GroupRow.vue'
import HistoryBar from '../components/HistoryBar.vue'
import type { GroupView, HistoryBucket } from '../api'

function makeGroup(overrides: Partial<GroupView> = {}): GroupView {
  return {
    group_id: 1,
    name: 'Claude Max',
    subtitle: '',
    rate_multiplier: 1,
    status: 'up',
    score: 96,
    window_minutes: 15,
    requests: 120,
    ttft_p50_ms: 2667,
    cache_rate: 78.4,
    history: [
      {
        t: '2026-12-14T08:00:00Z',
        score: 96,
        status: 'up',
        kind: 'judged',
        requests: 120
      }
    ],
    ...overrides
  }
}

function mountRow(overrides: Partial<GroupView> = {}) {
  return mount(GroupRow, {
    props: {
      group: makeGroup(overrides),
      platform: 'anthropic',
      granularity: 'hour',
      span: '最近 48 小时'
    }
  })
}

describe('GroupRow metrics display acceptance (R2)', () => {
  it.each([
    { ttft: 450, cache: 0, wantTTFT: '首字 450ms', wantCache: '缓存 0%' },
    { ttft: 999, cache: 78.4, wantTTFT: '首字 999ms', wantCache: '缓存 78%' },
    { ttft: 1000, cache: 78.6, wantTTFT: '首字 1.0s', wantCache: '缓存 79%' },
    { ttft: 2667, cache: 100, wantTTFT: '首字 2.7s', wantCache: '缓存 100%' }
  ])('formats ttft=$ttft and cache=$cache cleanly', ({ ttft, cache, wantTTFT, wantCache }) => {
    const w = mountRow({ ttft_p50_ms: ttft, cache_rate: cache })
    const metrics = w.find('[data-testid="cs-group-metrics"]')
    expect(metrics.exists()).toBe(true)
    expect(metrics.find('[data-testid="cs-group-ttft"]').text()).toBe(wantTTFT)
    expect(metrics.find('[data-testid="cs-group-cache"]').text()).toBe(wantCache)
    expect(metrics.text()).toContain('·')
    w.unmount()
  })

  it('handles TTFT-only, cache-only, and both-null hiding rules', () => {
    // TTFT-only
    const wTTFT = mountRow({ ttft_p50_ms: 450, cache_rate: null })
    const m1 = wTTFT.find('[data-testid="cs-group-metrics"]')
    expect(m1.exists()).toBe(true)
    expect(m1.find('[data-testid="cs-group-ttft"]').text()).toBe('首字 450ms')
    expect(m1.find('[data-testid="cs-group-cache"]').exists()).toBe(false)
    expect(m1.text()).not.toContain('·')
    wTTFT.unmount()

    // Cache-only
    const wCache = mountRow({ ttft_p50_ms: null, cache_rate: 78 })
    const m2 = wCache.find('[data-testid="cs-group-metrics"]')
    expect(m2.exists()).toBe(true)
    expect(m2.find('[data-testid="cs-group-ttft"]').exists()).toBe(false)
    expect(m2.find('[data-testid="cs-group-cache"]').text()).toBe('缓存 78%')
    expect(m2.text()).not.toContain('·')
    wCache.unmount()

    // Both null -> Row 2 not rendered at all
    const wNone = mountRow({ ttft_p50_ms: null, cache_rate: null })
    expect(wNone.find('[data-testid="cs-group-metrics"]').exists()).toBe(false)
    wNone.unmount()
  })

  it('enforces neutral restraint styling and exposes no sample counts or window labels', () => {
    const w = mountRow({ ttft_p50_ms: 15000, cache_rate: 0, window_minutes: 15, requests: 321 })
    const metrics = w.find('[data-testid="cs-group-metrics"]')
    const cls = metrics.classes().join(' ')
    expect(cls).toContain('text-gray-400')
    expect(cls).not.toMatch(/\b(text|bg)-(red|amber|green|primary)-\d+/)

    const fullText = w.text()
    for (const forbidden of ['15m', '1h', '6h', '24h', 'samples', '样本', '321']) {
      expect(fullText).not.toContain(forbidden)
    }
    w.unmount()
  })

  it('preserves responsive layout classes on status container', () => {
    const w = mountRow()
    const statusBox = w.find('.md\\:w-56')
    expect(statusBox.exists()).toBe(true)
    for (const cls of ['flex-row', 'flex-wrap', 'items-center', 'justify-between', 'md:w-56']) {
      expect(statusBox.classes()).toContain(cls)
    }
    w.unmount()
  })
})

describe('HistoryBar tooltip restraint acceptance (R2)', () => {
  it('shows only time range and status in hover tooltip without TTFT or cache rate', async () => {
    const buckets: HistoryBucket[] = [
      { t: '2026-12-14T08:00:00Z', score: 95, status: 'up', kind: 'judged', requests: 88 },
      { t: '2026-12-14T09:00:00Z', score: null, status: 'unknown', kind: 'no_traffic', requests: 0 }
    ]
    const w = mount(HistoryBar, {
      props: { buckets, granularity: 'hour', span: '最近 48 小时' }
    })

    await w.findAll('[data-testid="cs-history"] > div')[0].trigger('pointerover')
    const tip = w.find('[data-testid="cs-history-tip"]')
    expect(tip.exists()).toBe(true)
    const text = tip.text()
    expect(text).toMatch(/\d{2}-\d{2} \d{2}:00 – \d{2}:00/)
    expect(text).toContain('正常')
    for (const forbidden of ['首字', '缓存', 'ms', '%', '95', '88']) {
      expect(text).not.toContain(forbidden)
    }
    w.unmount()
  })
})
