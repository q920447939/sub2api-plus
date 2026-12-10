// [plus] 检测弹层：新账号没有流量也能测（自由输入 / 全部未检测批量），不能直连时提前说明
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import type { ProbeSheet } from '../api'

const { probe, retest } = vi.hoisted(() => ({ probe: vi.fn(), retest: vi.fn() }))

vi.mock('../api', () => ({ dispatchApi: { probe, retest, ignore: vi.fn() } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn(), showError: vi.fn() }) }))
vi.mock('@/utils/apiError', () => ({ extractApiErrorMessage: (e: unknown) => String(e) }))

import ProbeDialog from '../shared/ProbeDialog.vue'

function sheet(patch: Partial<ProbeSheet> = {}): ProbeSheet {
  return {
    item: { id: 1, name: '糖果题', type: 'graded', params: {}, rule: {}, enabled: true, created_at: '', updated_at: '' } as ProbeSheet['item'],
    spec: { key: 'graded', name: '分级题', description: '', judges: true, gallery: false, identity: false, has_prompt: true, has_answers: true, rule_text: '', rule_fields: [] },
    account: 'acc10',
    models: [],
    untested: [
      { model: 'gpt-5.2', supports: true, source: 'declared' },
      { model: 'claude-opus-5-5', supports: false, source: 'planned' }
    ],
    declared: ['gpt-5.2'],
    planned: ['claude-opus-5-5'],
    direct: true,
    ...patch
  } as ProbeSheet
}

function mountDialog() {
  return mount(ProbeDialog, {
    props: { target: { accountId: 10, itemId: 1 } },
    global: {
      stubs: {
        BaseDialog: { props: ['show', 'title'], template: '<div><slot /></div>' },
        // 项目 Select 依赖 i18n 插件；这里只验证传值和事件，用原生 select 顶替
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: '<select :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>'
        }
      }
    }
  })
}

describe('ProbeDialog · 新账号手动检测', () => {
  beforeEach(() => {
    probe.mockReset()
    retest.mockReset()
    retest.mockResolvedValue({ queued: 1, skipped: 0, models: ['gpt-5.2'] })
  })

  it('没有检测记录时列出声明 / 计划里的模型，点一个就能测', async () => {
    probe.mockResolvedValue(sheet())
    const w = mountDialog()
    await flushPromises()
    expect(w.text()).toContain('还没有检测记录')
    expect(w.text()).toContain('全部未检测 ×2')
    const chips = w.findAll('[data-testid="dispatch-probe-untested"]')
    expect(chips).toHaveLength(2)
    await chips[0].trigger('click')
    expect(retest).toHaveBeenCalledWith(10, 1, ['gpt-5.2'], 1, false)
  })

  it('可以输入任意模型名手动检测', async () => {
    probe.mockResolvedValue(sheet())
    const w = mountDialog()
    await flushPromises()
    await w.find('[data-testid="dispatch-probe-free"]').setValue('my-free-model')
    await w.find('[data-testid="dispatch-probe-free-run"]').trigger('click')
    expect(retest).toHaveBeenCalledWith(10, 1, ['my-free-model'], 1, false)
  })

  it('批量按选择的次数重复', async () => {
    probe.mockResolvedValue(sheet())
    const w = mountDialog()
    await flushPromises()
    await w.find('[data-testid="dispatch-probe-repeat"]').setValue('3')
    await w.find('[data-testid="dispatch-probe-batch"]').trigger('click')
    expect(retest).toHaveBeenCalledWith(10, 1, [], 3, true)
  })

  it('不能直连时说明原因并禁用提交', async () => {
    probe.mockResolvedValue(sheet({ direct: false, direct_why: '走代理，不能账号直连' }))
    const w = mountDialog()
    await flushPromises()
    expect(w.text()).toContain('不能手动检测：走代理，不能账号直连')
    expect(w.find('[data-testid="dispatch-probe-batch"]').attributes('disabled')).toBeDefined()
    expect(w.find('[data-testid="dispatch-probe-free-run"]').attributes('disabled')).toBeDefined()
  })
})
