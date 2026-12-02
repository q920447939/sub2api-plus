<!-- [plus] 富文本框：段落、加粗、链接（仅 https）、图片（https + 替代文字）、变量标签。
     存储为结构化 RichText，不存 HTML；粘贴只保留纯文字，避免带进 Word / 网页的格式。 -->
<template>
  <div class="mail-ed rounded-lg border border-gray-300 bg-white focus-within:border-primary-500 focus-within:ring-2 focus-within:ring-primary-500/20 dark:border-dark-600 dark:bg-dark-800">
    <div class="flex flex-wrap items-center gap-0.5 rounded-t-lg border-b border-gray-200 bg-gray-50 px-1.5 py-1 dark:border-dark-600 dark:bg-dark-900/40">
      <button type="button" class="mail-tool font-bold" title="加粗选中的文字" @mousedown.prevent @click="bold">加粗</button>
      <button type="button" class="mail-tool" title="给选中的文字加链接" @mousedown.prevent="keeper.save(area!)" @click="openPanel('link')">链接</button>
      <button type="button" class="mail-tool" title="在当前段落后插入图片" @mousedown.prevent="keeper.save(area!)" @click="openImage()">图片</button>
      <VarPicker :variables="variables" @open="keeper.save(area!)" @pick="addVar" />
      <span v-if="max" class="ml-auto px-1 text-xs tabular-nums" :class="over ? 'font-semibold text-amber-600' : 'text-gray-400'">{{ len }}/{{ max }} 字</span>
    </div>

    <!-- 链接 / 图片 面板 -->
    <div v-if="panel" class="space-y-2 border-b border-gray-200 bg-white px-3 py-3 text-sm dark:border-dark-600 dark:bg-dark-800">
      <template v-if="panel === 'link'">
        <div class="flex flex-wrap items-center gap-2">
          <input v-model="linkUrl" class="input flex-1 text-sm" placeholder="https://…" @keydown.enter.prevent="applyLink" />
          <button type="button" class="btn btn-primary btn-sm" @click="applyLink">确定</button>
          <button v-if="inLink" type="button" class="btn btn-secondary btn-sm" @click="removeLink">移除链接</button>
          <button type="button" class="btn btn-secondary btn-sm" @click="panel = null">取消</button>
        </div>
        <p class="text-xs" :class="panelError ? 'text-red-600' : 'text-gray-500'">{{ panelError || '先选中文字再加链接；没选文字时直接插入这个地址。只支持 https:// 开头的地址。' }}</p>
      </template>
      <template v-else>
        <div class="grid gap-2 sm:grid-cols-2">
          <input v-model="img.src" class="input text-sm sm:col-span-2" placeholder="图片地址：https://…" />
          <input v-model="img.alt" class="input text-sm" maxlength="100" placeholder="替代文字（必填），例如：新模型上线海报" />
          <input v-model="img.href" class="input text-sm" placeholder="点击图片跳转（选填）：https://…" />
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <button type="button" class="btn btn-primary btn-sm" @click="applyImage">{{ editingFigure ? '保存' : '插入图片' }}</button>
          <button type="button" class="btn btn-secondary btn-sm" @click="closeImage">取消</button>
          <p class="text-xs" :class="panelError ? 'text-red-600' : 'text-gray-500'">
            {{ panelError || 'QQ 邮箱、Outlook 默认不显示外链图片，收件人点「显示图片」前只看到替代文字，关键信息别只放在图里。宽度建议不超过 520px。' }}
          </p>
        </div>
      </template>
    </div>

    <div
      ref="area"
      class="mail-area mail-rich px-3 py-2 text-sm"
      contenteditable="true"
      :data-placeholder="placeholder"
      @input="emitValue"
      @paste="onPaste"
      @click="onClick"
      @focus="onFocus"
      @keyup="keeper.save(area!)"
      @mouseup="keeper.save(area!)"
      @blur="keeper.save(area!)"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import type { RichText, VariableDoc } from '../api'
import { figureHTML, htmlToRich, insertChip, isHttps, makeChip, richLength, richToHTML, useSelectionKeeper } from '../editor'
import VarPicker from './VarPicker.vue'
import '../editor.css'

const props = defineProps<{ modelValue: RichText | undefined; variables: VariableDoc[]; max?: number; placeholder?: string }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: RichText): void }>()

const area = ref<HTMLElement | null>(null)
const keeper = useSelectionKeeper()
let last = JSON.stringify(props.modelValue ?? [])

const len = computed(() => richLength(props.modelValue))
const over = computed(() => !!props.max && len.value > props.max)

