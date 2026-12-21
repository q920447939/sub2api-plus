// [plus] 上游账号看板视图测试：非在岗账号默认隐藏、KPI 仅统计在岗账号、切换显示开关与状态标签
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zhPlus from '@/i18n/locales/zh/plus'
import type { AccountRow, Board, Cols } from '../api'

const { boardMock, routerPushMock } = vi.hoisted(() => ({
  boardMock: vi.fn(),
  routerPushMock: vi.fn()
}))

vi.mock('../api', () => ({
  dispatchApi: {
    board: boardMock,
  }
}))

vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return {
    ...actual,
    useRouter: () => ({ push: routerPushMock })
  }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn() })
}))

import BoardView from '../views/BoardView.vue'

function makeCols(patch: Partial<Cols> = {}): Cols {
  return {
    score: 96,
    status: 'up',
    hours: 24,
    n24: 100,
    failed: 1,
    err_pct: 1,
    ttft: 1.2,
    tps: 40,
    cache: 65,
    cache_read: 5000,
    ...patch
  }
}

function makeAccount(patch: Partial<AccountRow> & { id: number; name: string }): AccountRow {
  return {
    platform: 'anthropic',
    serving: true,
    schedulable: true,
    account_status: 'active',
    group_ids: [1],
    created_at: '2026-11-01T00:00:00Z',
    is_new: false,
    last_at: '2026-12-13T02:00:00Z',
    last_hour: 1765591200,
    cols: makeCols(),
    bars: [],
    week_ok: 500,
    week_fail: 2,
    fail_models: [],
    probes: [],
    rules: [],
    marks: [],
    needs: false,
    guard: [],
    ...patch
  }
}

function makeBoard(accounts: AccountRow[]): Board {
  return {
    now: '2026-12-13T03:00:00Z',
    apply: true,
    platforms: [
      {
        platform: 'anthropic',
        accounts: accounts.filter((a) => a.serving !== false).length,
        worst: 'warn',
        bad: accounts.filter((a) => a.serving !== false && a.needs).length,
        cols: makeCols({ n24: 300, failed: 3, err_pct: 1 })
      }
    ],
    groups: [{ id: 1, name: 'Claude 主池', platform: 'anthropic' }],
    accounts
  }
}

const commonStubs = {
  RouterLink: { template: '<a><slot /></a>' },
  AppLayout: { template: '<div><slot /></div>' },
  Select: {
    props: ['modelValue', 'options'],
    template: '<select />'
  },
  Icon: { props: ['name', 'size'], template: '<span />' },
  StatusBar: { template: '<div data-testid="stub-status-bar" />' },
  ApplyOff: { template: '<div />' },
  WeightDialog: { template: '<div />' },
  ProbeDialog: { template: '<div />' },
  RunDialog: { template: '<div />' }
}

function mountBoard() {
  return mount(BoardView, {
    global: {
      plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: zhPlus } })],
      stubs: commonStubs
    }
  })
}

