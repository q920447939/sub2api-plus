import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { nextTick } from 'vue'
import {
  METHOD_ORDER,
  PROVIDER_CALLBACK_PATHS,
  PROVIDER_CONFIG_FIELDS,
  PROVIDER_SUPPORTED_TYPES,
  WEBHOOK_PATHS,
} from '@/components/payment/providerConfig'
import { decidePaymentLaunch, normalizeVisibleMethod } from '@/components/payment/paymentFlow'
import PaymentMethodSelector from '@/components/payment/PaymentMethodSelector.vue'
import PaymentProviderDialog from '@/components/payment/PaymentProviderDialog.vue'
import AmountInput from '@/components/payment/AmountInput.vue'
import PaymentView from '@/views/user/PaymentView.vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type { CheckoutInfoResponse, MethodLimit, ProviderInstance } from '@/types/payment'

const routeState = vi.hoisted(() => ({
  path: '/purchase',
  query: {} as Record<string, unknown>,
}))

const getCheckoutInfo = vi.hoisted(() => vi.fn())
const createOrder = vi.hoisted(() => vi.fn())
const translateSpy = vi.hoisted(() => vi.fn())

function lookupLocaleMessage(root: Record<string, unknown>, key: string): string | undefined {
  let cur: unknown = root
  for (const part of key.split('.')) {
    if (!cur || typeof cur !== 'object' || !(part in cur)) {
      return undefined
    }
    cur = (cur as Record<string, unknown>)[part]
  }
  return typeof cur === 'string' ? cur : undefined
}

vi.mock('vue-router', async () => {
  const actual = await vi.importActual<typeof import('vue-router')>('vue-router')
  return {
    ...actual,
    useRoute: () => routeState,
    useRouter: () => ({
      replace: vi.fn().mockResolvedValue(undefined),
      push: vi.fn().mockResolvedValue(undefined),
      resolve: vi.fn(() => ({ href: '/payment/stripe?mock=1' })),
    }),
  }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, paramsOrFallback?: string | Record<string, unknown>) => {
        translateSpy(key, paramsOrFallback)
        const resolved = lookupLocaleMessage(en as unknown as Record<string, unknown>, key)
        if (typeof paramsOrFallback === 'string') {
          return resolved ?? paramsOrFallback
        }
        if (resolved && paramsOrFallback && typeof paramsOrFallback === 'object') {
          return Object.entries(paramsOrFallback).reduce(
            (acc, [k, v]) => acc.replaceAll(`{${k}}`, String(v)),
            resolved,
          )
        }
        return resolved ?? key
      },
    }),
  }
})

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { username: 'demo-user', balance: 0 },
    refreshUser: vi.fn(),
  }),
}))

vi.mock('@/stores/payment', () => ({
  usePaymentStore: () => ({
    createOrder,
  }),
}))

vi.mock('@/stores/subscriptions', () => ({
  useSubscriptionStore: () => ({
    activeSubscriptions: [],
    fetchActiveSubscriptions: vi.fn().mockResolvedValue(undefined),
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showError: vi.fn(),
    showInfo: vi.fn(),
    showWarning: vi.fn(),
    cachedPublicSettings: undefined,
  }),
}))

vi.mock('@/api/payment', () => ({
  paymentAPI: {
    getCheckoutInfo,
  },
}))

vi.mock('@/utils/device', () => ({
  isMobileDevice: () => false,
}))

describe('BEpusdt providerConfig & paymentFlow', () => {
  it('registers bepusdt provider config schema, callbacks, and method order', () => {
    expect(PROVIDER_SUPPORTED_TYPES.bepusdt).toEqual(['bepusdt'])
    expect(METHOD_ORDER).toContain('bepusdt')
    expect(WEBHOOK_PATHS.bepusdt).toBe('/api/v1/payment/webhook/bepusdt')
    expect(PROVIDER_CALLBACK_PATHS.bepusdt).toEqual({
      notifyUrl: '/api/v1/payment/webhook/bepusdt',
      returnUrl: '/payment/result',
    })

    const fields = PROVIDER_CONFIG_FIELDS.bepusdt
    expect(fields.map(f => f.key)).toEqual([
      'apiBase',
      'apiToken',
      'checkoutBaseUrl',
      'currencies',
      'tradeType',
    ])
    expect(fields.find(f => f.key === 'apiBase')?.defaultValue).toBe('http://bepusdt:8080')
    expect(fields.find(f => f.key === 'apiToken')?.sensitive).toBe(true)
    expect(fields.find(f => f.key === 'checkoutBaseUrl')).toMatchObject({ optional: true, clearable: true })
    expect(fields.find(f => f.key === 'currencies')).toMatchObject({ optional: true, defaultValue: 'USDT' })
    expect(fields.find(f => f.key === 'tradeType')).toMatchObject({ optional: true, clearable: true })
  })

  it('normalizes bepusdt visible method and decides redirect_waiting launch flow', () => {
    expect(normalizeVisibleMethod('bepusdt')).toBe('bepusdt')

    const decision = decidePaymentLaunch(
      {
        order_id: 101,
        amount: 25,
        pay_amount: 25,
        fee_rate: 0,
        expires_at: '2099-01-01T00:30:00.000Z',
        payment_type: 'bepusdt',
        out_trade_no: 'sub2_bep_101',
        pay_url: 'https://pay.example.com/pay/checkout-counter/tr_101',
        currency: 'USD',
        result_type: 'order_created',
      },
      {
        visibleMethod: 'bepusdt',
        orderType: 'balance',
        isMobile: false,
        now: 1700000000000,
      },
    )

    expect(decision.kind).toBe('redirect_waiting')
    expect(decision.paymentState.paymentType).toBe('bepusdt')
    expect(decision.paymentState.payUrl).toBe('https://pay.example.com/pay/checkout-counter/tr_101')
    expect(decision.recovery.currency).toBe('USD')
  })
})

