import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { nextTick, reactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const sidebarMocks = vi.hoisted(() => ({
  push: vi.fn(),
  route: {
    path: '/admin/dashboard',
    meta: {} as Record<string, unknown>
  },
  appStore: {
    sidebarCollapsed: true,
    mobileOpen: false,
    siteName: 'Sub2API',
    siteLogo: '',
    siteVersion: '1.0.0',
    publicSettingsLoaded: true,
    cachedPublicSettings: null as any,
    sidebarScrollTop: 0,
    backendModeEnabled: false,
    toggleSidebar: vi.fn(),
    setMobileOpen: vi.fn()
  },
  authStore: {
    isAdmin: true,
    isSimpleMode: false
  },
  adminSettingsStore: {
    opsMonitoringEnabled: true,
    paymentEnabled: true,
    customMenuItems: [],
    fetch: vi.fn()
  },
  onboardingStore: {
    isCurrentStep: vi.fn(() => false),
    nextStep: vi.fn()
  }
}))

vi.mock('vue-router', () => ({
  useRoute: () => sidebarMocks.route,
  useRouter: () => ({ push: sidebarMocks.push })
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

vi.mock('@/stores', () => ({
  useAppStore: () => sidebarMocks.appStore,
  useAuthStore: () => sidebarMocks.authStore,
  useAdminSettingsStore: () => sidebarMocks.adminSettingsStore,
  useOnboardingStore: () => sidebarMocks.onboardingStore
}))

vi.mock('@/composables/useBatchImageAccess', () => ({
  useBatchImageAccess: () => ({
    canUseBatchImage: { value: false },
    refreshBatchImageAccess: vi.fn()
  })
}))

import AppSidebar from '../AppSidebar.vue'

const componentPath = resolve(dirname(fileURLToPath(import.meta.url)), '../AppSidebar.vue')
const componentSource = readFileSync(componentPath, 'utf8')
const stylePath = resolve(dirname(fileURLToPath(import.meta.url)), '../../../style.css')
const styleSource = readFileSync(stylePath, 'utf8')

describe('AppSidebar custom SVG styles', () => {
  it('does not override uploaded SVG fill or stroke colors', () => {
    expect(componentSource).toContain('.sidebar-svg-icon {')
    expect(componentSource).toContain('color: currentColor;')
    expect(componentSource).toContain('display: block;')
    expect(componentSource).not.toContain('stroke: currentColor;')
    expect(componentSource).not.toContain('fill: none;')
  })
})

describe('AppSidebar scroll position persistence', () => {
  it('binds a template ref to the sidebar nav element', () => {
    expect(componentSource).toContain('ref="sidebarNavRef"')
    expect(componentSource).toContain('sidebar-nav')
  })

  it('declares sidebarNavRef in script setup', () => {
    expect(componentSource).toContain("const sidebarNavRef = ref<HTMLElement | null>(null)")
  })

  it('saves scroll position on beforeUnmount', () => {
    expect(componentSource).toContain('onBeforeUnmount')
    expect(componentSource).toContain('appStore.sidebarScrollTop')
    expect(componentSource).toContain('sidebarNavRef.value.scrollTop')
  })

  it('restores scroll position on mount', () => {
    expect(componentSource).toContain('onMounted')
    expect(componentSource).toContain('appStore.sidebarScrollTop')
    expect(componentSource).toContain('nextTick')
  })
})

describe('AppSidebar collapsible groups', () => {
  it('lets the user collapse a group even while a child route is active', () => {
    // The expand state must come from the user's override first, falling back
    // to the active-route heuristic only when the user has not clicked yet.
    expect(componentSource).toContain('const groupExpandOverrides = ref<Map<string, boolean>>(new Map())')
    expect(componentSource).not.toContain('expandedGroups.value.has(item.path) || isGroupActive(item)')
  })
})

describe('AppSidebar header styles', () => {
  it('does not clip the version badge dropdown', () => {
    const sidebarHeaderBlockMatch = styleSource.match(/\.sidebar-header\s*\{[\s\S]*?\n {2}\}/)
    const sidebarBrandBlockMatch = componentSource.match(/\.sidebar-brand\s*\{[\s\S]*?\n\}/)

    expect(sidebarHeaderBlockMatch).not.toBeNull()
    expect(sidebarBrandBlockMatch).not.toBeNull()
    expect(sidebarHeaderBlockMatch?.[0]).not.toContain('@apply overflow-hidden;')
    expect(sidebarBrandBlockMatch?.[0]).not.toContain('overflow: hidden;')
  })
})

describe('AppSidebar subscription feature flag', () => {
  it('gates the My Subscriptions entry behind the subscription public-settings flag', () => {
    expect(componentSource).toContain('const flagSubscription = makeSidebarFlag(FeatureFlags.subscription)')
    expect(componentSource).toMatch(/path: '\/subscriptions'[^\n]*featureFlag: flagSubscription/)
  })

  it('also hides the admin Subscription Management entry on recharge-only sites', () => {
    expect(componentSource).toMatch(/path: '\/admin\/subscriptions'[^\n]*featureFlag: flagSubscription/)
  })

  it('derives the purchase entry label from the site billing mode', () => {
    expect(componentSource).toContain("import { resolveSiteBillingMode } from '@/utils/siteBillingMode'")
    expect(componentSource).toMatch(/case 'recharge_only':\s*return t\('nav\.recharge'\)/)
    expect(componentSource).toMatch(/case 'subscription_only':\s*return t\('nav\.subscribe'\)/)
    expect(componentSource).toMatch(/path: '\/purchase'[^\n]*label: purchaseNavLabel\.value/)
  })
})

describe('AppSidebar MCP entry', () => {
  it('uses the MCP logo and shows the entry only when the deployment enables MCP', () => {
    expect(componentSource).toContain("render: () => h(Icon, { name: 'mcp' })")
    expect(componentSource).toContain('const flagMCP = makeSidebarFlag(FeatureFlags.mcp)')
    expect(componentSource).toMatch(/path: '\/settings\/mcp'[^\n]*icon: MCPIcon, featureFlag: flagMCP/)
    expect(componentSource).toMatch(/if \(flagMCP\(\)\) filtered\.push\(\{ path: '\/settings\/mcp'[^\n]*icon: MCPIcon/)
    expect(componentSource).not.toMatch(/path: '\/settings\/mcp'[^\n]*PluginIcon/)
  })
})

describe('AppSidebar collapsed parent-menu navigation', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    sidebarMocks.push.mockReset()
    sidebarMocks.appStore.setMobileOpen.mockReset()
    sidebarMocks.appStore.sidebarCollapsed = true
    sidebarMocks.appStore.mobileOpen = false
    sidebarMocks.authStore.isAdmin = true
    sidebarMocks.authStore.isSimpleMode = false
    sidebarMocks.route = reactive({
      path: '/admin/dashboard',
      meta: {}
    }) as any
  })

  function mountSidebar() {
    return mount(AppSidebar, {
      global: {
        stubs: {
          'router-link': {
            props: ['to'],
            template: '<a :href="typeof to === \'string\' ? to : \'\'"><slot /></a>'
          },
          VersionBadge: true,
          NavBadge: true,
          Icon: true
        }
      }
    })
  }

  it('navigates to the first visible child route when clicking a collapsed expandOnly parent menu (上游调度台)', async () => {
    const wrapper = mountSidebar()

    const dispatchGroupButton = wrapper
      .findAll('button.sidebar-link')
      .find((btn) => btn.attributes('title') === '上游调度台')

    expect(dispatchGroupButton).toBeDefined()
    await dispatchGroupButton!.trigger('click')

    expect(sidebarMocks.push).toHaveBeenCalledTimes(1)
    expect(sidebarMocks.push).toHaveBeenCalledWith('/admin/dispatch/overview')
    wrapper.unmount()
  })

  it('does not re-push when collapsed parent menu first child route is already active', async () => {
    sidebarMocks.route.path = '/admin/dispatch/overview'
    const wrapper = mountSidebar()

    const dispatchGroupButton = wrapper
      .findAll('button.sidebar-link')
      .find((btn) => btn.attributes('title') === '上游调度台')

    expect(dispatchGroupButton).toBeDefined()
    await dispatchGroupButton!.trigger('click')

    expect(sidebarMocks.push).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('toggles group expansion without navigating when expanded and expandOnly is true', async () => {
    sidebarMocks.appStore.sidebarCollapsed = false
    const wrapper = mountSidebar()

    const dispatchGroupButton = wrapper
      .findAll('button.sidebar-link')
      .find((btn) => btn.text().includes('上游调度台'))

    expect(dispatchGroupButton).toBeDefined()
    expect(wrapper.find('a[href="/admin/dispatch/overview"]').exists()).toBe(false)

    await dispatchGroupButton!.trigger('click')

    expect(sidebarMocks.push).not.toHaveBeenCalled()
    expect(wrapper.find('a[href="/admin/dispatch/overview"]').exists()).toBe(true)
    wrapper.unmount()
  })
})

describe('AppSidebar dispatch nav placement, thin scrollbar & expand scroll', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    sidebarMocks.push.mockReset()
    sidebarMocks.appStore.setMobileOpen.mockReset()
    sidebarMocks.appStore.sidebarCollapsed = false
    sidebarMocks.appStore.mobileOpen = false
    sidebarMocks.authStore.isAdmin = true
    sidebarMocks.authStore.isSimpleMode = false
    sidebarMocks.route = reactive({
      path: '/admin/dashboard',
      meta: {}
    }) as any
  })

  function mountSidebar() {
    return mount(AppSidebar, {
      global: {
        stubs: {
          'router-link': {
            props: ['to'],
            template: '<a :href="typeof to === \'string\' ? to : \'\'"><slot /></a>'
          },
          VersionBadge: true,
          NavBadge: true,
          Icon: true
        }
      }
    })
  }

  it('uses sidebar-nav-scroll instead of scrollbar-hide and defines it in style.css', () => {
    expect(componentSource).toContain('class="sidebar-nav sidebar-nav-scroll"')
    expect(componentSource).not.toContain('scrollbar-hide')
    expect(styleSource).toContain('.sidebar-nav-scroll')
    expect(styleSource).toContain('scrollbar-width: thin')
    expect(styleSource).toContain('.sidebar-nav-scroll:hover::-webkit-scrollbar-thumb')
  })

  it('places dispatchAdminNav right after /admin/accounts in the top core operations section', () => {
    const wrapper = mountSidebar()
    const adminSection = wrapper.find('.sidebar-section')
    const topLevelItems = adminSection.findAll(':scope > a.sidebar-link, :scope > button.sidebar-link')
    const accountsIdx = topLevelItems.findIndex((el) => el.attributes('href') === '/admin/accounts')
    const dispatchIdx = topLevelItems.findIndex((el) => el.text().includes('上游调度台'))
    const announcementsIdx = topLevelItems.findIndex((el) => el.attributes('href') === '/admin/announcements')

    expect(accountsIdx).toBeGreaterThan(-1)
    expect(dispatchIdx).toBe(accountsIdx + 1)
    expect(announcementsIdx).toBeGreaterThan(dispatchIdx)
    wrapper.unmount()
  })

  it('scrolls the expanded children container into view on expand and skips scroll on collapse', async () => {
    const scrollIntoViewMock = vi.fn()
    const origScrollIntoView = HTMLElement.prototype.scrollIntoView
    HTMLElement.prototype.scrollIntoView = scrollIntoViewMock

    try {
      const wrapper = mountSidebar()
      const dispatchGroupButton = wrapper
        .findAll('button.sidebar-link')
        .find((btn) => btn.text().includes('上游调度台'))

      expect(dispatchGroupButton).toBeDefined()

      // Expanding calls scrollIntoView in nextTick
      await dispatchGroupButton!.trigger('click')
      await nextTick()

      const childrenContainer = wrapper.find('[data-group-children="/admin/dispatch"]')
      expect(childrenContainer.exists()).toBe(true)
      expect(scrollIntoViewMock).toHaveBeenCalledTimes(1)
      expect(scrollIntoViewMock).toHaveBeenCalledWith({ block: 'nearest', behavior: 'smooth' })

      // Collapsing does not call scrollIntoView again
      scrollIntoViewMock.mockClear()
      await dispatchGroupButton!.trigger('click')
      await nextTick()

      expect(wrapper.find('[data-group-children="/admin/dispatch"]').exists()).toBe(false)
      expect(scrollIntoViewMock).not.toHaveBeenCalled()
      wrapper.unmount()
    } finally {
      HTMLElement.prototype.scrollIntoView = origScrollIntoView
    }
  })

  it('scrolls non-expandOnly group children into view when transitioning from collapsed to expanded', async () => {
    const scrollIntoViewMock = vi.fn()
    const origScrollIntoView = HTMLElement.prototype.scrollIntoView
    HTMLElement.prototype.scrollIntoView = scrollIntoViewMock

    try {
      const wrapper = mountSidebar()
      const ordersGroupButton = wrapper
        .findAll('button.sidebar-link')
        .find((btn) => btn.text().includes('nav.orderManagement'))

      expect(ordersGroupButton).toBeDefined()
      await ordersGroupButton!.trigger('click')
      await nextTick()

      expect(wrapper.find('[data-group-children="/admin/orders"]').exists()).toBe(true)
      expect(scrollIntoViewMock).toHaveBeenCalledTimes(1)
      expect(scrollIntoViewMock).toHaveBeenCalledWith({ block: 'nearest', behavior: 'smooth' })

      // Clicking again while already expanded does not re-trigger scrollIntoView
      scrollIntoViewMock.mockClear()
      await ordersGroupButton!.trigger('click')
      await nextTick()
      expect(scrollIntoViewMock).not.toHaveBeenCalled()

      wrapper.unmount()
    } finally {
      HTMLElement.prototype.scrollIntoView = origScrollIntoView
    }
  })
})
