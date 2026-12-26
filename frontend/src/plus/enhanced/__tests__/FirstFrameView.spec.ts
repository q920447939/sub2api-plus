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
      config: { enabled: true, groups: { '102': false } },
      version: 3,
      platforms: [
        {
          platform: 'openai',
          display_name: 'OpenAI',
          supports_groups: true,
          supports_accounts: true,
          group_count: 2,
          active_group_count: 1,
          group_override_count: 1,
          account_count: 2,
          active_account_count: 1,
          account_override_count: 0
        },
        {
          platform: 'grok',
          display_name: 'Grok',
          supports_groups: true,
          supports_accounts: true,
          group_count: 1,
          active_group_count: 1,
          group_override_count: 0,
          account_count: 1,
          active_account_count: 1,
          account_override_count: 0
        },
        {
          platform: 'composite',
          display_name: '组合分组',
          supports_groups: true,
          supports_accounts: false,
          group_count: 0,
          active_group_count: 0,
          group_override_count: 0,
          account_count: 0,
          active_account_count: 0,
          account_override_count: 0
        }
      ]
    })

    apiMock.listGroups.mockResolvedValue({
      config: { enabled: true, groups: { '102': false } },
      version: 3,
      platform: 'openai',
      items: [
        {
          id: 101,
          name: '主力高速池',
          platform: 'openai',
          status: 'active',
          account_count: 2,
          account_override_count: 1,
          explicit: null,
          effective: true,
          effective_source: 'inherit_global'
        },
        {
          id: 102,
          name: '旧归档渠道',
          platform: 'openai',
          status: 'inactive',
          account_count: 0,
          account_override_count: 0,
          explicit: false,
          effective: false,
          effective_source: 'group_off'
        }
      ],
      total: 2,
      page: 1,
      page_size: 20
    })

    apiMock.listAccounts.mockResolvedValue({
      config: { enabled: true, groups: { '102': false } },
      version: 3,
      platform: 'openai',
      platform_groups: [
        { id: 101, name: '主力高速池', platform: 'openai', status: 'active', account_count: 2 },
        { id: 102, name: '旧归档渠道', platform: 'openai', status: 'inactive', account_count: 1 }
      ],
      items: [
        {
          id: 2,
          name: '中转一号',
          platform: 'openai',
          type: 'apikey',
          status: 'active',
          schedulable: false,
          runtime_status: 'unschedulable',
          groups: [
            { id: 101, name: '主力高速池', platform: 'openai', status: 'active', effective: true },
            { id: 102, name: '旧归档渠道', platform: 'openai', status: 'inactive', effective: false }
          ],
          explicit: null,
          effective: true,
          effective_mode: 'partial',
          effective_source: 'inherit_group_partial'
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

  it('默认进入分组 Tab、自动按首个有数据的适用平台查询，不使用原生 select，不泄露 #ID 与 inactive 英文', async () => {
    const w = mountView()
    await flushPromises()

    expect(apiMock.overview).toHaveBeenCalledTimes(1)
    expect(apiMock.listGroups).toHaveBeenCalledWith(expect.objectContaining({ platform: 'openai', page: 1 }))
    // 不使用任何浏览器原生 <select>
    expect(w.findAll('select')).toHaveLength(0)

    const text = w.text()
    expect(text).toContain('主力高速池')
    expect(text).toContain('旧归档渠道')
    // 状态必须展示中文「正常 / 停用」，绝不出现裸英文 inactive
    expect(text).toContain('正常')
    expect(text).toContain('停用')
    expect(text).not.toContain('inactive')
    // 不展示 #101 / #102 等内部 ID
    expect(text).not.toContain('#101')
    expect(text).not.toContain('#102')
    w.unmount()
  })

  it('点击分组关联账号可联动跳到账号 Tab 并自动带入平台与分组筛选，展示真实运行状态且无 #ID', async () => {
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
    expect(text).not.toContain('#2')
    expect(text).not.toContain('apikey')
    w.unmount()
  })

  it('平台下拉框严格复用「创建分组」全平台列表与固定排序优先级（Anthropic 排第一，绝不按数量重排，不适用平台标注暂不适用）', async () => {
    apiMock.overview.mockResolvedValueOnce({
      config: { enabled: true, groups: {} },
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
          group_override_count: 0,
          account_count: 3,
          active_account_count: 3,
          account_override_count: 0
        },
        {
          platform: 'openai',
          display_name: 'OpenAI',
          applicable: true,
          supports_groups: true,
          supports_accounts: true,
          group_count: 99,
          active_group_count: 99,
          group_override_count: 0,
          account_count: 99,
          active_account_count: 99,
          account_override_count: 0
        },
        {
          platform: 'gemini',
          display_name: 'Gemini',
          applicable: false,
          supports_groups: true,
          supports_accounts: true,
          group_count: 4,
          active_group_count: 4,
          group_override_count: 0,
          account_count: 6,
          active_account_count: 6,
          account_override_count: 0
        }
      ]
    })
    apiMock.listGroups.mockResolvedValueOnce({
      config: { enabled: true, groups: {} },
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
          account_override_count: 0,
          explicit: null,
          effective: true,
          effective_source: 'inherit_global'
        }
      ],
      total: 1,
      page: 1,
      page_size: 20
    })

    const w = mountView()
    await flushPromises()

    // 即使 OpenAI 分组数 (99) 远大于 Anthropic (2)，默认优先级也必须先命中排第一位的 Anthropic
    expect(apiMock.listGroups).toHaveBeenCalledWith(expect.objectContaining({ platform: 'anthropic', page: 1 }))

    // 展开平台下拉框，校验候选项顺序与 GROUP_PLATFORM_OPTIONS 100% 一致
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
    // Gemini / Antigravity / TypeSafe 在下拉中明确标注「暂不适用」
    const geminiIdx = GROUP_PLATFORM_OPTIONS.findIndex((o) => o.value === 'gemini')
    expect(optionItems[geminiIdx]?.textContent).toContain('暂不适用')

    // 点击选择 Gemini：只读展示列表并出现不适用提示，不渲染可编辑过滤下拉开关
    apiMock.listGroups.mockResolvedValueOnce({
      config: { enabled: true, groups: {} },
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
          account_override_count: 0,
          explicit: null,
          effective: false,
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
