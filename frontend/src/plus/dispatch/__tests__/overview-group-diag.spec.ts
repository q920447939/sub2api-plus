// [plus] 调度总览与分组诊断详情页组件测试：8 列诊断矩阵、隐藏闲置、Top-5 待办、6 大指标、账号明细置顶、24h 趋势、Ops 深链、双视图用户归因与自动刷新
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zhPlus from '@/i18n/locales/zh/plus'
import type { GroupDetail, Overview } from '../api'

const {
  overviewMock,
  overviewGroupMock,
  detectHealthMock,
  allocHistoryMock,
  restoreMock,
  actionMock,
  routerPushMock,
  routerReplaceMock,
  mockRoute
} = vi.hoisted(() => ({
  overviewMock: vi.fn(),
  overviewGroupMock: vi.fn(),
  detectHealthMock: vi.fn(),
  allocHistoryMock: vi.fn(),
  restoreMock: vi.fn(),
  actionMock: vi.fn(),
  routerPushMock: vi.fn(),
  routerReplaceMock: vi.fn(),
  mockRoute: {
    params: { id: '1' } as Record<string, string>,
    query: {} as Record<string, string>
  }
}))

vi.mock('../api', () => ({
  dispatchApi: {
    overview: overviewMock,
    overviewGroup: overviewGroupMock,
    detectHealth: detectHealthMock,
    allocHistory: allocHistoryMock,
    restore: restoreMock,
    incidentAction: actionMock,
    incident: vi.fn().mockResolvedValue({ events: [] }),
    config: vi.fn().mockResolvedValue({ config: { apply: true, runtime: { enabled: true } }, version: 1 }),
    saveConfig: vi.fn()
  }
}))

vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return {
    ...actual,
    useRoute: () => mockRoute,
    useRouter: () => ({ push: routerPushMock, replace: routerReplaceMock })
  }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn() })
}))

import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import OverviewView from '../views/OverviewView.vue'
import GroupView from '../views/GroupView.vue'
import LaneTable from '../shared/LaneTable.vue'

function createTestI18n() {
  return createI18n({
    legacy: false,
    locale: 'zh',
    messages: { zh: zhPlus }
  })
}

const commonStubs = {
  AppLayout: { template: '<div><slot /></div>' },
  Icon: { props: ['name', 'size'], template: '<span />' },
  RouterLink: {
    props: ['to'],
    template: '<a :data-to="typeof to === \'string\' ? to : JSON.stringify(to)"><slot /></a>'
  },
  MasterSwitch: { template: '<div data-testid="stub-master-switch" />' },
  ApplyOff: { template: '<div data-testid="stub-apply-off" />' },
  DetectHealthCard: { template: '<div data-testid="stub-detect-health" />' },
  LineChart: { template: '<div data-testid="stub-line-chart" />' },
  WeightDialog: {
    props: ['target'],
    emits: ['close', 'saved'],
    template: '<div v-if="target" data-testid="stub-weight-dialog">{{ target.accountId }}:{{ target.groupId }}:{{ target.model || "" }}</div>'
  },
  ExplainDialog: {
    props: ['target'],
    emits: ['close'],
    template: '<div v-if="target" data-testid="stub-explain-dialog">{{ target.groupId }}:{{ target.model }}</div>'
  },
  ProbeDialog: {
    props: ['target'],
    emits: ['close', 'changed'],
    template: '<div v-if="target" data-testid="stub-probe-dialog">{{ target.accountId }}:{{ target.itemId }}</div>'
  }
}

