<!-- [plus] 调整权重：账号（或它的某个模型）在每个所在分组承接多少。
     滑块的值就是它在这个分组承接的百分比（同组加起来 100%），右边是它和同组其他账号「现在 → 预计」。 -->
<template>
  <BaseDialog :show="show" title="调整权重" width="wide" @close="close">
    <div v-if="!sheet" class="py-12 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
    <div v-else data-testid="dispatch-weight">
      <div class="flex flex-wrap items-center gap-3">
        <div class="text-sm text-gray-600 dark:text-dark-300">
          <b class="text-gray-900 dark:text-white">{{ sheet.name }}</b>
          <span v-if="sheet.model" class="ml-1 font-mono">· {{ [sheet.model, ...sheet.also].join('、') }}</span>
        </div>
        <div v-if="rows.length > 1 && !target?.groupId" class="ml-auto inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
          <button v-for="a in ALL" :key="a.k" type="button" class="rounded-md px-3 py-1 text-xs text-gray-600 hover:bg-white dark:text-dark-200 dark:hover:bg-dark-900" @click="setAll(a.k)">{{ a.n }}</button>
        </div>
        <span v-else-if="target?.groupId" class="ml-auto text-xs text-gray-500">只调这个分组；它在其他分组的设置不变</span>
      </div>
      <div v-if="!shown.length" class="py-10 text-center text-sm text-gray-400">{{ target?.groupId ? '它在这个分组近 24 小时没有流量，也没有设置，没有可调的' : '它在所在分组里近 24 小时没有流量，没有可调的' }}</div>
      <template v-else>
        <div class="mt-4 grid grid-cols-[minmax(0,1.1fr)_minmax(0,1.5fr)_minmax(0,1.6fr)] gap-x-5 px-0.5 text-xs text-gray-400">
          <span>分组</span><span>承接多少</span><span>现在 → 预计</span>
        </div>
        <div v-for="g in shown" :key="g.group_id" class="grid grid-cols-[minmax(0,1.1fr)_minmax(0,1.5fr)_minmax(0,1.6fr)] items-center gap-x-5 gap-y-2 border-t border-gray-100 px-0.5 py-3 dark:border-dark-700" data-testid="dispatch-weight-row">
          <div>
            <div class="text-sm font-semibold leading-tight">{{ g.name }}</div>
            <div class="text-xs text-gray-500">{{ modeText(draft(g.group_id)) }}</div>
          </div>
          <div class="flex items-center gap-2">
            <button type="button" class="rounded-md px-2 py-0.5 text-xs" :class="draft(g.group_id).mode === 'pause' ? 'bg-gray-900 font-semibold text-white dark:bg-white dark:text-gray-900' : 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-dark-200'" title="权重设为 0：只在线路上没有别的账号可用时才承接" @click="setMode(g.group_id, 'pause')">零权重</button>
            <span v-if="fixed(g)" class="flex-1 text-center text-xs text-gray-400">{{ g.only ? '只有它一个账号' : '只有它在跑' }}</span>
            <span v-else class="relative flex min-w-0 flex-1 items-center">
              <input
                type="range" min="0" max="100" step="1" class="w-full accent-primary-600" :class="draft(g.group_id).mode === 'share' ? '' : 'opacity-50 accent-gray-400'"
                :value="sliderVal(g)" @input="onSlide(g, $event)" @change="preview()"
              />
              <i v-if="minOf(g) > 0" class="absolute -bottom-1 left-0 h-[3px] rounded bg-gray-400" :style="{ width: minOf(g) + '%' }" :title="`这 ${minOf(g)}% 只有它能跑，挪不走`" />
            </span>
            <button type="button" class="rounded-md px-2 py-0.5 text-xs" :class="draft(g.group_id).mode === 'normal' ? 'bg-gray-900 font-semibold text-white dark:bg-white dark:text-gray-900' : 'bg-gray-100 text-gray-600 dark:bg-dark-700 dark:text-dark-200'" @click="setMode(g.group_id, 'normal')">正常</button>
          </div>
          <div>
            <div class="text-sm font-semibold tabular-nums">{{ pct(g.now.pct) }} <span class="text-gray-400">→</span> <b>{{ pct(g.next.pct) }}</b></div>
            <div class="mt-0.5 flex flex-wrap gap-x-3 text-xs text-gray-500">
              <span v-for="o in others(g)" :key="o.id" class="whitespace-nowrap">{{ name(o.id) }} <span class="tabular-nums">{{ pct(o.now) }} → <b class="text-gray-800 dark:text-gray-200">{{ pct(o.next) }}</b></span></span>
            </div>
            <div v-if="g.next.dead.length" class="mt-1 text-xs font-semibold text-red-600">{{ g.only ? '这个分组只有它一个账号，停掉后请求会全部失败' : `${someNames(g.next.dead)} 在这个分组将没有账号可用` }}</div>
            <div v-else-if="draft(g.group_id).mode === 'pause' && g.next.kept.length" class="mt-1 text-xs text-gray-500">{{ g.only ? '这个分组只有它一个账号' : `${someNames(g.next.kept)} 只有它在跑` }}，这部分照常给它</div>
            <div v-else-if="draft(g.group_id).mode === 'share' && hint(g)" class="mt-1 text-xs text-gray-500">{{ hint(g) }}</div>
            <div v-else-if="noEffect(g)" class="mt-1 text-xs text-amber-600" data-testid="dispatch-weight-noeffect">按这个设置，它在这个分组的份额不会变（可能被别的设置盖住，比如「全部模型」上的设定）</div>
          </div>
          <div v-if="draft(g.group_id).mode === 'pause' && g.now.locked > 0.5" class="col-span-3 flex items-center justify-end gap-2">
            <span class="text-xs text-gray-500">只有它能跑的部分</span>
            <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
              <button v-for="h in [false, true]" :key="String(h)" type="button" class="rounded-md px-3 py-1 text-xs" :class="draft(g.group_id).hard === h ? 'bg-white font-semibold shadow-sm dark:bg-dark-900' : 'text-gray-500'" @click="setHard(g.group_id, h)">{{ h ? '一起停掉' : '保留' }}</button>
            </div>
          </div>
        </div>
      </template>
      <div class="mt-4 flex items-center gap-3 rounded-lg bg-gray-50 px-3 py-2 text-sm dark:bg-dark-800" data-testid="dispatch-lock">
        <span class="flex-1 text-gray-600 dark:text-dark-300">{{ lockedUntil ? `已锁定，${lockText(lockedUntil)} 前系统不再自动调整这个账号（所有分组和模型）` : '锁定后 24 小时内，系统不再自动压它的份额、也不暂停它；你设的权重（含零权重）照常生效' }}</span>
        <button type="button" class="btn btn-secondary btn-sm" :disabled="locking" @click="toggleLock">{{ lockedUntil ? '解除锁定' : '锁定 24 小时' }}</button>
      </div>
      <div class="mt-4 flex flex-wrap items-center gap-2">
        <input v-model="note" class="input min-w-0 flex-1" placeholder="备注（可不填）" />
        <label class="flex items-center gap-1.5 text-sm text-gray-600 dark:text-gray-300" title="人工设定是例外：到期后这条线路回到系统按真实流量算的自动权重">
          有效期
          <Select :model-value="expires" :options="EXPIRES.map((o) => ({ value: o.h, label: o.label }))" class="w-28" data-testid="dispatch-weight-expires" @update:model-value="setExpires" />
        </label>
      </div>
    </div>
    <template #footer>
      <div class="flex justify-end gap-3">
        <button
          v-if="!target?.groupId" type="button" class="btn btn-secondary mr-auto" :disabled="resetting || saving"
          title="把这个账号在所有分组的人工设定都恢复正常（包括已经解绑的分组留下的旧设置）"
          data-testid="dispatch-weight-reset" @click="resetAll"
        >全部恢复正常</button>
        <button type="button" class="btn btn-secondary" @click="close">取消</button>
        <button type="button" class="btn" :class="sheet?.danger ? 'btn-danger' : 'btn-primary'" :disabled="!sheet?.changed || saving" data-testid="dispatch-weight-save" @click="trySave">
          {{ sheet?.danger ? '仍然停掉' : '保存' }}
        </button>
      </div>
    </template>
  </BaseDialog>
  <ConfirmDialog
    :show="confirming" title="确认停掉" danger confirm-text="停掉，让这些请求失败"
    :message="dangerText" @confirm="save" @cancel="confirming = false"
  />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type Sheet, type SheetRow } from '../api'