describe('PaymentMethodSelector BEpusdt USDT button', () => {
  it('renders single USDT button with Tether green styling (#26A17B) and bepusdt.svg icon', () => {
    expect(en.payment.methods.bepusdt).toBe('USDT')
    expect(zh.payment.methods.bepusdt).toBe('USDT')

    const wrapper = mount(PaymentMethodSelector, {
      props: {
        selected: 'bepusdt',
        methods: [
          { type: 'bepusdt', fee_rate: 0, available: true },
        ],
      },
    })

    const buttons = wrapper.findAll('button')
    expect(buttons).toHaveLength(1)
    const btn = buttons[0]
    expect(btn.text()).toContain('USDT')
    expect(btn.attributes('title')).toBe('USDT')
    expect(btn.classes()).toContain('border-[#26A17B]')
    expect(btn.classes()).toContain('bg-emerald-50')

    const img = btn.get('img')
    expect(img.attributes('alt')).toBe('USDT')
    expect(img.attributes('src')).toContain('bepusdt.svg')
  })
})

describe('PaymentProviderDialog BEpusdt refund prohibition', () => {
  function mountDialog(editing: ProviderInstance | null = null) {
    return mount(PaymentProviderDialog, {
      props: {
        show: true,
        saving: false,
        editing,
        allKeyOptions: [
          { value: 'easypay', label: 'EasyPay' },
          { value: 'bepusdt', label: 'BEpusdt' },
        ],
        enabledKeyOptions: [
          { value: 'easypay', label: 'EasyPay' },
          { value: 'bepusdt', label: 'BEpusdt' },
        ],
        allPaymentTypes: [
          { value: 'alipay', label: 'Alipay' },
          { value: 'bepusdt', label: 'USDT' },
        ],
        redirectLabel: 'Redirect',
      },
      global: {
        stubs: {
          BaseDialog: {
            template: '<div><slot /><slot name="footer" /></div>',
          },
          Select: {
            name: 'Select',
            props: ['modelValue', 'options', 'disabled'],
            emits: ['update:modelValue', 'change'],
            template: '<div />',
          },
          ToggleSwitch: {
            name: 'ToggleSwitch',
            props: ['label', 'checked'],
            emits: ['toggle'],
            template: '<button type="button" :data-label="label" :data-checked="String(checked)" @click="$emit(\'toggle\')" />',
          },
        },
      },
    })
  }

  it('hides refundEnabled/allowUserRefund toggles for bepusdt and coerces both to false in loadProvider, onKeyChange, and handleSave', async () => {
    const legacyBepusdt: ProviderInstance = {
      id: 9,
      provider_key: 'bepusdt',
      name: 'BEpusdt Main',
      config: {
        apiBase: 'http://bepusdt:8080',
        notifyUrl: 'https://sub2.example.com/api/v1/payment/webhook/bepusdt',
        returnUrl: 'https://sub2.example.com/payment/result',
      },
      supported_types: ['bepusdt'],
      enabled: true,
      payment_mode: '',
      refund_enabled: true,
      allow_user_refund: true,
      limits: '',
      sort_order: 0,
    }

    // 1. loadProvider coerces legacy true flags to false and hides toggles
    const editWrapper = mountDialog(legacyBepusdt)
    ;(editWrapper.vm as unknown as { loadProvider: (p: ProviderInstance) => void }).loadProvider(legacyBepusdt)
    await nextTick()

    expect(editWrapper.find(`[data-label="${en.admin.settings.payment.refundEnabled}"]`).exists()).toBe(false)
    expect(editWrapper.find(`[data-label="${en.admin.settings.payment.allowUserRefund}"]`).exists()).toBe(false)
    expect(editWrapper.text()).toContain(en.admin.settings.payment.bepusdtRefundUnsupported)

    await editWrapper.find('form').trigger('submit')
    const editPayload = editWrapper.emitted('save')?.[0]?.[0] as {
      refund_enabled: boolean
      allow_user_refund: boolean
    }
    expect(editPayload.refund_enabled).toBe(false)
    expect(editPayload.allow_user_refund).toBe(false)
    editWrapper.unmount()

    // 2. onKeyChange resets refund_enabled/allow_user_refund from true to false when switching to bepusdt
    const createWrapper = mountDialog(null)
    ;(createWrapper.vm as unknown as { reset: (k: string) => void }).reset('easypay')
    await nextTick()

    const refundToggle = createWrapper.get(`[data-label="${en.admin.settings.payment.refundEnabled}"]`)
    await refundToggle.trigger('click')
    await nextTick()
    const userRefundToggle = createWrapper.get(`[data-label="${en.admin.settings.payment.allowUserRefund}"]`)
    await userRefundToggle.trigger('click')
    await nextTick()
    expect(userRefundToggle.attributes('data-checked')).toBe('true')

    const keySelect = createWrapper.findAllComponents({ name: 'Select' })[0]
    keySelect.vm.$emit('update:modelValue', 'bepusdt')
    keySelect.vm.$emit('change')
    await nextTick()

    expect(createWrapper.find(`[data-label="${en.admin.settings.payment.refundEnabled}"]`).exists()).toBe(false)
    expect(createWrapper.find(`[data-label="${en.admin.settings.payment.allowUserRefund}"]`).exists()).toBe(false)

    // Fill required name + apiToken and submit
    const nameInput = createWrapper.findAll('input[type="text"]')[0]
    await nameInput.setValue('BEpusdt New')
    const apiTokenInput = createWrapper.get('input[type="password"]')
    await apiTokenInput.setValue('tok-123')
    await createWrapper.find('form').trigger('submit')

    const createPayload = createWrapper.emitted('save')?.[0]?.[0] as {
      provider_key: string
      refund_enabled: boolean
      allow_user_refund: boolean
    }
    expect(createPayload.provider_key).toBe('bepusdt')
    expect(createPayload.refund_enabled).toBe(false)
    expect(createPayload.allow_user_refund).toBe(false)
    createWrapper.unmount()
  })
})

