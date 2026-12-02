<!-- [plus] 邮件内容编辑器：选版式 → 按版式的空位清单填表单。运营不接触 HTML。
     空位清单来自后端（meta.layouts），这里只做通用渲染，不写死任何版式。
     切换版式时，已填的内容按同名空位保留；新版式没有的空位先存着，换回去会再出现。 -->
<template>
  <div class="space-y-5">
    <div>
      <label class="input-label">版式</label>
      <div class="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <button
          v-for="l in layouts"
          :key="l.key"
          type="button"
          class="group overflow-hidden rounded-lg border-2 text-left transition-colors disabled:cursor-not-allowed disabled:opacity-50"
          :class="l.key === modelValue.layout ? 'border-primary-500 ring-2 ring-primary-500/20' : 'border-gray-200 hover:border-gray-300 dark:border-dark-600'"
          :disabled="needsBenefit(l)"
          :title="needsBenefit(l) ? '需要先在「按钮与权益」里附带权益' : l.desc"
          @click="switchLayout(l.key)"
        >
          <div class="relative h-36 overflow-hidden border-b border-gray-100 bg-slate-100 dark:border-dark-700">
            <iframe :srcdoc="l.sample_html" sandbox="" tabindex="-1" class="pointer-events-none absolute left-0 top-0 origin-top-left border-0" style="width: 640px; height: 900px; transform: scale(0.25)" :title="`${l.name} 缩略图`" />
          </div>
          <div class="px-2.5 py-2">
            <p class="text-sm font-medium text-gray-900 dark:text-white">{{ l.name }}</p>
            <p class="text-xs text-gray-500 dark:text-dark-400">{{ needsBenefit(l) ? '需要附带权益' : l.desc.split('。')[0] }}</p>
          </div>
        </button>
      </div>
      <p v-if="current" class="input-hint">{{ current.desc }}</p>
      <p v-if="current && needsBenefit(current)" class="mt-2 rounded-lg bg-amber-50 p-2 text-xs text-amber-800 dark:bg-amber-900/20 dark:text-amber-200">
        「{{ current.name }}」需要附带权益，保存会被拒绝。请在「按钮与权益」里添加权益，或换一个版式。
      </p>
    </div>

    <p v-if="hiddenNote" class="rounded-lg bg-amber-50 p-2 text-xs text-amber-800 dark:bg-amber-900/20 dark:text-amber-200">{{ hiddenNote }}</p>

    <div v-for="s in current?.slots ?? []" :key="`${modelValue.layout}-${s.key}`">
      <div class="input-label flex flex-wrap items-center gap-2">
        <span>{{ s.label }}</span>
        <span v-if="isRequired(s)" class="text-red-500">*</span>
        <span v-else-if="s.optional && s.type !== 'benefit'" class="text-xs font-normal text-gray-400">选填，留空就不显示</span>
        <label v-if="s.type === 'benefit' && s.optional && hasBenefits" class="ml-auto inline-flex cursor-pointer items-center gap-1.5 text-xs font-normal text-gray-600 dark:text-dark-300">
          <input type="checkbox" :checked="!!stash.show[s.key]" @change="setShow(s.key, ($event.target as HTMLInputElement).checked)" /> 在邮件里显示
        </label>
      </div>

      <TokenField
        v-if="s.type === 'text'"
        :model-value="stash.text[s.key] ?? ''"
        :variables="variables"
        :max="s.max"
        :placeholder="s.placeholder"
        @update:model-value="setText(s.key, $event)"
      />

      <RichEditor
        v-else-if="s.type === 'rich'"
        :model-value="stash.rich[s.key]"
        :variables="variables"
        :max="s.max"
        :placeholder="s.placeholder"
        @update:model-value="setRich(s.key, $event)"
      />

      <div v-else-if="s.type === 'benefit'" class="rounded-lg border border-dashed border-primary-200 bg-primary-50/60 px-3 py-2.5 text-sm dark:border-primary-800 dark:bg-primary-900/10">
        <template v-if="hasBenefits">
          <p class="font-medium text-gray-900 dark:text-white">{{ benefitLines.join('、') }} · {{ claimDays }} 天内有效</p>
          <p class="text-xs text-gray-500 dark:text-dark-400">系统自动填写，来自「按钮与权益」。改权益请到那里改，这里会跟着变。</p>
        </template>
        <p v-else class="text-xs text-gray-500 dark:text-dark-400">{{ benefitHint }}</p>
      </div>

      <div v-else-if="s.type === 'list'" class="space-y-2">
        <div v-for="(it, i) in listOf(s.key)" :key="i" class="space-y-2 rounded-lg border border-gray-200 bg-gray-50 p-3 dark:border-dark-700 dark:bg-dark-900/30">
          <div class="flex items-center gap-2 text-xs text-gray-500">
            <span class="flex-1 font-medium">{{ s.label }} {{ i + 1 }}</span>
            <button type="button" class="text-primary-600 hover:underline disabled:opacity-40" :disabled="i === 0" @click="moveItem(s.key, i, -1)">上移</button>
            <button type="button" class="text-primary-600 hover:underline disabled:opacity-40" :disabled="i === listOf(s.key).length - 1" @click="moveItem(s.key, i, 1)">下移</button>
            <button type="button" class="text-red-500 hover:underline" @click="removeItem(s.key, i)">删除</button>
          </div>
          <div class="flex flex-wrap gap-2">
            <div v-for="f in s.fields ?? []" :key="f.key" class="min-w-0" :class="f.width === 'wide' ? 'basis-full' : f.width === 'narrow' ? 'flex-[0_1_9rem]' : 'flex-[1_1_14rem]'">
              <p class="mb-1 text-xs text-gray-500">{{ f.label }}</p>
              <TokenField :model-value="it[f.key] ?? ''" :variables="variables" :max="f.max" :placeholder="f.label" @update:model-value="setItem(s.key, i, f.key, $event)" />
            </div>
          </div>
        </div>
        <button v-if="listOf(s.key).length < (s.max_items ?? 99)" type="button" class="btn btn-secondary btn-sm" @click="addItem(s.key)">
          + 添加一条{{ s.max_items ? `（最多 ${s.max_items} 条）` : '' }}
        </button>
        <p v-if="s.min_items && listOf(s.key).length < s.min_items" class="text-xs text-amber-600">至少要有 {{ s.min_items }} 条。</p>
      </div>

      <p v-if="s.note && s.type !== 'benefit'" class="input-hint">{{ s.note }}</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, toRaw, watch } from 'vue'
