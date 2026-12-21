// [plus] RunCard（amber error 标题与去重摘要）与 ItemDialog（has_aliases 等价模型组表单）组件测试
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { ItemView, Meta, Run, TypeSpec } from '../api'

const { saveItemMock, previewPlanMock } = vi.hoisted(() => ({
  saveItemMock: vi.fn(),
  previewPlanMock: vi.fn()
}))

vi.mock('../api', () => ({
  dispatchApi: {
    saveItem: saveItemMock,
    previewPlan: previewPlanMock
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn() })
}))

vi.mock('@/utils/apiError', () => ({
  extractApiErrorMessage: (e: unknown) => String(e)
}))

import RunCard from '../shared/RunCard.vue'
import ItemDialog from '../shared/ItemDialog.vue'

const fingerprintSpec: TypeSpec = {
  key: 'fingerprint',
  name: '模型指纹',
  description: '识别真实模型身份',
  judges: true,
  gallery: false,
  identity: true,
  has_prompt: false,
  has_answers: false,
  has_aliases: true,
  rule_text: '',
  rule_fields: [],
  outcomes: [
    { key: 'pass', label: '通过', tone: 'ok' },
    { key: 'fail', label: '未通过', tone: 'bad' },
    { key: 'error', label: '请求出错', tone: 'err' }
  ]
}

function makeRun(patch: Partial<Run> = {}): Run {
  return {
    id: 1,
    account_id: 10,
    item_id: 2,
    platform: 'openai',
    model: 'gpt-6.2-sol',
    trigger: 'manual',
    outcome: 'error',
    summary: '请求出错',
    queued_at: '2026-12-14T02:00:00Z',
    ...patch
  }
}

describe('RunCard', () => {
  it('uses amber title class for error outcome and suppresses duplicate summary equal to outcome label', () => {
    const wDup = mount(RunCard, {
      props: { run: makeRun({ outcome: 'error', summary: '请求出错', error: '402 insufficient balance' }), spec: fingerprintSpec },
      global: { stubs: { PreviewFrame: true } }
    })

    const title = wDup.find('span.font-semibold')
    expect(title.text()).toBe('请求出错')
    expect(title.classes()).toContain('text-amber-600')
    expect(title.classes()).not.toContain('text-gray-500')
    // Duplicate summary "请求出错" is suppressed; only error detail + title appear
    expect(wDup.text().match(/请求出错/g)).toHaveLength(1)
    expect(wDup.text()).toContain('402 insufficient balance')

    // Distinct summary is still rendered
    const wDistinct = mount(RunCard, {
      props: { run: makeRun({ outcome: 'error', summary: '上游超时 15s 后中断' }), spec: fingerprintSpec },
      global: { stubs: { PreviewFrame: true } }
    })
    expect(wDistinct.text()).toContain('上游超时 15s 后中断')
  })
})

describe('ItemDialog · has_aliases 等价模型组', () => {
  const meta: Meta = {
    types: [
      fingerprintSpec,
      {
        key: 'graded',
        name: '分级题',
        description: '按标准答案打分',
        judges: true,
        gallery: false,
        identity: false,
        has_prompt: true,
        has_answers: true,
        has_aliases: false,
        rule_text: '',
        rule_fields: [],
        outcomes: []
      }
    ],
    platforms: ['openai'],
    models: { openai: [] },
    accounts: { openai: [] }
  }

  beforeEach(() => {
    saveItemMock.mockReset().mockResolvedValue({ id: 99 })
    previewPlanMock.mockReset().mockResolvedValue([])
  })

  it('hydrates aliases textarea when spec.has_aliases is true and saves trimmed lines to params.aliases', async () => {
    const source: ItemView = {
      id: 99,
      name: '指纹校验',
      type: 'fingerprint',
      params: { aliases: ['gpt-6.2-sol: gpt-6-astra', 'model-a | model-b'] },
      rule: {},
      enabled: true,
      created_at: '',
      updated_at: '',
      plans: []
    }

    const w = mount(ItemDialog, {
      props: { show: false, source, meta },
      global: {
        stubs: {
          BaseDialog: { props: ['show', 'title'], template: '<div><slot /><slot name="footer" /></div>' },
          Select: { props: ['modelValue', 'options'], template: '<select />' },
          Toggle: { props: ['modelValue'], template: '<input type="checkbox" />' }
        }
      }
    })

    await w.setProps({ show: true })
    await flushPromises()

    const ta = w.get('[data-testid="dispatch-item-aliases"]')
    expect((ta.element as HTMLTextAreaElement).value).toBe('gpt-6.2-sol: gpt-6-astra\nmodel-a | model-b')

    await ta.setValue('  gpt-6.2-sol: gpt-6-astra, gpt-6.2  \n\n  model-x | model-y  ')
    await w.get('[data-testid="dispatch-item-save"]').trigger('click')
    await flushPromises()

    expect(saveItemMock).toHaveBeenCalledWith(
      expect.objectContaining({
        id: 99,
        type: 'fingerprint',
        params: expect.objectContaining({
          aliases: ['gpt-6.2-sol: gpt-6-astra, gpt-6.2', 'model-x | model-y']
        })
      }),
      []
    )
  })

  it('hides aliases textarea when spec.has_aliases is false', async () => {
    const source: ItemView = {
      id: 100,
      name: '普通题',
      type: 'graded',
      params: { prompt: 'hi', answers: ['42'], match: 'num' },
      rule: {},
      enabled: true,
      created_at: '',
      updated_at: '',
      plans: []
    }

    const w = mount(ItemDialog, {
      props: { show: false, source, meta },
      global: {
        stubs: {
          BaseDialog: { props: ['show', 'title'], template: '<div><slot /><slot name="footer" /></div>' },
          Select: { props: ['modelValue', 'options'], template: '<select />' },
          Toggle: { props: ['modelValue'], template: '<input type="checkbox" />' }
        }
      }
    })

    await w.setProps({ show: true })
    await flushPromises()
    expect(w.find('[data-testid="dispatch-item-aliases"]').exists()).toBe(false)
  })
})
