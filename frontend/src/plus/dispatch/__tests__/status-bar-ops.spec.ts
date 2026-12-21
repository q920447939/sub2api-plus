// [plus] StatusBar 悬浮详情、灰格消歧、5 刻度时间轴、失败格点击与 OpsDashboard custom start_time/end_time 查询同步测试
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import type { Slot } from '../api'
import { slotRangeText } from '../shared/format'
import StatusBar from '../shared/StatusBar.vue'

const {
  mockRoute,
  routerReplaceMock,
  opsAPIMock
} = vi.hoisted(() => ({
  mockRoute: {
    query: {} as Record<string, string>
  },
  routerReplaceMock: vi.fn().mockResolvedValue(undefined),
  opsAPIMock: {
    getMetricThresholds: vi.fn().mockResolvedValue(null),
    getAdvancedSettings: vi.fn().mockResolvedValue({
      display_alert_events: false,
      display_openai_token_stats: false,
      auto_refresh_enabled: false,
      auto_refresh_interval_seconds: 30
    }),
    getDashboardSnapshotV2: vi.fn().mockResolvedValue({
      overview: {},
      throughput_trend: { points: [] },
      error_trend: { points: [] }
    }),
    getThroughputTrend: vi.fn().mockResolvedValue({ points: [] }),
    getLatencyHistogram: vi.fn().mockResolvedValue(null),
    getErrorDistribution: vi.fn().mockResolvedValue(null)
  }
}))

vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return {
    ...actual,
    useRoute: () => mockRoute,
    useRouter: () => ({ replace: routerReplaceMock, push: vi.fn() })
  }
})

vi.mock('@/api/admin/ops', () => ({ default: opsAPIMock, opsAPI: opsAPIMock }))
vi.mock('@/stores', () => ({
  useAdminSettingsStore: () => ({
    opsMonitoringEnabled: true,
    opsQueryModeDefault: 'auto',
    fetch: vi.fn().mockResolvedValue(undefined)
  }),
  useAppStore: () => ({
    showError: vi.fn(),
    showSuccess: vi.fn(),
    showWarning: vi.fn(),
    showInfo: vi.fn()
  })
}))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (k: string) => k })
  }
})

import OpsDashboard from '@/views/admin/ops/OpsDashboard.vue'

function makeSlot(patch: Partial<Slot> = {}): Slot {
  return {
    t: Math.floor(new Date(2026, 11, 14, 2, 0, 0).getTime() / 1000),
    n: 0,
    score: null,
    status: 'unknown',
    ...patch
  }
}

describe('slotRangeText', () => {
  it('formats hour and day slot ranges cleanly', () => {
    const h2 = Math.floor(new Date(2026, 11, 14, 2, 0, 0).getTime() / 1000)
    expect(slotRangeText(h2, 'hour')).toBe('12-14 02:00 – 03:00')

    const h23 = Math.floor(new Date(2026, 11, 14, 23, 0, 0).getTime() / 1000)
    expect(slotRangeText(h23, 'hour')).toBe('12-14 23:00 – 00:00')

    expect(slotRangeText(h2, 'day')).toBe('12-14')
  })
})