import { pct, someNames } from './format'

export interface WeightTarget {
  accountId: number
  model?: string
  also?: string[]
  note?: string
  pauseAll?: boolean // 打开时就把所有分组设成暂停（「把这些模型从它身上挪走」）
  groupId?: number // 只调这一个分组（从分组页打开）：只显示这个分组，其他分组的设置原样不动
}

const props = defineProps<{ target: WeightTarget | null }>()
const emit = defineEmits<{ close: []; saved: [] }>()
const appStore = useAppStore()

const ALL = [{ k: 'pause', n: '全部零权重' }, { k: 'half', n: '全部减半' }, { k: 'normal', n: '全部正常' }] as const
const show = computed(() => !!props.target)
const sheet = ref<Sheet | null>(null)
const rows = ref<SheetRow[]>([])
const origin = ref<SheetRow[]>([]) // 打开弹层时每个分组的设置：用来判断哪个分组动过
const note = ref('')
// 人工设定默认 7 天后到期，回到自动权重；要一直有效得特意选
function setExpires(v: string | number | boolean | null) {
  const n = Number(v)
  expires.value = Number.isFinite(n) ? n : 168
}
const EXPIRES = [
  { h: 6, label: '6 小时' },
  { h: 24, label: '1 天' },
  { h: 72, label: '3 天' },
  { h: 168, label: '7 天' },
  { h: 720, label: '30 天' },
  { h: 0, label: '一直有效' }
]
const expires = ref(168)
const error = ref('')
const saving = ref(false)
const confirming = ref(false)
const lockedUntil = ref<string | undefined>()
const locking = ref(false)
const resetting = ref(false)
let seq = 0