function makeOverview(patch: Partial<Overview> = {}): Overview {
  return {
    apply: true,
    as_of: '2026-12-11T15:00:00Z',
    window_sec: 900,
    platforms: [
      {
        platform: 'anthropic',
        accounts: 8,
        ok: 1200,
        fail: 14,
        states: { normal: 6, paused: 1, zero: 1 },
        groups_count: 2,
        bad_groups: 1,
        warn_groups: 1
      },
      {
        platform: 'composite',
        accounts: 0,
        ok: 300,
        fail: 2,
        states: {},
        groups_count: 1,
        bad_groups: 0,
        warn_groups: 1
      }
    ],
    groups: [
      {
        id: 1,
        name: 'Claude 零流量异常池',
        platform: 'anthropic',
        strategy: 'balanced',
        serving: 0,
        accounts: 2,
        zero_accounts: 0,
        blocked_accounts: 2,
        dead_lanes: 1,
        dead_models: ['claude-opus-4-6'],
        fallback_lanes: 0,
        guarded: 1,
        guarded_accounts: [{ account_id: 7, models: ['claude-opus-4-6'], paused: true }],
        concurrency: 0,
        users: 0,
        keys: 3,
        ok: 0,
        fail: 0,
        requests: 0,
        errors: 0,
        limited: 0,
        no_account_503: 0,
        client_total: 0,
        client_fail: 0,
        client_fail_rate: 0,
        ttft_ms: null,
        ttft_samples: 0,
        ttft_alert: false,
        tps: null,
        tps_samples: 0,
        tps_alert: false,
        cache_rate: null,
        cache_read: 0,
        cache_total: 0,
        cache_delta: null,
        cache_alert: false,
        top_models: [],
        level: 'bad',
        verdict: '无可用账号',
        summary: '当前分组没有可用账号',
        reasons: []
      },
      {
        id: 2,
        name: 'Claude 标准池',
        platform: 'anthropic',
        strategy: 'quality',
        serving: 6,
        accounts: 8,
        zero_accounts: 1,
        blocked_accounts: 1,
        dead_lanes: 0,
        fallback_lanes: 0,
        guarded: 0,
        guarded_accounts: [],
        concurrency: 18,
        users: 12,
        keys: 15,
        ok: 1200,
        fail: 14,
        requests: 1200,
        errors: 6,
        limited: 8,
        no_account_503: 0,
        client_total: 1214,
        client_fail: 14,
        client_fail_rate: 1.2,
        ttft_ms: 2900,
        ttft_samples: 1150,
        ttft_alert: true,
        ttft_alert_model: 'claude-sonnet-4-6',
        ttft_alert_text: 'claude-sonnet-4-6 慢至 2.9s',
        tps: 42.5,
        tps_samples: 980,
        tps_alert: false,
        cache_rate: 62.4,
        cache_read: 624000,
        cache_total: 1000000,
        cache_delta: -14.2,
        cache_alert: true,
        cache_alert_model: 'claude-sonnet-4-6',
        cache_alert_text: 'claude-sonnet-4-6 跌至 62.4%（平时 76.6%）',
        top_models: [
          { model: 'claude-sonnet-4-6', requests: 900, share: 74.1, ttft_ms: 2900, tps: 42.5, cache_rate: 62.4 },
          { model: 'claude-opus-4-6', requests: 314, share: 25.9, ttft_ms: 4100, tps: 35.0, cache_rate: 51.0 }
        ],
        level: 'warn',
        verdict: '缓存率下降',
        summary: 'claude-sonnet-4-6 跌至 62.4%（平时 76.6%）',
        reasons: []
      },
      {
        id: 3,
        name: '混合推理组',
        platform: 'composite',
        strategy: 'balanced',
        serving: 4,
        accounts: 4,
        zero_accounts: 0,
        blocked_accounts: 0,
        dead_lanes: 0,
        fallback_lanes: 0,
        guarded: 0,
        guarded_accounts: [],
        concurrency: 6,
        users: 3,
        keys: 5,
        ok: 300,
        fail: 2,
        requests: 300,
        errors: 2,
        limited: 0,
        no_account_503: 0,
        client_total: 302,
        client_fail: 2,
        client_fail_rate: 0.7,
        ttft_ms: 1400,
        ttft_samples: 280,
        ttft_alert: false,
        tps: 48.0,
        tps_samples: 220,
        tps_alert: false,
        cache_rate: 70.0,
        cache_read: 350000,
        cache_total: 500000,
        cache_delta: 0.5,
        cache_alert: false,
        top_models: [],
        level: 'warn',
        verdict: '关注',
        summary: '测试复合分组',
        reasons: []
      }
    ],
    guarded: [],
    incidents: [],
    names: { accounts: { '7': 'opus-07' }, groups: { '1': 'Claude 零流量异常池', '2': 'Claude 标准池' } },
    ...patch
  }
}

