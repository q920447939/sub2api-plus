<!-- [plus] 单行文字框：可以插入变量（显示成标签），不能换行，粘贴只保留纯文字 -->
<template>
  <div class="mail-ed flex items-stretch rounded-lg border border-gray-300 bg-white focus-within:border-primary-500 focus-within:ring-2 focus-within:ring-primary-500/20 dark:border-dark-600 dark:bg-dark-800">
    <div
      ref="area"
      class="mail-area min-w-0 flex-1 px-3 py-2 text-sm"
      contenteditable="true"
      :data-placeholder="placeholder"
      @input="emitValue"
      @keydown.enter.prevent
      @paste="onPaste"
      @keyup="keeper.save(area!)"
      @mouseup="keeper.save(area!)"
      @blur="keeper.save(area!)"
    />
    <div class="flex flex-none items-center gap-1 border-l border-gray-200 px-1.5 dark:border-dark-600">
      <VarPicker :variables="variables" @open="keeper.save(area!)" @pick="addVar" />
      <span v-if="max" class="px-1 text-xs tabular-nums" :class="over ? 'font-semibold text-amber-600' : 'text-gray-400'">{{ len }}/{{ max }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import type { VariableDoc } from '../api'
import { htmlToTokens, insertChip, makeChip, tokensToHTML, useSelectionKeeper, visibleLength } from '../editor'
import VarPicker from './VarPicker.vue'
import '../editor.css'

const props = defineProps<{ modelValue: string; variables: VariableDoc[]; max?: number; placeholder?: string }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: string): void }>()

const area = ref<HTMLElement | null>(null)
const keeper = useSelectionKeeper()
let last = props.modelValue ?? ''

const len = computed(() => visibleLength(props.modelValue))
const over = computed(() => !!props.max && len.value > props.max)

function load(v: string) {
  if (area.value) area.value.innerHTML = tokensToHTML(v ?? '', props.variables)
  last = v ?? ''
}
function emitValue() {
  if (!area.value) return
  last = htmlToTokens(area.value)
  emit('update:modelValue', last)
}
function addVar(name: string) {
  if (!area.value) return
  insertChip(area.value, keeper.restore(area.value), makeChip(props.variables, name))
}
function onPaste(e: ClipboardEvent) {
  e.preventDefault()
  const t = (e.clipboardData?.getData('text/plain') ?? '').replace(/\s*\n\s*/g, ' ')
  document.execCommand('insertText', false, t)
}

onMounted(() => load(props.modelValue))
// 外部替换了值（套用模板、切换版式）才重新渲染，自己输入引起的更新不动光标
watch(() => props.modelValue, (v) => { if ((v ?? '') !== last) load(v) })
watch(() => props.variables, () => load(props.modelValue))
</script>
