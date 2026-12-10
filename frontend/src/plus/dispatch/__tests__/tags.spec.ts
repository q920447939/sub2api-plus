// [plus] 列表上的闸门标签：明确拦下时亮「已停分配」，人工确认后亮「已确认」
import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import Tags from '../shared/Tags.vue'
import type { GateBrief } from '../api'

const base = { rules: [], probes: [], groups: 0, groupName: () => '' }

function mountTags(gate?: GateBrief) {
  return mount(Tags, { props: { ...base, gate } })
}

describe('Tags · 余额 / Key 闸门', () => {
  it('余额用完且拦下时显示「余额用完 · 已停分配」', () => {
    const w = mountTags({ blocked: true, kind: 'balance', state: 'empty', observed_at: new Date().toISOString() })
    expect(w.text()).toContain('余额用完 · 已停分配')
  })

  it('Key 失效时显示「Key 失效 · 已停分配」', () => {
    const w = mountTags({ blocked: true, kind: 'key', state: 'empty', observed_at: new Date().toISOString() })
    expect(w.text()).toContain('Key 失效 · 已停分配')
  })

  it('人工确认后显示「余额用完 · 已确认」', () => {
    const w = mountTags({ blocked: false, acked: true, kind: 'balance', state: 'empty', observed_at: new Date().toISOString() })
    expect(w.text()).toContain('余额用完 · 已确认')
  })

  it('没有证据时不出闸门标签', () => {
    const w = mountTags(undefined)
    expect(w.find('[data-testid="dispatch-gate-row-tag"]').exists()).toBe(false)
  })
})