import { useOutreachMeta, type LayoutMeta, type MailContent, type RichText, type Slot, type VariableDoc } from '../api'
import RichEditor from './RichEditor.vue'
import TokenField from './TokenField.vue'

const props = defineProps<{
  modelValue: MailContent
  variables: VariableDoc[]
  /** 目的要求按钮，或附带了权益：按钮文字必填 */
  needCta: boolean
  hasBenefits: boolean
  benefitsAllowed: boolean
  benefitLines: string[]
  claimDays: number
  /** 编辑模板：模板不带权益，「权益为主」版式也可以选 */
  templateMode?: boolean
}>()
const emit = defineEmits<{ (e: 'update:modelValue', v: MailContent): void }>()

const { meta, layoutOf } = useOutreachMeta()
const layouts = computed(() => meta.value?.layouts ?? [])
const current = computed(() => layoutOf(props.modelValue.layout))
const needsBenefit = (l: LayoutMeta) => l.requires_benefit && !props.hasBenefits && !props.templateMode
const benefitHint = computed(() => {
  if (!props.benefitsAllowed) return '这个目的不能附带权益，这一块不会显示。'
  if (props.templateMode) return '模板不带权益：活动用这个模板并附带权益后，这里会自动显示权益。'
  return '没有附带权益，这一块不会显示。'
})

/** 所有版式填过的内容；当前版式只取自己的空位 */
const stash = reactive<Omit<MailContent, 'layout'>>({ text: {}, rich: {}, lists: {}, show: {} })
let lastEmitted: MailContent | null = null

function absorb(c: MailContent) {
  stash.text = { ...(c.text ?? {}) }
  stash.rich = JSON.parse(JSON.stringify(c.rich ?? {}))
  stash.lists = JSON.parse(JSON.stringify(c.lists ?? {}))
  stash.show = { ...(c.show ?? {}) }
}
// 外部替换了内容（加载活动、套用模板）才重新吸收；自己发出去的更新不处理
watch(() => props.modelValue, (v) => { if (toRaw(v) !== lastEmitted) absorb(v) }, { immediate: true })

function build(layout: string): MailContent {
  const out: MailContent = { layout, text: {}, rich: {}, lists: {}, show: {} }
  for (const s of layoutOf(layout)?.slots ?? []) {
    if (s.type === 'text' && stash.text[s.key]) out.text[s.key] = stash.text[s.key]
    if (s.type === 'rich' && stash.rich[s.key]?.length) out.rich[s.key] = stash.rich[s.key]
    if (s.type === 'list' && stash.lists[s.key]?.length) out.lists[s.key] = stash.lists[s.key]
    if (s.type === 'benefit' && s.optional) out.show[s.key] = !!stash.show[s.key]
  }
  return out
}
function push(layout = props.modelValue.layout) {
  lastEmitted = JSON.parse(JSON.stringify(build(layout)))
  emit('update:modelValue', lastEmitted!)
}

const setText = (k: string, v: string) => { stash.text[k] = v; push() }
const setRich = (k: string, v: RichText) => { stash.rich[k] = v; push() }
const setShow = (k: string, v: boolean) => { stash.show[k] = v; push() }
const listOf = (k: string) => stash.lists[k] ?? []
function setItem(k: string, i: number, f: string, v: string) {
  stash.lists[k][i] = { ...stash.lists[k][i], [f]: v }
  push()
}
function addItem(k: string) {
  stash.lists[k] = [...listOf(k), {}]
  push()
}
function removeItem(k: string, i: number) {
  stash.lists[k] = listOf(k).filter((_, j) => j !== i)
  push()
}
function moveItem(k: string, i: number, d: number) {
  const arr = [...listOf(k)]
  ;[arr[i], arr[i + d]] = [arr[i + d], arr[i]]
  stash.lists[k] = arr
  push()
}

function isRequired(s: Slot) {
  if (s.type === 'benefit') return false
  if (s.cta) return props.needCta
  return !s.optional
}

// ─── 切换版式 ─────────────────────────────────────────────────────────────
const hiddenNote = ref('')
function hasValue(key: string) {
  return !!(stash.text[key]?.trim() || stash.rich[key]?.length || stash.lists[key]?.some((it) => Object.values(it).some((v) => v?.trim())))
}
function switchLayout(key: string) {
  if (key === props.modelValue.layout) return
  const before = current.value?.slots ?? []
  const after = new Set((layoutOf(key)?.slots ?? []).map((s) => s.key))
  const hidden = before.filter((s) => s.type !== 'benefit' && !after.has(s.key) && hasValue(s.key)).map((s) => s.label)
  hiddenNote.value = hidden.length ? `「${layoutOf(key)?.name}」没有「${hidden.join('」「')}」，这些内容先保留着，换回原来的版式会再显示。` : ''
  push(key)
}
</script>
