// [plus] 调度诊断视图（R5.3）与账号详情 Ops 错误日志链接（R5.4）组件测试
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zhCommon from '@/i18n/locales/zh/common'
import zhPlus from '@/i18n/locales/zh/plus'
import type { AccountDetail, ExplainView as ExplainViewType, GroupDetail, Overview } from '../api'

const {
  overviewMock,
  overviewGroupMock,
  boardMock,
  explainLaneMock,
  explainAccountMock,
  accountMock,
  configMock,
  timelineMock,
  routerPushMock,
  routerReplaceMock,
  mockRoute
} = vi.hoisted(() => ({
  overviewMock: vi.fn(),
  overviewGroupMock: vi.fn(),
  boardMock: vi.fn(),
  explainLaneMock: vi.fn(),
  explainAccountMock: vi.fn(),
  accountMock: vi.fn(),
  configMock: vi.fn(),
  timelineMock: vi.fn(),
  routerPushMock: vi.fn(),
  routerReplaceMock: vi.fn(),
  mockRoute: {
    params: { id: '42' } as Record<string, string>,
    query: {} as Record<string, string>
  }
}))

vi.mock('../api', () => ({
  dispatchApi: {
    overview: overviewMock,
    overviewGroup: overviewGroupMock,
    board: boardMock,
    explainLane: explainLaneMock,
    explainAccount: explainAccountMock,
    account: accountMock,
    config: configMock,
    timeline: timelineMock,
    silence: vi.fn().mockResolvedValue(null),
    snooze: vi.fn(),
    undo: vi.fn()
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
  useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn(), showWarning: vi.fn(), showInfo: vi.fn() })
}))

import ExplainView from '../views/ExplainView.vue'
import AccountView from '../views/AccountView.vue'

function createTestI18n() {
  return createI18n({
    legacy: false,
    locale: 'zh',
    messages: { zh: { ...zhCommon, ...zhPlus } }
  })
}

const commonStubs = {
  AppLayout: { template: '<div><slot /></div>' },
  Icon: { props: ['name', 'size'], template: '<span />' },
  Teleport: true,
  RouterLink: {
    props: ['to'],
    template: '<a :data-to="typeof to === \'string\' ? to : JSON.stringify(to)"><slot /></a>'
  },
  ApplyOff: { template: '<div />' },
  StatusBar: { template: '<div />' },
  WeightDialog: { template: '<div />' },
  ExplainDialog: { template: '<div />' },
  ProbeDialog: { template: '<div />' },
  RunDialog: { template: '<div />' },
  ModelPanel: { template: '<div />' },
  SilenceRows: { template: '<div />' },
  RecordCard: { template: '<div />' }
}

function makeOverview(): Overview {
  return {
    apply: true,
    as_of: '2026-12-13T03:00:00Z',
    window_sec: 86400,
    platforms: [],
    groups: [
      {
        id: 10,
        name: 'Claude 主力池',
        platform: 'anthropic',
        serving: 3,
        ok: 500,
        fail: 2,
        zero_accounts: 0,
        guarded: 0,
        guarded_accounts: []
      },
      {
        id: 20,
        name: 'OpenAI 备用池',
        platform: 'openai',
        serving: 2,
        ok: 100,
        fail: 0,
        zero_accounts: 0,
        guarded: 0,
        guarded_accounts: []
      }
    ],
    guarded: [],
    todo: [],
    snoozed: 0,
    names: {
      accounts: {
        '2': 'Zeta-上游',
        '1': 'Alpha-上游'
      },
      groups: {
        '10': 'Claude 主力池',
        '20': 'OpenAI 备用池'
      }
    }
  }
}

function makeGroupDetail(id: number, lanes: string[], attrModels: string[], topModels: string[]): GroupDetail {
  return {
    apply: true,
    as_of: '2026-12-13T03:00:00Z',
    window_sec: 86400,
    group: {
      id,
      name: `Group-${id}`,
      platform: 'anthropic',
      serving: 2,
      ok: 100,
      fail: 0,
      zero_accounts: 0,
      guarded: 0,
      guarded_accounts: [],
      top_models: topModels.map((m) => ({
        model: m,
        requests: 50,
        share: 50,
        ttft_ms: 900,
        tps: 40,
        cache_rate: 50
      }))
    },
    accounts: [],
    lanes: lanes.map((m) => ({
      model: m,
      ok: 80,
      fail: 0,
      rows: [],
      idle: [],
      idle_rows: [],
      only_zero: false,
      dead: false,
      failing: 0,
      guarded: 0,
      max_dev: 0,
      bad: false
    })),
    account_attributions: attrModels.map((m, idx) => ({
      account_id: idx + 1,
      name: `acc-${idx + 1}`,
      platform: 'anthropic',
      status: 'active',
      schedulable: true,
      share: 50,
      requests: 40,
      attempt_fails: 0,
      attempt_fail_rate: 0,
      tps: 35,
      cache_rate: 60,
      top_model: m,
      concurrency: 1,
      max_concurrency: 10,
      waiting: 0,
      probe_item_id: 0
    })),
    manual: [],
    names: { accounts: {}, groups: {} }
  }
}

