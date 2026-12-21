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
        // 项目 Select 依赖 i18n 插件；保留 size 与 class 属性供断言，并用原生 select 顶替交互
        Select: {
          props: ['modelValue', 'options', 'size'],
          emits: ['update:modelValue'],
          template: '<select :data-size="size" :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="o.value" :value="o.value">{{ o.label }}</option></select>'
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

  it('没有检测记录时列出声明 / 计划里的模型：点一下只选中，再点「检测选中」才发请求', async () => {
    probe.mockResolvedValue(sheet())
    const w = mountDialog()
    await flushPromises()
    expect(w.text()).toContain('还没有检测记录')
    expect(w.text()).toContain('全部未检测 ×2')
    const chips = w.findAll('[data-testid="dispatch-probe-untested"]')
    expect(chips).toHaveLength(2)
    // 点一下不会直接测（防误触），先选中
    await chips[0].trigger('click')
    expect(retest).not.toHaveBeenCalled()
    await chips[1].trigger('click')
    expect(w.text()).toContain('检测选中 ×2')
    await w.find('[data-testid="dispatch-probe-picked-run"]').trigger('click')
    expect(retest).toHaveBeenCalledWith(10, 1, ['gpt-5.2', 'claude-opus-5-5'], 1, false)
  })

  it('再点一下取消选中，全部取消后不再显示「检测选中」', async () => {
    probe.mockResolvedValue(sheet())
    const w = mountDialog()
    await flushPromises()
    const chips = w.findAll('[data-testid="dispatch-probe-untested"]')
    await chips[0].trigger('click')
    expect(w.find('[data-testid="dispatch-probe-picked-run"]').exists()).toBe(true)
    await chips[0].trigger('click')
    expect(w.find('[data-testid="dispatch-probe-picked-run"]').exists()).toBe(false)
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

  it('重复次数 Select 使用 size="sm" 与 w-20', async () => {
    probe.mockResolvedValue(sheet())
    const w = mountDialog()
    await flushPromises()
    const sel = w.find('[data-testid="dispatch-probe-repeat"]')
    expect(sel.attributes('data-size')).toBe('sm')
    expect(sel.classes()).toContain('w-20')
  })

  it('有检测记录时非图库展示图例（gallery 隐藏），且身份检测未通过标签为红色而普通检测为琥珀色', async () => {
    const modelRuns: ProbeSheet['models'] = [
      {
        model: 'claude-opus-4-6',
        every: 60,
        verdict: { level: 'bad', short: '未通过', long: '连续 3 次未通过' },
        runs: [
          {
            id: 11,
            account_id: 10,
            item_id: 1,
            platform: 'anthropic',
            model: 'claude-opus-4-6',
            trigger: 'manual',
            outcome: 'fail',
            summary: '识别不符',
            queued_at: '2026-12-14T00:00:00Z'
          }
        ]
      }
    ]

    // 1. 身份检测 (identity: true) -> 图例可见，bad 标签用红色
    probe.mockResolvedValue(
      sheet({
        spec: { key: 'fingerprint', name: '模型指纹', description: '', judges: true, gallery: false, identity: true, has_prompt: false, has_answers: false, rule_text: '', rule_fields: [] },
        models: modelRuns
      })
    )
    const wId = mountDialog()
    await flushPromises()
    const legend = wId.find('[data-testid="dispatch-probe-legend"]')
    expect(legend.exists()).toBe(true)
    expect(legend.text()).toContain('通过')
    expect(legend.text()).toContain('未通过')
    expect(legend.text()).toContain('请求出错（如欠费/超时，不计真伪）')
    expect(legend.text()).toContain('置信度不足/跳过')
    const idTag = wId.find('span.rounded-full')
    expect(idTag.text()).toBe('未通过')
    expect(idTag.classes()).toContain('text-red-600')

    // 2. 普通评判检测 (identity: false) -> bad 标签保持琥珀描边
    probe.mockResolvedValue(sheet({ models: modelRuns }))
    const wNormal = mountDialog()
    await flushPromises()
    const normalTag = wNormal.find('span.rounded-full')
    expect(normalTag.text()).toBe('未通过')
    expect(normalTag.classes()).toContain('text-amber-700')

    // 3. 图库展示 (gallery: true) -> 不显示状态图例
    probe.mockResolvedValue(
      sheet({
        spec: { key: 'gallery', name: '作品集', description: '', judges: false, gallery: true, identity: false, has_prompt: true, has_answers: false, rule_text: '', rule_fields: [] },
        models: modelRuns
      })
    )
    const wGallery = mountDialog()
    await flushPromises()
    expect(wGallery.find('[data-testid="dispatch-probe-legend"]').exists()).toBe(false)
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