const shown = computed(() => (sheet.value?.groups ?? []).filter((g) => !props.target?.groupId || g.group_id === props.target.groupId))

watch(
  () => props.target,
  async (t) => {
    sheet.value = null
    error.value = ''
    if (!t) return
    note.value = t.note ?? ''
    try {
      const s = await dispatchApi.sheet(t.accountId, t.model ?? '')
      lockedUntil.value = s.lock_until
      rows.value = s.groups.map((g) => ({ ...g.row }))
      origin.value = s.groups.map((g) => ({ ...g.row }))
      if (t.pauseAll || t.also?.length) {
        if (t.pauseAll) rows.value.forEach((r) => Object.assign(r, { mode: 'pause', hard: false }))
        sheet.value = s
        await preview()
      } else sheet.value = s
    } catch (e) {
      error.value = extractApiErrorMessage(e)
    }
  },
  { immediate: true }
)

const draft = (gid: number) => rows.value.find((r) => r.group_id === gid) ?? { group_id: gid, mode: 'normal' as const, pct: 0, hard: false }
const name = (id: number) => sheet.value?.names.accounts[String(id)] ?? `#${id}`
const minOf = (g: Sheet['groups'][number]) => Math.ceil(g.now.locked)
const maxOf = (g: Sheet['groups'][number]) => Math.floor(g.now.reach)
const fixed = (g: Sheet['groups'][number]) => maxOf(g) - minOf(g) < 1 // 它能接的都只有它在接：只能选停不停
const sliderVal = (g: Sheet['groups'][number]) => {
  const d = draft(g.group_id)
  return d.mode === 'pause' ? minOf(g) : Math.round(d.mode === 'normal' ? g.now.pct : d.pct)
}
const modeText = (d: SheetRow) => (d.mode === 'normal' ? '正常' : d.mode === 'pause' ? (d.hard ? '全停' : '零权重') : `权重 ${Math.round(d.pct)}%`)

function others(g: Sheet['groups'][number]) {
  return g.next.rows
    .filter((r) => r.account_id !== sheet.value?.account_id)
    .map((r) => ({ id: r.account_id, now: g.now.rows.find((x) => x.account_id === r.account_id)?.pct ?? 0, next: r.pct }))
    .filter((r) => r.now > 0.5 || r.next > 0.5)
}