function makeExplainView(patch: Partial<ExplainViewType> = {}): ExplainViewType {
  return {
    as_of: '2026-12-13T03:00:00Z',
    apply: true,
    lane_dead: false,
    rows: [
      {
        account_id: 1,
        account_name: 'Alpha-上游',
        group_id: 10,
        model: 'claude-sonnet-4-6',
        included: true,
        gate: 'open',
        pct: 60,
        base_pct: 50,
        chain: [],
        steps: []
      }
    ],
    names: { accounts: { '1': 'Alpha-上游' }, groups: { '10': 'Claude 主力池' } },
    ...patch
  }
}

describe('ExplainView (R5.3 selectors)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockRoute.query = {}
    mockRoute.params = { id: '42' }
    overviewMock.mockResolvedValue(makeOverview())
    overviewGroupMock.mockResolvedValue(makeGroupDetail(10, ['claude-sonnet-4-6'], ['claude-opus-4-6'], ['claude-sonnet-4-6', 'claude-haiku-4-5']))
    explainLaneMock.mockResolvedValue(makeExplainView({ group_id: 10, model: 'claude-sonnet-4-6' }))
    explainAccountMock.mockResolvedValue(makeExplainView())
  })

  it('loads groups and accounts from overview(86400) instead of board(), and queries 24h models from overviewGroup', async () => {
    const wrapper = mount(ExplainView, {
      global: {
        plugins: [createTestI18n()],
        stubs: commonStubs
      }
    })
    await flushPromises()

    expect(overviewMock).toHaveBeenCalledWith(86400)
    expect(boardMock).not.toHaveBeenCalled()

    // Open group dropdown and select Claude 主力池 (#10)
    await wrapper.get('[data-testid="dispatch-explain-group"] button.select-trigger').trigger('click')
    const groupOpts = wrapper.findAll('[data-testid="dispatch-explain-group"] [role="option"]')
    expect(groupOpts.map((o) => o.text())).toEqual(['Claude 主力池', 'OpenAI 备用池'])
    await groupOpts[0].trigger('click')
    await flushPromises()

    expect(overviewGroupMock).toHaveBeenCalledWith(10, 86400)

    // Model selector should now appear with deduplicated models from lanes + account_attributions + top_models
    await wrapper.get('[data-testid="dispatch-explain-model"] button.select-trigger').trigger('click')
    const modelOpts = wrapper.findAll('[data-testid="dispatch-explain-model"] [role="option"]')
    expect(modelOpts.map((o) => o.text())).toEqual(['claude-sonnet-4-6', 'claude-opus-4-6', 'claude-haiku-4-5'])

    // Select a model, then clear it — clearing must set '' cleanly and allow loading via creatable or re-selection
    await modelOpts[0].trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="dispatch-explain-load"]').attributes('disabled')).toBeUndefined()

    await wrapper.get('[data-testid="dispatch-explain-model"] .select-clear').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="dispatch-explain-load"]').attributes('disabled')).toBeDefined()

    // Creatable model entry via search input
    await wrapper.get('[data-testid="dispatch-explain-model"] button.select-trigger').trigger('click')
    await wrapper.get('[data-testid="dispatch-explain-model"] input.select-search-input').setValue('claude-custom-x')
    const creatableOpt = wrapper.findAll('[data-testid="dispatch-explain-model"] [role="option"]')[0]
    expect(creatableOpt.text()).toContain('claude-custom-x')
    await creatableOpt.trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="dispatch-explain-load"]').trigger('click')
    await flushPromises()
    expect(explainLaneMock).toHaveBeenCalledWith(10, 'claude-custom-x')
  })

  it('guards against stale overviewGroup responses when switching groups rapidly', async () => {
    let resolveSlow!: (v: GroupDetail) => void
    let resolveFast!: (v: GroupDetail) => void
    overviewGroupMock
      .mockImplementationOnce(() => new Promise<GroupDetail>((r) => { resolveSlow = r }))
      .mockImplementationOnce(() => new Promise<GroupDetail>((r) => { resolveFast = r }))

    const wrapper = mount(ExplainView, {
      global: {
        plugins: [createTestI18n()],
        stubs: commonStubs
      }
    })
    await flushPromises()

    // Pick group 10 first
    await wrapper.get('[data-testid="dispatch-explain-group"] button.select-trigger').trigger('click')
    await wrapper.findAll('[data-testid="dispatch-explain-group"] [role="option"]')[0].trigger('click')
    await flushPromises()

    // Quickly switch to group 20 before group 10 resolves
    await wrapper.get('[data-testid="dispatch-explain-group"] button.select-trigger').trigger('click')
    await wrapper.findAll('[data-testid="dispatch-explain-group"] [role="option"]')[1].trigger('click')
    await flushPromises()

    // Fast group 20 resolves first
    resolveFast(makeGroupDetail(20, ['gpt-5'], [], []))
    await flushPromises()

    // Slow stale group 10 resolves later — must NOT overwrite group 20's models
    resolveSlow(makeGroupDetail(10, ['stale-claude-model'], [], []))
    await flushPromises()

    await wrapper.get('[data-testid="dispatch-explain-model"] button.select-trigger').trigger('click')
    const modelOpts = wrapper.findAll('[data-testid="dispatch-explain-model"] [role="option"]').map((o) => o.text())
    expect(modelOpts).toEqual(['gpt-5'])
  })

  it('renders searchable account selector sorted by name with #id and supports ?account_id= deep-link fallback', async () => {
    mockRoute.query = { account_id: '999' }

    const wrapper = mount(ExplainView, {
      global: {
        plugins: [createTestI18n()],
        stubs: commonStubs
      }
    })
    await flushPromises()

    // Deep-link auto-loads account 999
    expect(explainAccountMock).toHaveBeenCalledWith(999, '')

    // Account selector has fallback #999 plus sorted accounts (Alpha-上游 #1, Zeta-上游 #2)
    await wrapper.get('[data-testid="dispatch-explain-account"] button.select-trigger').trigger('click')
    const accOpts = wrapper.findAll('[data-testid="dispatch-explain-account"] [role="option"]').map((o) => o.text())
    expect(accOpts).toEqual(['#999', 'Alpha-上游#1', 'Zeta-上游#2'])

    // Search by ID or name
    await wrapper.get('[data-testid="dispatch-explain-account"] input.select-search-input').setValue('#2')
    const filtered = wrapper.findAll('[data-testid="dispatch-explain-account"] [role="option"]')
    expect(filtered).toHaveLength(1)
    expect(filtered[0].text()).toContain('Zeta-上游')

    await filtered[0].trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="dispatch-explain-load"]').trigger('click')
    await flushPromises()
    expect(explainAccountMock).toHaveBeenLastCalledWith(2, '')
  })
})