describe('BoardView (R4.4 non-serving visibility)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  it('keeps a short dotted business name in the account row', async () => {
    boardMock.mockResolvedValue(makeBoard([makeAccount({ id: 1, name: 'claude.pro' })]))
    const wrapper = mountBoard()
    await flushPromises()
    expect(wrapper.get('[data-testid="dispatch-board-row"]').text()).toContain('claude.pro')
    wrapper.unmount()
  })

  it('hides non-serving accounts by default and derives KPIs solely from activeAccounts', async () => {
    const accounts: AccountRow[] = [
      makeAccount({ id: 1, name: 'Active-Healthy', needs: false, cols: makeCols({ n24: 200 }) }),
      makeAccount({
        id: 2,
        name: 'Active-Tuned-Need',
        needs: true,
        cols: makeCols({ n24: 100 }),
        rules: [
          {
            account_id: 2,
            group_id: 1,
            model: '',
            weight: 0.5,
            hard: false,
            source: 'manual',
            created_at: '2026-12-12T00:00:00Z'
          }
        ]
      }),
      makeAccount({
        id: 3,
        name: 'Disabled-Account',
        serving: false,
        account_status: 'disabled',
        schedulable: false,
        needs: true,
        cols: makeCols({ n24: 0 }),
        rules: [
          {
            account_id: 3,
            group_id: 1,
            model: '',
            weight: 0,
            hard: true,
            source: 'manual',
            created_at: '2026-12-12T00:00:00Z'
          }
        ]
      }),
      makeAccount({
        id: 4,
        name: 'Unschedulable-Account',
        serving: false,
        account_status: 'active',
        schedulable: false,
        needs: false,
        cols: makeCols({ n24: 0 })
      })
    ]
    boardMock.mockResolvedValue(makeBoard(accounts))

    const wrapper = mountBoard()
    await flushPromises()

    const rows = wrapper.findAll('[data-testid="dispatch-board-row"]')
    expect(rows).toHaveLength(2)
    expect(wrapper.text()).toContain('Active-Healthy')
    expect(wrapper.text()).toContain('Active-Tuned-Need')
    expect(wrapper.text()).not.toContain('Disabled-Account')
    expect(wrapper.text()).not.toContain('Unschedulable-Account')

    // KPIs: 账号=2, 需要处理=1, 权重调整中=1 (excludes disabled account #3)
    const text = wrapper.text()
    expect(text).toContain('账号2')
    expect(text).toContain('需要处理1')
    expect(text).toContain('权重调整中1')

    const toggle = wrapper.get('[data-testid="dispatch-board-toggle-inactive"]')
    expect(toggle.text()).toContain('显示未启用/停用账号 (2)')
  })

  it('toggles non-serving accounts with clear status tags while keeping KPIs fixed to activeAccounts', async () => {
    const accounts: AccountRow[] = [
      makeAccount({ id: 1, name: 'Active-One', needs: false }),
      makeAccount({
        id: 2,
        name: 'Disabled-One',
        serving: false,
        account_status: 'inactive',
        schedulable: false,
        needs: true,
        rules: [
          {
            account_id: 2,
            group_id: 1,
            model: '',
            weight: 0,
            hard: false,
            source: 'manual',
            created_at: '2026-12-12T00:00:00Z'
          }
        ]
      }),
      makeAccount({
        id: 3,
        name: 'Paused-Sched-One',
        serving: false,
        account_status: 'active',
        schedulable: false,
        needs: false
      })
    ]
    boardMock.mockResolvedValue(makeBoard(accounts))

    const wrapper = mountBoard()
    await flushPromises()

    expect(wrapper.findAll('[data-testid="dispatch-board-row"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="dispatch-inactive-tag"]')).toHaveLength(0)

    await wrapper.get('[data-testid="dispatch-board-toggle-inactive"]').trigger('click')

    const rows = wrapper.findAll('[data-testid="dispatch-board-row"]')
    expect(rows).toHaveLength(3)
    expect(wrapper.text()).toContain('Disabled-One')
    expect(wrapper.text()).toContain('Paused-Sched-One')

    const tags = wrapper.findAll('[data-testid="dispatch-inactive-tag"]').map((t) => t.text())
    expect(tags).toEqual(['账号已停用', '未启用调度'])

    // KPIs remain scoped to activeAccounts (1 active, 0 needs, 0 tuned)
    const kpiText = wrapper.text()
    expect(kpiText).toContain('账号1')
    expect(kpiText).toContain('需要处理0')
    expect(kpiText).toContain('权重调整中0')

    // Toggling off hides them again
    await wrapper.get('[data-testid="dispatch-board-toggle-inactive"]').trigger('click')
    expect(wrapper.findAll('[data-testid="dispatch-board-row"]')).toHaveLength(1)
  })

  it('hides the inactive toggle button when all accounts on the platform are serving', async () => {
    const accounts: AccountRow[] = [makeAccount({ id: 1, name: 'Only-Active' })]
    boardMock.mockResolvedValue(makeBoard(accounts))

    const wrapper = mountBoard()
    await flushPromises()

    expect(wrapper.find('[data-testid="dispatch-board-toggle-inactive"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="dispatch-board-row"]')).toHaveLength(1)
  })
})
