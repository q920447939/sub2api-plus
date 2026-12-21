// [plus] AuditView UI 修复：.table-wrapper、sticky thead、w-28 Tag 类型列、before/after 展开与安全账号跳转链接测试
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { AuditEntry } from '../api'

const { auditMock } = vi.hoisted(() => ({
  auditMock: vi.fn()
}))

vi.mock('../api', () => ({
  dispatchApi: {
    audit: auditMock
  }
}))

vi.mock('@/utils/apiError', () => ({
  extractApiErrorMessage: (e: unknown) => String(e)
}))

import AuditView from '../views/AuditView.vue'

const stubs = {
  AppLayout: { template: '<div><slot /></div>' },
  TablePageLayout: {
    template: '<div><slot name="filters" /><div class="table-scroll-container"><slot name="table" /></div><slot name="pagination" /></div>'
  },
  Pagination: true,
  Icon: { props: ['name', 'size'], template: '<span />' },
  RouterLink: {
    props: ['to'],
    template: '<a :href="typeof to === \'string\' ? to : JSON.stringify(to)" :data-to="typeof to === \'string\' ? to : JSON.stringify(to)"><slot /></a>'
  }
}

describe('AuditView', () => {
  beforeEach(() => {
    auditMock.mockReset()
  })

  it('renders .table-wrapper, sticky thead, w-28 Tag column, before/after diff expansion, and safe account jump links', async () => {
    const entries: AuditEntry[] = [
      {
        id: 1,
        operator: 'admin',
        action: 'set_weight',
        target_type: 'weight',
        target_id: '42',
        summary: '账号 #42 权重调整',
        before: { weight: 1 },
        after: { weight: 0.5 },
        created_at: '2026-12-14T02:00:00Z'
      },
      {
        id: 2,
        operator: 'admin',
        action: 'gate_ack',
        target_type: 'config',
        target_id: '77',
        summary: '确认账号 #77 已充值',
        after: { ack_until: '2026-12-15T02:00:00Z' },
        created_at: '2026-12-14T01:30:00Z'
      },
      {
        id: 3,
        operator: 'admin',
        action: 'save_item',
        target_type: 'detect',
        target_id: '5',
        summary: '更新检测项「指纹」',
        before: { aliases: [] },
        after: { aliases: ['a | b'] },
        created_at: '2026-12-14T01:00:00Z'
      },
      {
        id: 4,
        operator: 'admin',
        action: 'save_config',
        target_type: 'config',
        target_id: '12',
        summary: '修改全局配置',
        created_at: '2026-12-14T00:30:00Z'
      }
    ]

    auditMock.mockResolvedValue({
      list: entries,
      total: 4,
      counts: { weight: 1, detect: 1, config: 2 }
    })

    const w = mount(AuditView, { global: { stubs } })
    await flushPromises()

    // .table-wrapper + sticky thead + w-28 whitespace-nowrap
    const wrapperEl = w.find('.table-wrapper')
    expect(wrapperEl.exists()).toBe(true)
    const table = wrapperEl.find('table.table')
    expect(table.exists()).toBe(true)
    const thead = table.find('thead')
    expect(thead.classes()).toContain('sticky')
    expect(thead.classes()).toContain('top-0')

    const kindTh = thead.findAll('th')[2]
    expect(kindTh.classes()).toContain('w-28')
    expect(kindTh.classes()).toContain('whitespace-nowrap')

    // Tag tones & labels for weight/detect/config
    const rows = table.findAll('tbody > tr')
    expect(rows).toHaveLength(4)
    expect(rows[0].text()).toContain('权重')
    expect(rows[2].text()).toContain('检测')
    expect(rows[3].text()).toContain('配置')

    // Safe account jump link guard:
    // Row 0 (weight, id 42) -> link present
    expect(rows[0].find('[data-testid="audit-account-link"]').attributes('data-to')).toBe('/admin/dispatch/account/42')
    // Row 1 (config + gate_ack, id 77) -> link present
    expect(rows[1].find('[data-testid="audit-account-link"]').attributes('data-to')).toBe('/admin/dispatch/account/77')
    // Row 2 (detect, id 5 = Item ID) -> NO account link
    expect(rows[2].find('[data-testid="audit-account-link"]').exists()).toBe(false)
    // Row 3 (config + save_config) -> NO account link and NO expand button (no before/after)
    expect(rows[3].find('[data-testid="audit-account-link"]').exists()).toBe(false)
    expect(rows[3].find('[data-testid="audit-expand-btn"]').exists()).toBe(false)

    // Row expansion renders formatted before/after JSON and collapses on second click
    expect(w.find('[data-testid="audit-detail-row"]').exists()).toBe(false)
    await rows[0].find('[data-testid="audit-expand-btn"]').trigger('click')
    const detailRow = w.find('[data-testid="audit-detail-row"]')
    expect(detailRow.exists()).toBe(true)
    expect(detailRow.text()).toContain('变更前 (before)')
    expect(detailRow.text()).toContain('"weight": 1')
    expect(detailRow.text()).toContain('变更后 (after)')
    expect(detailRow.text()).toContain('"weight": 0.5')

    await rows[0].find('[data-testid="audit-expand-btn"]').trigger('click')
    expect(w.find('[data-testid="audit-detail-row"]').exists()).toBe(false)
  })
})