function makeGroupDetail(patch: Partial<GroupDetail> = {}): GroupDetail {
  return {
    apply: true,
    as_of: '2026-12-11T15:00:00Z',
    window_sec: 900,
    group: {
      id: 1,
      name: 'Claude 标准池',
      platform: 'anthropic',
      strategy: 'balanced',
      serving: 6,
      accounts: 8,
      zero_accounts: 1,
      blocked_accounts: 1,
      dead_lanes: 0,
      fallback_lanes: 0,
      guarded: 1,
      guarded_accounts: [],
      concurrency: 18,
      users: 12,
      keys: 15,
      ok: 1200,
      fail: 14,
      requests: 1200,
      errors: 6,
      limited: 8,
      no_account_503: 0,
      client_total: 1214,
      client_fail: 14,
      client_fail_rate: 1.2,
      ttft_ms: 2900,
      ttft_samples: 1150,
      ttft_alert: false,
      tps: 42.5,
      tps_samples: 980,
      tps_alert: false,
      cache_rate: 62.4,
      cache_read: 624000,
      cache_total: 1000000,
      cache_delta: -14.2,
      cache_alert: true,
      cache_alert_text: 'claude-sonnet-4-6 跌至 62.4%（平时 76.6%）',
      level: 'warn',
      verdict: '缓存率下降',
      summary: '失败率 1.2%（14/1214）',
      reasons: ['失败率 1.2%（14/1214）', 'claude-sonnet-4-6 跌至 62.4%（平时 76.6%）']
    },
    shared_bad_accounts: [
      {
        account_id: 7,
        account_name: 'opus-07',
        reason: '上游限流 429',
        other_groups: [
          { id: 2, name: 'Claude Max 专线', platform: 'anthropic', fail_rate: 18.4, state: 'failing' }
        ]
      }
    ],
    trend: {
      bucket_sec: 3600,
      from: '2026-12-10T16:00:00Z',
      to: '2026-12-11T16:00:00Z',
      points: [
        {
          t: 1797001200,
          requests: 1000,
          errors: 1,
          limited: 0,
          client_total: 1001,
          client_fail_rate: 0.1,
          ttft_ms: 1500,
          cache_rate: 10.0,
          cache_read: 1000,
          cache_total: 10000,
          tps: 45,
          tps_n: 800
        },
        {
          t: 1797004800,
          requests: 10,
          errors: 1,
          limited: 1,
          client_total: 12,
          client_fail_rate: 16.7,
          ttft_ms: 2800,
          cache_rate: 90.0,
          cache_read: 891000,
          cache_total: 990000,
          tps: 41,
          tps_n: 8
        }
      ]
    },
    failures: [
      { category: 'rate_limit', label: '限流 429', count: 8, share: 57.1 },
      { category: 'upstream_5xx', label: '上游 5xx', count: 6, share: 42.9 }
    ],
    accounts: [],
    lanes: [
      {
        model: 'claude-sonnet-4-6',
        ok: 800,
        fail: 5,
        client_fail_rate: 0.6,
        ttft_ms: 1600,
        tps: 48.0,
        cache_rate: 74.0,
        rows: [],
        idle: [],
        idle_rows: [],
        only_zero: false,
        dead: false,
        failing: 0,
        guarded: 0,
        max_dev: 2.1,
        bad: false
      },
      {
        model: 'claude-haiku-4-5',
        ok: 0,
        fail: 0,
        client_fail_rate: 0,
        ttft_ms: null,
        tps: null,
        cache_rate: null,
        rows: [],
        idle: [],
        idle_rows: [],
        only_zero: false,
        dead: false,
        failing: 0,
        guarded: 0,
        max_dev: 0,
        bad: false
      }
    ],
    account_attributions: [
      {
        account_id: 7,
        name: 'opus-07',
        platform: 'anthropic',
        status: 'active',
        schedulable: true,
        share: 41.2,
        requests: 320,
        attempt_fails: 48,
        attempt_fail_rate: 13.0,
        ttft_ms: 3100,
        tps: 39.5,
        cache_rate: 55.0,
        top_model: 'claude-opus-4-6',
        top_reason: '限流',
        block_reason: 'guard_paused',
        concurrency: 6,
        max_concurrency: 10,
        waiting: 1,
        probe_item_id: 5,
        cross_group: {
          total_groups: 3,
          failing_groups: 2,
          other_group_names: ['Claude Max 专线']
        }
      },
      {
        account_id: 8,
        name: 'sonnet-08',
        platform: 'anthropic',
        status: 'active',
        schedulable: true,
        share: 58.8,
        requests: 500,
        attempt_fails: 2,
        attempt_fail_rate: 0.4,
        ttft_ms: 1400,
        tps: 47.0,
        cache_rate: 76.0,
        top_model: 'claude-sonnet-4-6',
        concurrency: 2,
        max_concurrency: 9999,
        waiting: 0,
        probe_item_id: 0
      }
    ],
    realtime_users: [
      {
        user_id: 1024,
        email: 'ops@example.com',
        username: 'ops',
        keys: 2,
        concurrency: 8,
        max: 8,
        waiting: 2,
        load_rate: 100.0
      }
    ],
    window_users: [
      {
        user_id: 1024,
        email: 'ops@example.com',
        username: 'ops',
        requests: 420,
        errors: 2,
        error_rate: 0.5,
        total_tokens: 1850000,
        cost_usd: 12.5
      },
      {
        user_id: 2048,
        email: 'err@example.com',
        username: 'err-user',
        requests: 100,
        errors: 40,
        error_rate: 28.6,
        total_tokens: 300000,
        cost_usd: 1.2
      }
    ],
    manual: [],
    strategy: 'balanced',
    strategy_inherited: true,
    names: { accounts: { '7': 'opus-07', '8': 'sonnet-08' }, groups: { '1': 'Claude 标准池' } },
    ...patch
  }
}