describe('StatusBar', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('teleports fixed popover to body with slotRangeText, gray-cell distinction, sample-fail dot, and failure reasons', async () => {
    const baseT = Math.floor(new Date(2026, 11, 14, 2, 0, 0).getTime() / 1000)
    const bars: Slot[] = [
      makeSlot({ t: baseT, n: 0, status: 'unknown' }),
      makeSlot({ t: baseT + 3600, n: 4, failed: 2, status: 'unknown', reasons: ['上游 5xx 2'] }),
      makeSlot({ t: baseT + 7200, n: 30, failed: 3, score: 85, status: 'warn', err_pct: 10, ttft: 1.8, reasons: ['429 限流 2', '超时/断流 1'] })
    ]

    const w = mount(StatusBar, {
      props: { bars, gran: 'hour', marks: [new Date((baseT + 7200) * 1000).toISOString()] }
    })

    // Only the n>0 && status==='unknown' && failed>0 slot renders the red sample-fail dot
    const dots = w.findAll('[data-testid="status-bar-sample-fail-dot"]')
    expect(dots).toHaveLength(1)

    const slotEls = w.findAll('.relative.flex.items-stretch > div')
    expect(slotEls).toHaveLength(3)

    // 1. n === 0 slot
    await slotEls[0].trigger('mouseenter')
    let pop = document.body.querySelector('[data-testid="status-bar-popover"]') as HTMLElement | null
    expect(pop).not.toBeNull()
    expect(w.find('[data-testid="status-bar-popover"]').exists()).toBe(false)
    expect(pop!.className).toContain('fixed')
    expect(pop!.textContent).toContain('12-14 02:00 – 03:00')
    expect(pop!.textContent).toContain('无真实请求（未分配流量或无调用）')

    // 2. n > 0 && status === 'unknown' slot
    await slotEls[1].trigger('mouseenter')
    pop = document.body.querySelector('[data-testid="status-bar-popover"]')
    expect(pop!.textContent).toContain('12-14 03:00 – 04:00')
    expect(pop!.textContent).toContain('样本不足未计分（4 次请求，失败 2 次）')
    expect(pop!.textContent).toContain('异常原因：上游 5xx 2')

    // 3. scored slot with mark & multiple failure reasons
    await slotEls[2].trigger('mouseenter')
    pop = document.body.querySelector('[data-testid="status-bar-popover"]')
    expect(pop!.textContent).toContain('健康分 85')
    expect(pop!.textContent).toContain('30 次请求 · 失败 3 次 · 失败率 10% · 首字 1.8 秒')
    expect(pop!.textContent).toContain('异常原因：429 限流 2 · 超时/断流 1')
    expect(pop!.textContent).toContain('这段时间调整过权重')

    // Mouseleave clears teleported popover
    await slotEls[2].trigger('mouseleave')
    expect(document.body.querySelector('[data-testid="status-bar-popover"]')).toBeNull()

    w.unmount()
  })

  it('renders 5-tick axis when tall + showAxis and omits it otherwise', () => {
    const baseT = Math.floor(new Date(2026, 11, 14, 0, 0, 0).getTime() / 1000)
    const bars = Array.from({ length: 48 }, (_, i) => makeSlot({ t: baseT + i * 3600 }))

    const wWithAxis = mount(StatusBar, { props: { bars, gran: 'hour', tall: true, showAxis: true } })
    const axis = wWithAxis.find('[data-testid="status-bar-axis"]')
    expect(axis.exists()).toBe(true)
    const ticks = axis.findAll('span').map((s) => s.text())
    expect(ticks).toHaveLength(5)
    expect(ticks[0]).toBe('12-14 00:00')
    expect(ticks[4]).toBe('现在')

    const wNoAxis = mount(StatusBar, { props: { bars, gran: 'hour', tall: true, showAxis: false } })
    expect(wNoAxis.find('[data-testid="status-bar-axis"]').exists()).toBe(false)
  })

  it('emits select-slot and stops propagation ONLY when clickable and failed > 0', async () => {
    const baseT = Math.floor(new Date(2026, 11, 14, 5, 0, 0).getTime() / 1000)
    const bars: Slot[] = [
      makeSlot({ t: baseT, n: 10, failed: 0, score: 98, status: 'up' }),
      makeSlot({ t: baseT + 3600, n: 10, failed: 3, score: 65, status: 'warn' })
    ]

    const parentClick = vi.fn()
    const wClickable = mount({
      components: { StatusBar },
      data: () => ({ bars, selected: null as Slot | null }),
      methods: { parentClick, onSelect(s: Slot) { this.selected = s } },
      template: '<div @click="parentClick"><StatusBar :bars="bars" clickable @select-slot="onSelect" /></div>'
    })

    const slots = wClickable.findAll('.relative.flex.items-stretch > div')
    expect(slots[0].classes()).not.toContain('cursor-pointer')
    expect(slots[1].classes()).toContain('cursor-pointer')

    // Zero-failure slot does not emit select-slot and bubbles normally
    await slots[0].trigger('click')
    expect(wClickable.vm.selected).toBeNull()
    expect(parentClick).toHaveBeenCalledTimes(1)

    // Failed slot emits select-slot and stops propagation
    await slots[1].trigger('click')
    expect(wClickable.vm.selected?.t).toBe(baseT + 3600)
    expect(parentClick).toHaveBeenCalledTimes(1)

    // Non-clickable StatusBar never emits select-slot
    const wStatic = mount(StatusBar, { props: { bars, clickable: false } })
    await wStatic.findAll('.relative.flex.items-stretch > div')[1].trigger('click')
    expect(wStatic.emitted('select-slot')).toBeUndefined()
  })
})

