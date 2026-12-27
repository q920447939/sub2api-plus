import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { reactive } from 'vue'
import { GROUP_PLATFORM_OPTIONS } from '@/constants/platforms'
import FirstFrameView from '../views/FirstFrameView.vue'

const apiMock = {
  overview: vi.fn(),
  saveGlobal: vi.fn(),
  listGroups: vi.fn(),
  setGroup: vi.fn(),
  setGroupsBatch: vi.fn(),
  listAccounts: vi.fn(),
  setAccount: vi.fn(),
  setAccountsBatch: vi.fn()
}

vi.mock('../api', () => ({
  firstFrameApi: {
    overview: (...a: unknown[]) => apiMock.overview(...a),
    saveGlobal: (...a: unknown[]) => apiMock.saveGlobal(...a),
    listGroups: (...a: unknown[]) => apiMock.listGroups(...a),
    setGroup: (...a: unknown[]) => apiMock.setGroup(...a),
    setGroupsBatch: (...a: unknown[]) => apiMock.setGroupsBatch(...a),
    listAccounts: (...a: unknown[]) => apiMock.listAccounts(...a),
    setAccount: (...a: unknown[]) => apiMock.setAccount(...a),
    setAccountsBatch: (...a: unknown[]) => apiMock.setAccountsBatch(...a)
  }
}))

const route = reactive({
  path: '/admin/enhanced-config/first-frame',
  query: {} as Record<string, string>
})
const routerReplace = vi.fn((target: { query?: Record<string, string> }) => {
  route.query = { ...(target.query || {}) }
})

vi.mock('vue-router', () => ({
  useRoute: () => route,
  useRouter: () => ({ replace: routerReplace })
}))

vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

const showSuccess = vi.fn()
const showError = vi.fn()
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showError })
}))