describe('OverviewView · 调度总览诊断升级', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    localStorage.clear()
    mockRoute.params = {}
    mockRoute.query = {}
    overviewMock.mockReset()
    detectHealthMock.mockReset().mockResolvedValue(null)
    actionMock.mockReset().mockResolvedValue(undefined)
    routerPushMock.mockReset()
    routerReplaceMock.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('渲染 composite 平台卡片、红黄角标与 8 列诊断矩阵（含 0 流量异常分组、无伪指标、hover 明细与矩阵置顶）', async () => {
    overviewMock.mockResolvedValue(makeOverview())
    const w = mount(OverviewView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()

    expect(overviewMock).toHaveBeenCalledWith(900)
    // composite 卡片可见
    const compCard = w.find('[data-testid="dispatch-platform-composite"]')
    expect(compCard.exists()).toBe(true)
    expect(compCard.text()).toContain('混合路由')

    // 红黄角标
    const anthCard = w.find('[data-testid="dispatch-platform-anthropic"]')
    expect(anthCard.find('[data-testid="dispatch-platform-bad"]').text()).toContain('需处理 1')
    expect(anthCard.find('[data-testid="dispatch-platform-warn"]').text()).toContain('关注 1')

    // 8 列诊断矩阵（无伪指标：自动重试成功 / 并发容量）且表头全含 whitespace-nowrap
    const matrix = w.find('[data-testid="dispatch-diag-matrix"]')
    const headers = matrix.findAll('thead th')
    expect(headers).toHaveLength(8)
    for (const th of headers) {
      expect(th.classes()).toContain('whitespace-nowrap')
    }
    expect(matrix.text()).not.toContain('自动重试成功')
    expect(matrix.text()).not.toContain('当前并发')

    // 当前为空也要能查历史。
    expect(w.find('[data-testid="dispatch-incidents"]').exists()).toBe(true)
    expect(w.text()).toContain('历史')
    expect(w.text()).not.toContain('没有待处理事项')

    expect(w.findAll('[data-testid="dispatch-group-row"]')).toHaveLength(3)
    await anthCard.trigger('click')
    expect(w.get('[data-testid="incident-platform"]').text()).toContain('Claude')
    const rows = w.findAll('[data-testid="dispatch-group-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Claude 零流量异常池')
    expect(rows[0].text()).toContain('无可用账号')
    expect(rows[0].text()).toContain('—')
    expect(rows[1].text()).toContain('1,214')
    expect(rows[1].text()).toContain('实时并发 18 · 12 活跃用户')
    expect(rows[1].text()).toContain('1.2%')
    expect(rows[1].text()).toContain('2.9s')
    expect(rows[1].text()).toContain('42.5 tok/s')
    expect(rows[1].text()).toContain('62.4%')
    expect(rows[1].text()).toContain('6 / 8')
    expect(rows[1].text()).toContain('1 个停分/受限 · 1 个零权重')

    // TTFT / TPS / 缓存率 hover tooltip 含前 3 模型明细
    const row1Cells = rows[1].findAll('td')
    expect(row1Cells[3].attributes('title')).toContain('claude-sonnet-4-6 (74.1%)')
    expect(row1Cells[4].attributes('title')).toContain('42.5 tok/s')
    expect(row1Cells[5].attributes('title')).toContain('62.4%')
  })

  it('支持隐藏无流量闲置分组切换与全部隐藏时的专属空状态，以及 Top-5 待办折叠与 null groups 容错', async () => {
    const idleOnlyOverview = makeOverview({
      groups: [
        {
          id: 10,
          name: '完全闲置组',
          platform: 'anthropic',
          serving: 2,
          accounts: 2,
          zero_accounts: 0,
          guarded: 0,
          guarded_accounts: [],
          keys: 0,
          users: 0,
          ok: 0,
          fail: 0,
          client_total: 0,
          dead_lanes: 0,
          level: 'idle',
          verdict: '样本少',
          summary: '当前时间段请求不足 20 次'
        }
      ],
      incidents: Array.from({ length: 6 }, (_, i) => ({
        id: i + 10, version: 3, status: 'open' as const, type_code: 'BALANCE_LOW' as const, priority: 'P1' as const,
        platform: 'anthropic', scope_type: 'site', scope_key: 'site-' + i, result: 'abnormal' as const,
        first_at: '2026-12-01T00:00:00Z', last_abnormal_at: '2026-12-01T00:00:00Z', observed_at: '2026-12-01T00:00:00Z',
        evidence: {}, members: []
      })),
      guarded: [
        { account_id: 7, platform: 'anthropic', models: ['claude-opus-4-6'], paused: true, groups: 2 }
      ]
    })
    overviewMock.mockResolvedValue(idleOnlyOverview)

    const w = mount(OverviewView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()

    // 默认隐藏闲置分组，显示专属空状态 (colspan=8)
    expect(w.findAll('[data-testid="dispatch-group-row"]')).toHaveLength(0)
    const hiddenEmpty = w.find('[data-testid="dispatch-hidden-idle-empty"]')
    expect(hiddenEmpty.exists()).toBe(true)
    expect(hiddenEmpty.text()).toContain('已隐藏 1 个无流量闲置分组')
    expect(hiddenEmpty.find('td').attributes('colspan')).toBe('8')

    // 点击「显示全部」恢复显示，验证可用账号副标题（全部正常承接，不含旧版「个未启用」）
    await w.find('[data-testid="dispatch-show-all-groups"]').trigger('click')
    expect(w.findAll('[data-testid="dispatch-group-row"]')).toHaveLength(1)
    const rowText = w.find('[data-testid="dispatch-group-row"]').text()
    expect(rowText).toContain('全部正常承接')
    expect(rowText).not.toContain('全部可用')
    expect(rowText).not.toContain('个未启用')

    // 待处理事项位于平台卡片下方、8 列分组矩阵上方
    const html = w.html()
    expect(html.indexOf('待处理事项')).toBeGreaterThan(-1)
    expect(html.indexOf('待处理事项')).toBeLessThan(html.indexOf('dispatch-diag-matrix'))

    expect(w.findAll('[data-testid="incident"]')).toHaveLength(5)
    await w.find('[data-testid="incident"] button').trigger('click')
    await flushPromises()
    await w.find('[data-testid="incident-snooze"]').trigger('click')
    await flushPromises()
    expect(actionMock).not.toHaveBeenCalled()
    w.getComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()
    expect(actionMock).toHaveBeenCalledWith(10, 3, 'snooze', undefined)
    expect(overviewMock).toHaveBeenCalledTimes(2)
    const expand = w.findAll('button').find(b => b.text() === '展开全部 (6)')!
    await expand.trigger('click')
    expect(w.findAll('[data-testid="incident"]')).toHaveLength(6)

    // 故障保护默认折叠，点击展开可见
    expect(w.find('[data-testid="dispatch-guarded"]').exists()).toBe(false)
    await w.find('[data-testid="dispatch-guarded-toggle"]').trigger('click')
    expect(w.find('[data-testid="dispatch-guarded"]').exists()).toBe(true)
  })

  it('支持 15m/1h/24h 窗口切换并携带 ?window= 跳转分组详情，30s 自动刷新生效', async () => {
    overviewMock.mockResolvedValue(makeOverview())
    const w = mount(OverviewView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()
    expect(overviewMock).toHaveBeenCalledTimes(1)

    await w.find('[data-testid="dispatch-window-3600"]').trigger('click')
    await flushPromises()
    expect(overviewMock).toHaveBeenLastCalledWith(3600)
    expect(routerReplaceMock).toHaveBeenCalledWith(expect.objectContaining({ query: expect.objectContaining({ window: '3600' }) }))

    await w.findAll('[data-testid="dispatch-group-row"]')[0].trigger('click')
    expect(routerPushMock).toHaveBeenCalledWith({
      path: '/admin/dispatch/group/1',
      query: { window: '3600' }
    })

    // 验证 30s 自动刷新触发再次加载
    await vi.advanceTimersByTimeAsync(30000)
    await flushPromises()
    expect(overviewMock).toHaveBeenCalledTimes(3)
  })

  it('无在岗账号时可用账号副标题显示「无在岗账号」，且不再渲染「个未启用」', async () => {
    overviewMock.mockResolvedValue(
      makeOverview({
        groups: [
          {
            ...makeOverview().groups[0],
            serving: 0,
            accounts: 0,
            zero_accounts: 0,
            blocked_accounts: 0,
            dead_lanes: 0,
            keys: 1,
            users: 1
          }
        ]
      })
    )
    const w = mount(OverviewView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()
    const row = w.find('[data-testid="dispatch-group-row"]')
    expect(row.text()).toContain('0 / 0')
    expect(row.text()).toContain('无在岗账号')
    expect(row.text()).not.toContain('个未启用')
  })

  it('接口报错时通过 extractApiErrorMessage 展示错误信息', async () => {
    overviewMock.mockRejectedValue({ message: '数据库查询超时' })
    const w = mount(OverviewView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()
    expect(w.find('[data-testid="dispatch-error"]').text()).toContain('数据库查询超时')
  })
})

describe('GroupView · 分组诊断详情页', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    localStorage.clear()
    mockRoute.params = { id: '1' }
    mockRoute.query = { window: '900' }
    overviewGroupMock.mockReset()
    allocHistoryMock.mockReset().mockResolvedValue({ group_id: 1, model: 'claude-sonnet-4-6', hours: 24, as_of: '', points: [], names: { accounts: {}, groups: {} } })
    restoreMock.mockReset()
    routerPushMock.mockReset()
    routerReplaceMock.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('渲染 6 大核心 KPI（无 P90 / 伪指标）、账号明细与失败构成置顶、Summary/Reasons 去重、24h 趋势与不限并发', async () => {
    overviewGroupMock.mockResolvedValue(makeGroupDetail())
    const w = mount(GroupView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()

    expect(overviewGroupMock).toHaveBeenCalledWith(1, 900)
    expect(w.find('[data-testid="dispatch-group-verdict"]').text()).toContain('缓存率下降')
    expect(w.find('[data-testid="dispatch-shared-bad-banner"]').text()).toContain('opus-07')
    expect(w.find('[data-testid="dispatch-shared-bad-banner"]').text()).toContain('Claude Max 专线')

    // Summary 与 Reasons 去重，且页面不含自动重试成功 / P90
    expect(w.find('[data-testid="dispatch-group-summary"]').text()).toBe('失败率 1.2%（14/1214）')
    const fullText = w.text()
    expect(fullText).not.toContain('自动重试成功')
    expect(fullText).not.toContain('P90')
    expect(w.html()).toContain('claude-sonnet-4-6 跌至 62.4%（平时 76.6%）')
    // 重复的「失败率 1.2%（14/1214）」只出现 1 次（在 summary 中，不重复出现在 reason tag 中）
    expect(fullText.match(/失败率 1\.2%（14\/1214）/g)).toHaveLength(1)

    // 6 张核心 KPI 卡
    expect(w.find('[data-testid="dispatch-kpi-requests"]').text()).toContain('1,214')
    expect(w.find('[data-testid="dispatch-kpi-fail-rate"]').text()).toContain('1.2%')
    expect(w.find('[data-testid="dispatch-kpi-ttft"]').text()).toContain('2.9s')
    expect(w.find('[data-testid="dispatch-kpi-tps"]').text()).toContain('42.5 tok/s')
    const cacheCard = w.find('[data-testid="dispatch-kpi-cache"]')
    expect(cacheCard.text()).toContain('62.4%')
    expect(cacheCard.text()).not.toContain('↓ 14.2pt')
    expect(cacheCard.text()).not.toMatch(/[↑↓]\s*\d+\.\d+pt/)
    const cacheAlertEl = cacheCard.find('[title="claude-sonnet-4-6 跌至 62.4%（平时 76.6%）"]')
    expect(cacheAlertEl.exists()).toBe(true)
    expect(cacheAlertEl.classes()).toContain('break-words')
    expect(cacheAlertEl.classes()).toContain('line-clamp-2')
    expect(w.find('[data-testid="dispatch-kpi-serving"]').text()).toContain('6 / 8')
    expect(w.find('[data-testid="dispatch-kpi-rescue-rate"]').exists()).toBe(false)
    expect(w.find('[data-testid="dispatch-kpi-concurrency"]').exists()).toBe(false)

    // 账号明细与失败构成均位于 24h 趋势图上方
    const html = w.html()
    expect(html.indexOf('dispatch-account-attribution')).toBeLessThan(html.indexOf('dispatch-trend-panel'))
    expect(html.indexOf('dispatch-failure-comp')).toBeLessThan(html.indexOf('dispatch-trend-panel'))

    // 账号归因行使用中文平台名而不暴露英文原始 a.status，共享坏账号使用 blockReasonLabel 翻译 reason
    const attrRows = w.findAll('[data-testid="dispatch-attr-row"]')
    expect(attrRows[0].text()).not.toContain('active')
    expect(attrRows[1].text()).not.toContain('active')
    expect(attrRows[0].text()).toContain('故障保护暂停')
    expect(attrRows[1].text()).toContain('2（不限）')
    expect(attrRows[1].text()).not.toContain('9,999')

    // 0 请求模型线路显示 失败率 —
    const laneHeads = w.findAll('[data-testid="dispatch-lane-head"]')
    expect(laneHeads[1].text()).toContain('失败率 —')

    // 24h 趋势图 3 张 + Token 加权缓存均率 (892,000 / 1,000,000 = 89.2%，而非请求数加权 50%)
    expect(w.findAll('[data-testid="dispatch-trend-chart"]')).toHaveLength(3)
    expect(w.find('[data-testid="dispatch-trend-cache-avg"]').text()).toContain('89.2%')

    // 失败构成色条
    expect(w.findAll('[data-testid="dispatch-failure-slice"]')).toHaveLength(2)
  })

  it('账号归因支持调权、检测（<=0 禁用）、跳 /admin/ops（composite 省略 platform）及弹层打开时暂停自动刷新', async () => {
    overviewGroupMock.mockResolvedValue(makeGroupDetail())
    const w = mount(GroupView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()
    expect(overviewGroupMock).toHaveBeenCalledTimes(1)

    const rows = w.findAll('[data-testid="dispatch-attr-row"]')
    expect(rows).toHaveLength(2)
    // probe_item_id <= 0 禁用
    expect(rows[0].find('[data-testid="dispatch-attr-probe"]').attributes('disabled')).toBeUndefined()
    expect(rows[1].find('[data-testid="dispatch-attr-probe"]').attributes('disabled')).toBeDefined()

    // Ops 跳转链接包含 platform/group_id/account_id/tr/open_error_details/error_type
    const opsTo = JSON.parse(rows[0].find('[data-testid="dispatch-attr-ops"]').attributes('data-to')!)
    expect(opsTo).toEqual({
      path: '/admin/ops',
      query: {
        platform: 'anthropic',
        group_id: '1',
        account_id: '7',
        tr: '30m',
        open_error_details: '1',
        error_type: 'upstream'
      }
    })

    // 打开 ProbeDialog -> 暂停自动刷新
    await rows[0].find('[data-testid="dispatch-attr-probe"]').trigger('click')
    expect(w.find('[data-testid="stub-probe-dialog"]').text()).toBe('7:5')
    await vi.advanceTimersByTimeAsync(35000)
    await flushPromises()
    expect(overviewGroupMock).toHaveBeenCalledTimes(1)

    // 测试 composite 分组跳转 Ops 时省略 platform
    overviewGroupMock.mockResolvedValue(
      makeGroupDetail({
        group: { ...makeGroupDetail().group, id: 9, platform: 'composite', name: '混合池' }
      })
    )
    await w.find('[data-testid="dispatch-window-86400"]').trigger('click')
    await flushPromises()
    const compOpsTo = JSON.parse(w.findAll('[data-testid="dispatch-attr-ops"]')[0].attributes('data-to')!)
    expect(compOpsTo.query).toEqual({
      group_id: '9',
      account_id: '7',
      tr: '24h',
      open_error_details: '1',
      error_type: 'upstream'
    })
    expect('platform' in compOpsTo.query).toBe(false)
  })

  it('支持线路 ExplainDialog、用户明细默认 window 标签（waiting>0 自动切 realtime）与窗口用户跳 /admin/ops', async () => {
    // 账号归因行 shared_bad_accounts 枚举原因走 blockReasonLabel 翻译
    overviewGroupMock.mockResolvedValueOnce(
      makeGroupDetail({
        shared_bad_accounts: [
          {
            account_id: 7,
            account_name: 'opus-07',
            reason: 'guard_paused',
            other_groups: [{ id: 2, name: 'Claude Max 专线', platform: 'anthropic', fail_rate: 18.4, state: 'failing' }]
          },
          {
            account_id: 8,
            account_name: 'sonnet-08',
            reason: 'gate_balance_fallback',
            other_groups: [{ id: 3, name: '备用池', platform: 'anthropic', fail_rate: 5.0, state: 'warn' }]
          }
        ]
      })
    )
    const wBanner = mount(GroupView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()
    const bannerText = wBanner.find('[data-testid="dispatch-shared-bad-banner"]').text()
    expect(bannerText).toContain('故障保护暂停')
    expect(bannerText).toContain('余额不足降权')
    expect(bannerText).not.toContain('guard_paused')
    expect(bannerText).not.toContain('gate_balance_fallback')

    // 1. 当 realtime_users 无排队时，默认选中 window（窗口请求与报错）并带 user_id 跳 /admin/ops
    overviewGroupMock.mockResolvedValue(
      makeGroupDetail({
        realtime_users: [
          { user_id: 1024, email: 'ops@example.com', username: 'ops', keys: 2, concurrency: 3, max: 8, waiting: 0, load_rate: 37.5 }
        ]
      })
    )
    const wNoWait = mount(GroupView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()
    expect(wNoWait.find('[data-testid="dispatch-user-tab-window"]').text()).toBe('窗口请求与报错')
    let winRows = wNoWait.findAll('[data-testid="dispatch-window-user-row"]')
    expect(winRows).toHaveLength(2)
    expect(winRows[0].text()).toContain('ops')

    const userOpsTo = JSON.parse(winRows[0].find('[data-testid="dispatch-user-ops"]').attributes('data-to')!)
    expect(userOpsTo).toEqual({
      path: '/admin/ops',
      query: {
        platform: 'anthropic',
        group_id: '1',
        user_id: '1024',
        tr: '30m',
        open_error_details: '1',
        error_type: 'request'
      }
    })

    // 2. 当 realtime_users 存在 waiting > 0 时，首次进入自动切到 realtime
    overviewGroupMock.mockResolvedValue(makeGroupDetail())
    const w = mount(GroupView, {
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })
    await flushPromises()

    // 线路 ExplainDialog
    await w.find('[data-testid="dispatch-lane-why-claude-sonnet-4-6"]').trigger('click')
    expect(w.find('[data-testid="stub-explain-dialog"]').text()).toBe('1:claude-sonnet-4-6')

    // 实时用户视图（因为 waiting: 2 > 0 自动选中）
    expect(w.findAll('[data-testid="dispatch-realtime-user-row"]')).toHaveLength(1)
    expect(w.find('[data-testid="dispatch-user-attribution"]').text()).toContain('ops@example.com')

    // 切换到窗口用户视图，默认按消费降序，切到按报错排序后 err-user 排第一
    await w.find('[data-testid="dispatch-user-tab-window"]').trigger('click')
    winRows = w.findAll('[data-testid="dispatch-window-user-row"]')
    expect(winRows).toHaveLength(2)
    expect(winRows[0].text()).toContain('ops')

    await w.find('[data-testid="dispatch-user-sort-errors"]').trigger('click')
    winRows = w.findAll('[data-testid="dispatch-window-user-row"]')
    expect(winRows[0].text()).toContain('err-user')

    // 错误提示
    overviewGroupMock.mockRejectedValue({ message: '分组数据拉取失败' })
    await w.find('[data-testid="dispatch-window-3600"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="dispatch-error"]').text()).toContain('分组数据拉取失败')
  })

  it('LaneTable 在 lane.no_recent 为 true 时优先于 r.recent 显示实际份额与份额偏差为 —', () => {
    const w = mount(LaneTable, {
      props: {
        lane: {
          model: 'claude-sonnet-4-6',
          ok: 0,
          fail: 0,
          only_zero: false,
          dead: false,
          failing: 0,
          guarded: 0,
          max_dev: 0,
          bad: false,
          no_recent: true,
          idle: [],
          idle_rows: [],
          rows: [
            {
              account_id: 7,
              weight: 1,
              base_source: 'auto',
              state: 'normal',
              recent: true,
              base_pct: 50,
              target: 50,
              actual: 45,
              actual_24h: 48,
              dev: -15,
              ok: 100,
              fail: 2
            }
          ]
        },
        names: { accounts: { '7': 'opus-07' }, groups: {} }
      },
      global: { plugins: [createTestI18n()], stubs: commonStubs }
    })

    const tds = w.findAll('tbody tr:first-child td')
    // 实际份额列（index 4）：进度条宽度 0%、文本为 —
    const bar = tds[4].find('i')
    expect(bar.attributes('style')).toContain('width: 0%')
    expect(tds[4].text()).toContain('—')
    expect(tds[4].text()).not.toContain('45%')
    // 份额偏差列（index 5）：文本为 — 且为 text-gray-400，不显示「刚调整」或偏差数值
    expect(tds[5].text()).toBe('—')
    expect(tds[5].classes()).toContain('text-gray-400')
    expect(tds[5].text()).not.toContain('刚调整')
    expect(tds[5].text()).not.toContain('15')
  })
})