describe('OpsDashboard custom start_time / end_time query sync', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.clearAllMocks()
    mockRoute.query = {}
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('hydrates custom start_time/end_time from route.query and clears them when switching to 1h', async () => {
    const startIso = '2026-12-14T02:00:00.000Z'
    const endIso = '2026-12-14T03:00:00.000Z'
    const reactiveRoute = reactive(mockRoute)
    reactiveRoute.query = {
      platform: 'anthropic',
      account_id: '42',
      tr: 'custom',
      start_time: startIso,
      end_time: endIso,
      open_error_details: '1',
      error_type: 'upstream'
    }

    const w = mount(OpsDashboard, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          BaseDialog: true,
          OpsDashboardHeader: {
            props: ['timeRange', 'customStartTime', 'customEndTime'],
            emits: ['update:time-range'],
            template: '<div data-testid="ops-header-stub" :data-tr="timeRange" :data-start="customStartTime" :data-end="customEndTime" />'
          },
          OpsDashboardSkeleton: true,
          OpsConcurrencyCard: true,
          OpsErrorDetailModal: true,
          OpsErrorDistributionChart: true,
          OpsErrorDetailsModal: {
            props: ['show', 'timeRange', 'customStartTime', 'customEndTime', 'accountId', 'errorType'],
            template: '<div data-testid="ops-errors-modal-stub" :data-show="String(show)" :data-tr="timeRange" :data-start="customStartTime" :data-end="customEndTime" :data-account="String(accountId)" :data-type="errorType" />'
          },
          OpsErrorTrendChart: true,
          OpsLatencyChart: true,
          OpsThroughputTrendChart: true,
          OpsSwitchRateTrendChart: true,
          OpsAlertEventsCard: true,
          OpsOpenAITokenStatsCard: true,
          OpsSystemLogTable: true,
          OpsRequestDetailsModal: true,
          OpsSettingsDialog: true,
          OpsAlertRulesCard: true
        }
      }
    })
    await flushPromises()

    expect(opsAPIMock.getDashboardSnapshotV2).toHaveBeenCalledWith(
      expect.objectContaining({
        platform: 'anthropic',
        mode: 'auto',
        start_time: startIso,
        end_time: endIso
      }),
      expect.any(Object)
    )

    const modal = w.get('[data-testid="ops-errors-modal-stub"]')
    expect(modal.attributes('data-show')).toBe('true')
    expect(modal.attributes('data-tr')).toBe('custom')
    expect(modal.attributes('data-start')).toBe(startIso)
    expect(modal.attributes('data-end')).toBe(endIso)
    expect(modal.attributes('data-account')).toBe('42')
    expect(modal.attributes('data-type')).toBe('upstream')

    // Switching timeRange to 1h clears customStartTime/customEndTime and drops start_time/end_time from route query
    w.getComponent('[data-testid="ops-header-stub"]').vm.$emit('update:time-range', '1h')
    await flushPromises()
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()

    expect(modal.attributes('data-tr')).toBe('1h')
    expect(modal.attributes('data-start')).toBeUndefined()
    expect(modal.attributes('data-end')).toBeUndefined()
    expect(routerReplaceMock).toHaveBeenCalled()
    const lastQuery = routerReplaceMock.mock.calls.at(-1)![0].query
    expect(lastQuery.tr).toBeUndefined()
    expect(lastQuery.start_time).toBeUndefined()
    expect(lastQuery.end_time).toBeUndefined()

    w.unmount()
  })
})