describe('AccountView (R5.4 错误日志 Ops link)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockRoute.params = { id: '42' }
    mockRoute.query = {}
    configMock.mockResolvedValue({ config: { apply: true }, version: 1 })
    timelineMock.mockResolvedValue([])
  })

  it('renders 错误日志 header link to /admin/ops with platform, accountId, and 24h upstream query', async () => {
    const detail: AccountDetail = {
      account: {
        id: 42,
        name: 'Claude-42',
        platform: 'anthropic',
        group_ids: [10],
        created_at: '2026-11-01T00:00:00Z',
        is_new: false,
        last_at: '2026-12-13T02:30:00Z',
        last_hour: 1765591200,
        cols: {
          score: 92,
          status: 'up',
          hours: 24,
          n24: 120,
          failed: 2,
          err_pct: 1.7,
          ttft: 1.5,
          tps: 44,
          cache: 70,
          cache_read: 9000
        },
        bars: [],
        week_ok: 800,
        week_fail: 4,
        fail_models: [],
        probes: [],
        rules: [],
        marks: [],
        needs: false,
        guard: []
      },
      models: [],
      quiet: 0,
      groups: [],
      records: [],
      names: { accounts: { '42': 'Claude-42' }, groups: { '10': 'Claude 主力池' } },
      platform: 'anthropic'
    }
    accountMock.mockResolvedValue(detail)

    const wrapper = mount(AccountView, {
      global: {
        stubs: commonStubs
      }
    })
    await flushPromises()

    const opsLink = wrapper.get('[data-testid="dispatch-account-ops"]')
    expect(opsLink.text()).toBe('错误日志')
    const to = JSON.parse(opsLink.attributes('data-to')!)
    expect(to).toEqual({
      path: '/admin/ops',
      query: {
        platform: 'anthropic',
        account_id: '42',
        tr: '24h',
        open_error_details: '1',
        error_type: 'upstream'
      }
    })
  })
})
