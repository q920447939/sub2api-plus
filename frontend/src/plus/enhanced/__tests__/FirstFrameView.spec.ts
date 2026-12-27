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
      config: { enabled: true, groups: { '101': true }, group_accounts: { '101': { '2': true } } },
      version: 3,
      platforms: [
        {
          platform: 'openai',
          display_name: 'OpenAI',
          applicable: true,
          supports_groups: true,
          supports_accounts: true,
          group_count: 2,
          active_group_count: 2,
          group_enabled_count: 1,
          account_count: 2,
          active_account_count: 2,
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
      config: { enabled: true, groups: { '101': true }, group_accounts: { '101': { '2': true } } },
      version: 3,
      platform: 'openai',
      applicable: true,
      items: [
        {
          id: 101,
          name: 'ws专用分组pro渠道',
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
          name: 'pro不降智（特价0.11）支持1m上下文',
          platform: 'openai',
          applicable: true,
          status: 'active',
          account_count: 2,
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
      config: { enabled: true, groups: { '101': true }, group_accounts: { '101': { '2': true } } },
      version: 3,
      platform: 'openai',
      applicable: true,
      selected_group: '101',
      selected_group_name: 'ws专用分组pro渠道',
      selected_group_enabled: true,
      ungrouped_account_count: 0,
      platform_groups: [
        { id: 101, name: 'ws专用分组pro渠道', platform: 'openai', status: 'active', enabled: true, account_count: 2 },
        { id: 102, name: 'pro不降智（特价0.11）支持1m上下文', platform: 'openai', status: 'active', enabled: false, account_count: 2 }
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
            { id: 101, name: 'ws专用分组pro渠道', platform: 'openai', status: 'active', enabled: true, account_enabled: true, effective: true },
            { id: 102, name: 'pro不降智（特价0.11）支持1m上下文', platform: 'openai', status: 'active', enabled: false, account_enabled: false, effective: false },
            { id: 103, name: '备用企业渠道C', platform: 'openai', status: 'active', enabled: false, account_enabled: false, effective: false },
            { id: 104, name: '高并发池D', platform: 'openai', status: 'active', enabled: true, account_enabled: true, effective: true }
          ],
          enabled: true,
          effective: true,
          effective_mode: 'on',
          effective_source: 'both_on'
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

  it('默认进入分组 Tab、展示分组独立隔离的 AND 生效规则，不使用原生 select，不泄露 #ID', async () => {
    const w = mountView()
    await flushPromises()

    expect(apiMock.overview).toHaveBeenCalledTimes(1)
    expect(apiMock.listGroups).toHaveBeenCalledWith(expect.objectContaining({ platform: 'openai', page: 1 }))
    expect(w.findAll('select')).toHaveLength(0)

    const text = w.text()
    expect(text).toContain('总开关已开启 + 所属分组已开启 + 该分组下命中账号已开启')
    expect(text).toContain('ws专用分组pro渠道')
    expect(text).toContain('pro不降智（特价0.11）支持1m上下文')
    expect(text).toContain('本组已开启 1/2')
    expect(text).toContain('分组默认关闭')
    expect(text).not.toContain('#101')
    w.unmount()
  })

  it('按必选分组隔离控制账号开关；点击关联分组标签不会篡改查询条件，点击 +N 弹出完整分组列表浮层', async () => {
    apiMock.setAccount.mockResolvedValue({ id: 2, group_id: '101', value: false })
    const w = mountView()
    await flushPromises()

    const jumpBtn = w.findAll('button').find((b) => b.text().includes('2 个账号'))
    expect(jumpBtn).toBeDefined()
    await jumpBtn!.trigger('click')
    await flushPromises()

    expect(apiMock.listAccounts).toHaveBeenCalledTimes(1)
    expect(apiMock.listAccounts).toHaveBeenLastCalledWith(
      expect.objectContaining({ platform: 'openai', group_id: '101', page: 1 })
    )

    // 1. 点击表格中的关联分组胶囊：绝不触发新的 listAccounts 查询，也不改变 route.query.group_id
    const badges = w.findAll('[data-testid="first-frame-account-group-badge"]')
    expect(badges.length).toBe(2)
    await badges[1]!.trigger('click')
    await flushPromises()
    expect(apiMock.listAccounts).toHaveBeenCalledTimes(1)
    expect(route.query.group_id).toBe('101')

    // 2. 关联 4 个分组时渲染 +2 按钮，点击弹出完整 4 个分组浮层且不改变筛选条件
    const moreBtn = w.find('[data-testid="first-frame-account-groups-more"]')
    expect(moreBtn.exists()).toBe(true)
    expect(moreBtn.text()).toBe('+2')
    await moreBtn.trigger('click')
    await flushPromises()

    const popover = document.body.querySelector('[data-testid="first-frame-account-groups-popover"]')
    expect(popover).not.toBeNull()
    expect(popover?.textContent).toContain('共关联 4 个分组')
    expect(popover?.textContent).toContain('备用企业渠道C')
    expect(popover?.textContent).toContain('高并发池D')
    expect(apiMock.listAccounts).toHaveBeenCalledTimes(1)

    // 3. 点击行内 Toggle 开关：携带当前必选分组 ID ('101') 调用 setAccount，仅修改本组下该账号
    const acctToggle = w.find('[data-testid="first-frame-account-switch"] button[role="switch"]')
    expect(acctToggle.exists()).toBe(true)
    await acctToggle.trigger('click')
    await flushPromises()
    expect(apiMock.setAccount).toHaveBeenCalledWith('101', 2, false)
    w.unmount()
  })

  it('切换到未开启的第二分组时，共用账号在本组下独立显示为已关闭，并展示本分组未开启提示条', async () => {
    route.query = { tab: 'accounts', platform: 'openai', group_id: '102' }
    apiMock.listAccounts.mockResolvedValueOnce({
      config: { enabled: true, groups: { '101': true }, group_accounts: { '101': { '2': true } } },
      version: 3,
      platform: 'openai',
      applicable: true,
      selected_group: '102',
      selected_group_name: 'pro不降智（特价0.11）支持1m上下文',
      selected_group_enabled: false,
      ungrouped_account_count: 0,
      platform_groups: [
        { id: 101, name: 'ws专用分组pro渠道', platform: 'openai', status: 'active', enabled: true, account_count: 2 },
        { id: 102, name: 'pro不降智（特价0.11）支持1m上下文', platform: 'openai', status: 'active', enabled: false, account_count: 2 }
      ],
      items: [
        {
          id: 2,
          name: '中转一号',
          platform: 'openai',
          applicable: true,
          type: 'apikey',
          status: 'active',
          schedulable: true,
          runtime_status: 'active',
          groups: [
            { id: 101, name: 'ws专用分组pro渠道', platform: 'openai', status: 'active', enabled: true, account_enabled: true, effective: true },
            { id: 102, name: 'pro不降智（特价0.11）支持1m上下文', platform: 'openai', status: 'active', enabled: false, account_enabled: false, effective: false }
          ],
          enabled: false,
          effective: false,
          effective_mode: 'off',
          effective_source: 'account_off'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20
    })

    const w = mountView()
    await flushPromises()

    expect(w.find('[data-testid="first-frame-selected-group-off-banner"]').exists()).toBe(true)
    expect(w.find('[data-testid="first-frame-account-switch"]').text()).toContain('已关闭')
    expect(w.text()).toContain('本组下未开启')
    w.unmount()
  })

  it('平台下拉框严格复用「创建分组」全平台列表与固定排序优先级（Anthropic 排第一，不适用平台只读展示无开关）', async () => {
    apiMock.overview.mockResolvedValueOnce({
      config: { enabled: true, groups: {}, group_accounts: {} },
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
      config: { enabled: true, groups: {}, group_accounts: {} },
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

    const platformSelectTrigger = w.find('[data-testid="first-frame-group-platform-select"] button.select-trigger')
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
      config: { enabled: true, groups: {}, group_accounts: {} },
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

    expect(w.find('[data-testid="first-frame-platform-not-applicable-banner"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="first-frame-group-switch"]')).toHaveLength(0)

    w.unmount()
  })
})