describe('PaymentView BEpusdt 1:1 USD multiplier bypass vs Stripe multiplier', () => {
  beforeEach(() => {
    routeState.path = '/purchase'
    routeState.query = {}
    translateSpy.mockClear()
    getCheckoutInfo.mockReset()
    createOrder.mockReset()
    window.localStorage.clear()
  })

  it('bypasses balance_recharge_multiplier for bepusdt while preserving it for stripe', async () => {
    const usdMethod: MethodLimit = {
      daily_limit: 0,
      daily_used: 0,
      daily_remaining: 0,
      single_min: 0,
      single_max: 0,
      fee_rate: 0,
      available: true,
      currency: 'USD',
    }
    const checkout: CheckoutInfoResponse = {
      methods: {
        bepusdt: { ...usdMethod },
        stripe: { ...usdMethod },
      },
      global_min: 0,
      global_max: 0,
      plans: [],
      balance_disabled: false,
      balance_recharge_multiplier: 0.14,
      subscription_usd_to_cny_rate: 0,
      recharge_fee_rate: 0,
      help_text: '',
      help_image_url: '',
      stripe_publishable_key: '',
    }
    getCheckoutInfo.mockResolvedValue({ data: checkout })

    const wrapper = shallowMount(PaymentView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          Teleport: true,
          Transition: false,
        },
      },
    })
    await flushPromises()

    // Select bepusdt explicitly and enter amount 100
    const selector = wrapper.findComponent(PaymentMethodSelector)
    selector.vm.$emit('select', 'bepusdt')
    wrapper.getComponent(AmountInput).vm.$emit('update:modelValue', 100)
    await flushPromises()

    const amountInput = wrapper.getComponent(AmountInput)
    expect(amountInput.props('currency')).toBe('USD')
    expect(amountInput.props('multiplier')).toBe(1)
    expect(wrapper.find('[data-testid="recharge-credited-row"]').exists()).toBe(false)
    expect(wrapper.find('button.btn-bepusdt').exists()).toBe(true)
    expect(translateSpy).not.toHaveBeenCalledWith('payment.rechargeRatePreview', expect.anything())

    // Switch to stripe under the same global multiplier=0.14 -> Stripe preserves multiplier
    selector.vm.$emit('select', 'stripe')
    await flushPromises()

    expect(amountInput.props('currency')).toBe('USD')
    expect(amountInput.props('multiplier')).toBe(0.14)
    expect(wrapper.find('[data-testid="recharge-credited-row"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="recharge-credited-row"]').text()).toContain('$14.00')
    expect(translateSpy).toHaveBeenCalledWith('payment.rechargeRatePreview', {
      currency: 'USD',
      usd: '0.14',
    })
    wrapper.unmount()
  })
})