function load(v: RichText | undefined) {
  if (area.value) area.value.innerHTML = richToHTML(v, props.variables)
  last = JSON.stringify(v ?? [])
}
function emitValue() {
  if (!area.value) return
  const v = htmlToRich(area.value)
  last = JSON.stringify(v)
  emit('update:modelValue', v)
}
function onFocus() {
  document.execCommand('defaultParagraphSeparator', false, 'p')
  keeper.save(area.value!)
}

function bold() {
  area.value?.focus()
  document.execCommand('bold')
  emitValue()
}
function addVar(name: string) {
  if (!area.value) return
  insertChip(area.value, keeper.restore(area.value), makeChip(props.variables, name))
}
function onPaste(e: ClipboardEvent) {
  e.preventDefault()
  document.execCommand('insertText', false, e.clipboardData?.getData('text/plain') ?? '')
}

// ─── 链接 / 图片 ─────────────────────────────────────────────────────────
const panel = ref<'link' | 'img' | null>(null)
const panelError = ref('')
const linkUrl = ref('')
const inLink = ref(false)
const img = reactive({ src: '', alt: '', href: '' })
const editingFigure = ref<HTMLElement | null>(null)

function currentAnchor(): HTMLAnchorElement | null {
  const sel = window.getSelection()
  const n = sel && sel.rangeCount ? sel.getRangeAt(0).commonAncestorContainer : null
  const el = n instanceof HTMLElement ? n : n?.parentElement
  const a = el?.closest('a')
  return a && area.value?.contains(a) ? a : null
}
function openPanel(kind: 'link') {
  panelError.value = ''
  keeper.restore(area.value!) // 回到原来的选区，才能判断光标是否在链接里
  const a = currentAnchor()
  inLink.value = !!a
  linkUrl.value = a?.getAttribute('href') ?? ''
  panel.value = kind
}
function applyLink() {
  const url = linkUrl.value.trim()
  if (!isHttps(url)) {
    panelError.value = '链接要以 https:// 开头'
    return
  }
  const r = keeper.restore(area.value!)
  if (r.collapsed) document.execCommand('insertHTML', false, `<a href="${url.replace(/"/g, '&quot;')}">${url.replace(/</g, '&lt;')}</a>`)
  else document.execCommand('createLink', false, url)
  panel.value = null
  emitValue()
}
function removeLink() {
  keeper.restore(area.value!)
  const a = currentAnchor()
  if (a) {
    const r = document.createRange()
    r.selectNodeContents(a)
    const sel = window.getSelection()!
    sel.removeAllRanges()
    sel.addRange(r)
  }
  document.execCommand('unlink')
  panel.value = null
  emitValue()
}

function openImage(fig?: HTMLElement) {
  panelError.value = ''
  editingFigure.value = fig ?? null
  img.src = fig?.dataset.src ?? ''
  img.alt = fig?.dataset.alt ?? ''
  img.href = fig?.dataset.href ?? ''
  panel.value = 'img'
}
function closeImage() {
  panel.value = null
  editingFigure.value = null
}
function applyImage() {
  const src = img.src.trim(), alt = img.alt.trim(), href = img.href.trim()
  if (!isHttps(src)) return void (panelError.value = '图片地址要以 https:// 开头')
  if (!alt) return void (panelError.value = '请填写替代文字')
  if (href && !isHttps(href)) return void (panelError.value = '跳转链接要以 https:// 开头')
  const tpl = document.createElement('template')
  tpl.innerHTML = figureHTML(src, alt, href)
  const fig = tpl.content.firstElementChild as HTMLElement
  const root = area.value!
  if (editingFigure.value) {
    editingFigure.value.replaceWith(fig)
  } else {
    // 插在光标所在段落后面；新起一个空段落方便继续写
    const r = keeper.restore(root)
    let block: Node | null = r.startContainer
    while (block && block.parentNode !== root) block = block.parentNode
    const p = document.createElement('p')
    p.innerHTML = '<br>'
    if (block && block !== root) root.insertBefore(fig, block.nextSibling)
    else root.appendChild(fig)
    root.insertBefore(p, fig.nextSibling)
  }
  closeImage()
  emitValue()
}
function onClick(e: MouseEvent) {
  const btn = (e.target as HTMLElement).closest('button[data-act]') as HTMLElement | null
  const fig = btn?.closest('figure.mail-img') as HTMLElement | null
  if (!btn || !fig) return
  if (btn.dataset.act === 'del') {
    fig.remove()
    emitValue()
  } else openImage(fig)
}

onMounted(() => load(props.modelValue))
watch(() => props.modelValue, (v) => { if (JSON.stringify(v ?? []) !== last) load(v) })
watch(() => props.variables, () => load(props.modelValue))
</script>