function hint(g: Sheet['groups'][number]): string {
  if (g.only) return '这个分组只有它一个账号，调不动'
  const bits: string[] = []
  if (g.now.locked > 0.5) bits.push(`${someNames(g.now.alone)} 只有它在跑，最低 ${pct(Math.ceil(g.now.locked))}`)
  if (g.now.reach < 99.5) bits.push(`有的模型它不提供，最多 ${pct(Math.floor(g.now.reach))}`)
  return bits.join('；')
}

// 动过这个分组的设置，预计份额却和现在一样：提醒这项设置不起作用
function noEffect(g: Sheet['groups'][number]): boolean {
  const o = origin.value.find((r) => r.group_id === g.group_id)
  const d = draft(g.group_id)
  const touched = !o || o.mode !== d.mode || o.hard !== d.hard || (d.mode === 'share' && Math.abs(o.pct - d.pct) >= 0.5)
  return touched && !g.only && Math.abs(g.next.pct - g.now.pct) < 0.5
}

const dangerText = computed(() => {
  const dead = (sheet.value?.groups ?? []).filter((g) => g.next.dead.length).map((g) => `「${g.name}」的 ${someNames(g.next.dead)}`)
  return `保存后 ${dead.join('、')} 将没有账号可用，用户的这些请求会直接失败。确定要停掉吗？`
})

function req() {
  const t = props.target!
  return { account_id: t.accountId, model: t.model ?? '', also: t.also ?? [], rows: rows.value, note: note.value, expires_hours: expires.value }
}

async function preview() {
  const my = ++seq
  try {
    const s = await dispatchApi.sheetPreview(req())
    if (my === seq) sheet.value = s
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}

let timer: ReturnType<typeof setTimeout> | undefined
function onSlide(g: Sheet['groups'][number], ev: Event) {
  const el = ev.target as HTMLInputElement
  let v = Number(el.value)
  v = Math.max(minOf(g), Math.min(maxOf(g), v)) // 只有它能跑的部分挪不走；它不提供的模型给不到
  el.value = String(v)
  Object.assign(draft(g.group_id), { mode: 'share', pct: v, hard: false })
  clearTimeout(timer)
  timer = setTimeout(preview, 150)
}

function setMode(gid: number, mode: SheetRow['mode']) {
  Object.assign(draft(gid), { mode, hard: false })
  void preview()
}

function setHard(gid: number, hard: boolean) {
  draft(gid).hard = hard
  void preview()
}

function setAll(k: 'pause' | 'half' | 'normal') {
  for (const g of sheet.value?.groups ?? []) {
    const d = draft(g.group_id)
    if (k === 'half') {
      if (g.now.reach - g.now.locked > 0.5) Object.assign(d, { mode: 'share', pct: Math.max(g.now.locked, g.now.pct / 2) })
    } else Object.assign(d, { mode: k })
    d.hard = false
  }
  void preview()
}

const lockText = (iso: string) => new Date(iso).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false })

// 人工锁定是账号级的，点了立即生效，不跟「保存」绑在一起
async function toggleLock() {
  const t = props.target
  if (!t || locking.value) return
  const on = !lockedUntil.value
  locking.value = true
  try {
    await dispatchApi.lock(t.accountId, on)
    lockedUntil.value = on ? new Date(Date.now() + 24 * 3600 * 1000).toISOString() : undefined
    appStore.showSuccess(on ? '已锁定 24 小时，系统不再自动调整' : '已解除锁定')
    emit('saved')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    locking.value = false
  }
}

// 一次清掉这个账号的所有人工设定（含已经解绑的分组留下的旧设置，那些在弹层里看不到）
async function resetAll() {
  const t = props.target
  if (!t || resetting.value) return
  resetting.value = true
  try {
    const r = await dispatchApi.resetWeights(t.accountId)
    appStore.showSuccess(`已全部恢复正常（${r.reset} 条设定）`)
    emit('saved')
    emit('close')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    resetting.value = false
  }
}

function trySave() {  if (sheet.value?.danger) confirming.value = true
  else void save()
}

async function save() {
  confirming.value = false
  saving.value = true
  try {
    await dispatchApi.sheetSave(req())
    appStore.showSuccess('已保存')
    emit('saved')
    emit('close')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    saving.value = false
  }
}

function close() {
  confirming.value = false
  emit('close')
}
</script>