describe('FirstFrameView', () => {
  beforeEach(() => {
    route.query = {}
    routerReplace.mockClear()
    showSuccess.mockClear()
    showError.mockClear()
    Object.values(apiMock).forEach((fn) => fn.mockReset())

    apiMock.overview.mockResolvedValue({
      config: { enabled: true, groups: { '101': true }, accounts: { '2': true } },
      version: 3,
      platforms: [
        {
          platform: 'openai',
          display_name: 'OpenAI',
          applicable: true,
          supports_groups: true,
          supports_accounts: true,
          group_count: 2,
          active_group_count: 1,
          group_enabled_count: 1,
          account_count: 2,
          active_account_count: 1,
          account_enabled_count: 1
        },
        {
          platform: 'grok',
          display_name: 'Grok',
          applicable: true,
          supports_groups: true,
          supports_accounts: true,
          group_count: 1,
          active_group_count: 1,
          group_enabled_count: 0,
          account_count: 1,
          active_account_count: 1,
          account_enabled_count: 0
        },
        {
          platform: 'composite',
          display_name: '组合分组',
          applicable: true,
          supports_groups: true,
          supports_accounts: false,
          group_count: 0,
          active_group_count: 0,
          group_enabled_count: 0,
          account_count: 0,
          active_account_count: 0,
          account_enabled_count: 0
        }
      ]
    })

    apiMock.listGroups.mockResolvedValue({
      config: { enabled: true, groups: { '101': true }, accounts: { '2': true } },
      version: 3,
      platform: 'openai',
      applicable: true,
      items: [
        {
          id: 101,
          name: '主力高速池',
          platform: 'openai',
          applicable: true,
          status: 'active',
          account_count: 2,
          enabled_account_count: 1,
          enabled: true,
          effective: true,
          effective_mode: 'partial',
          effective_source: 'partial_accounts'
        },
        {
          id: 102,
          name: '旧归档渠道',
          platform: 'openai',
          applicable: true,
          status: 'inactive',
          account_count: 1,
          enabled_account_count: 0,
          enabled: false,
          effective: false,
          effective_mode: 'off',
          effective_source: 'group_off'
        }
      ],
      total: 2,
      page: 1,
      page_size: 20
    })

    apiMock.listAccounts.mockResolvedValue({
      config: { enabled: true, groups: { '101': true }, accounts: { '2': true } },
      version: 3,
      platform: 'openai',
      applicable: true,
      platform_groups: [
        { id: 101, name: '主力高速池', platform: 'openai', status: 'active', account_count: 2 },
        { id: 102, name: '旧归档渠道', platform: 'openai', status: 'inactive', account_count: 1 }
      ],
      items: [
        {
          id: 2,
          name: '中转一号',
          platform: 'openai',
          applicable: true,
          type: 'apikey',
          status: 'active',
          schedulable: false,
          runtime_status: 'unschedulable',
          groups: [
            { id: 101, name: '主力高速池', platform: 'openai', status: 'active', enabled: true, effective: true },
            { id: 102, name: '旧归档渠道', platform: 'openai', status: 'inactive', enabled: false, effective: false }
          ],
          enabled: true,
          effective: true,
          effective_mode: 'partial',
          effective_source: 'partial_groups'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20
    })
  })

  const mountView = () =>
    mount(FirstFrameView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          PlatformIcon: true,
          Icon: true
        }
      }
    })

  it('默认进入分组 Tab、展示默认关闭与 AND 生效规则，不使用原生 select，不泄露 #ID 与裸英文枚举', async () => {
    const w = mountView()
    await flushPromises()

    expect(apiMock.overview).toHaveBeenCalledTimes(1)
    expect(apiMock.listGroups).toHaveBeenCalledWith(expect.objectContaining({ platform: 'openai', page: 1 }))
    expect(w.findAll('select')).toHaveLength(0)

    const text = w.text()
    expect(text).toContain('总开关已开启 + 所属分组已开启 + 命中账号已开启')
    expect(text).toContain('已开启 1 个分组、1 个账号')
    expect(text).toContain('主力高速池')
    expect(text).toContain('旧归档渠道')
    expect(text).toContain('部分账号过滤')
    expect(text).toContain('1/2 个已开启')
    expect(text).toContain('分组默认关闭')
    expect(text).toContain('正常')
    expect(text).toContain('停用')
    expect(text).not.toContain('inactive')
    expect(text).not.toContain('继承全局')
    expect(text).not.toContain('#101')
    expect(text).not.toContain('#102')
    w.unmount()
  })

  it('点击分组关联账号可联动跳到账号 Tab 并自动带入平台与分组筛选，支持二态开关直接切换', async () => {
    apiMock.setAccount.mockResolvedValue({ id: 2, value: false })
    const w = mountView()
    await flushPromises()

    const jumpBtn = w.findAll('button').find((b) => b.text().includes('2 个账号'))
    expect(jumpBtn).toBeDefined()
    await jumpBtn!.trigger('click')
    await flushPromises()

    expect(apiMock.listAccounts).toHaveBeenLastCalledWith(
      expect.objectContaining({ platform: 'openai', group_id: '101', page: 1 })
    )
    const text = w.text()
    expect(text).toContain('中转一号')
    expect(text).toContain('未启用调度')
    expect(text).toContain('部分分组过滤')
    expect(text).not.toContain('继承上级')
    expect(text).not.toContain('#2')
    expect(text).not.toContain('apikey')

    // 点击行内 Toggle 直接关闭账号开关
    const acctToggle = w.find('[data-testid="first-frame-account-switch"] button[role="switch"]')
    expect(acctToggle.exists()).toBe(true)
    await acctToggle.trigger('click')
    await flushPromises()
    expect(apiMock.setAccount).toHaveBeenCalledWith(2, false)
    w.unmount()
  })

  it('分组开启但组内 0 个账号开启时明确提示「待开启账号 · 组内账号均未开启」且无恢复继承按钮', async () => {
    apiMock.listGroups.mockResolvedValueOnce({
      config: { enabled: true, groups: { '105': true }, accounts: {} },
      version: 4,
      platform: 'openai',
      applicable: true,
      items: [
        {
          id: 105,
          name: '新接入分组',
          platform: 'openai',
          applicable: true,
          status: 'active',
          account_count: 3,
          enabled_account_count: 0,
          enabled: true,
          effective: false,
          effective_mode: 'pending_account',
          effective_source: 'need_account_on'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20
    })

    const w = mountView()
    await flushPromises()

    expect(w.text()).toContain('待开启账号')
    expect(w.text()).toContain('0 个账号开启')

    // 勾选后批量操作条仅提供批量开启/批量关闭，不再有恢复继承全局
    const rowCheckbox = w.find('[data-testid="first-frame-group-row"] input[type="checkbox"]')
    await rowCheckbox.setValue(true)
    await flushPromises()
    const bulkBar = w.find('[data-testid="first-frame-group-bulk-bar"]')
    expect(bulkBar.exists()).toBe(true)
    expect(bulkBar.text()).toContain('批量开启')
    expect(bulkBar.text()).toContain('批量关闭')
    expect(bulkBar.text()).not.toContain('继承')
    w.unmount()
  })

  it('平台下拉框严格复用「创建分组」全平台列表与固定排序优先级（Anthropic 排第一，不适用平台只读展示无开关）', async () => {
    apiMock.overview.mockResolvedValueOnce({
      config: { enabled: true, groups: {}, accounts: {} },
      version: 5,
      platforms: [
        {
          platform: 'anthropic',
          display_name: 'Anthropic',
          applicable: true,
          supports_groups: true,
          supports_accounts: true,
          group_count: 2,
          active_group_count: 2,
          group_enabled_count: 0,
          account_count: 3,
          active_account_count: 3,
          account_enabled_count: 0
        },
        {
          platform: 'openai',
          display_name: 'OpenAI',
          applicable: true,
          supports_groups: true,
          supports_accounts: true,
          group_count: 99,
          active_group_count: 99,
          group_enabled_count: 0,
          account_count: 99,
          active_account_count: 99,
          account_enabled_count: 0
        },
        {
          platform: 'gemini',
          display_name: 'Gemini',
          applicable: false,
          supports_groups: true,
          supports_accounts: true,
          group_count: 4,
          active_group_count: 4,
          group_enabled_count: 0,
          account_count: 6,
          active_account_count: 6,
          account_enabled_count: 0
        }
      ]
    })
    apiMock.listGroups.mockResolvedValueOnce({
      config: { enabled: true, groups: {}, accounts: {} },
      version: 5,
      platform: 'anthropic',
      applicable: true,
      items: [
        {
          id: 201,
          name: 'Claude 主力池',
          platform: 'anthropic',
          applicable: true,
          status: 'active',
          account_count: 3,
          enabled_account_count: 0,
          enabled: false,
          effective: false,
          effective_mode: 'off',
          effective_source: 'group_off'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20
    })

    const w = mountView()
    await flushPromises()

    expect(apiMock.listGroups).toHaveBeenCalledWith(expect.objectContaining({ platform: 'anthropic', page: 1 }))
    expect(w.text()).toContain('当前所有分组与账号均为默认关闭')

    const platformSelectTrigger = w.find('[data-testid="first-frame-group-platform-select"] button.select-trigger')
    expect(platformSelectTrigger.exists()).toBe(true)
    await platformSelectTrigger.trigger('click')
    await flushPromises()

    const optionItems = Array.from(document.body.querySelectorAll('.select-option'))
    const expectedLabels = GROUP_PLATFORM_OPTIONS.map((o) => o.label)
    expect(optionItems.length).toBe(expectedLabels.length)
    expectedLabels.forEach((label, idx) => {
      expect(optionItems[idx]?.textContent).toContain(label)
    })
    const geminiIdx = GROUP_PLATFORM_OPTIONS.findIndex((o) => o.value === 'gemini')
    expect(optionItems[geminiIdx]?.textContent).toContain('暂不适用')

    apiMock.listGroups.mockResolvedValueOnce({
      config: { enabled: true, groups: {}, accounts: {} },
      version: 5,
      platform: 'gemini',
      applicable: false,
      items: [
        {
          id: 301,
          name: 'Gemini 渠道组',
          platform: 'gemini',
          applicable: false,
          status: 'active',
          account_count: 2,
          enabled_account_count: 0,
          enabled: false,
          effective: false,
          effective_mode: 'off',
          effective_source: 'not_applicable'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20
    })
    ;(optionItems[geminiIdx] as HTMLElement).click()
    await flushPromises()

    expect(apiMock.listGroups).toHaveBeenLastCalledWith(expect.objectContaining({ platform: 'gemini', page: 1 }))
    expect(w.find('[data-testid="first-frame-platform-not-applicable-banner"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="first-frame-group-switch"]')).toHaveLength(0)
    expect(w.text()).toContain('不适用')

    w.unmount()
  })
})
