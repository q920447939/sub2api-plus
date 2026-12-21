<!-- [plus] 检测详情：某个账号的某项检测，按模型列出最近的每一次（小方块可点），可标为误报、再测一次。
     新账号没有流量也能测：顶部可以输入任意模型名，也可以把「全部未检测」批量重复测几次；不能直连的账号提前说明原因。 -->
<template>
  <BaseDialog :show="!!target" :title="data?.item.name ?? '检测详情'" width="wide" @close="emit('close')">
    <div v-if="!data" class="py-12 text-center text-sm text-gray-400">{{ error || '加载中…' }}</div>
    <div v-else data-testid="dispatch-probe">
      <div class="-mt-2 text-sm text-gray-500">{{ data.account }} · {{ data.spec.name }}</div>

      <div class="mt-3 rounded-lg bg-gray-50 px-3 py-2.5 dark:bg-dark-800" data-testid="dispatch-probe-manual">
        <div class="flex flex-wrap items-center gap-2">
          <input v-model.trim="free" class="input w-full min-w-0 py-1.5 font-mono sm:w-64" placeholder="输入任意模型名，例如 gpt-5.2" data-testid="dispatch-probe-free" @keyup.enter="runFree" />
          <button type="button" class="btn btn-secondary btn-sm" :disabled="busy || !data.direct || !free" data-testid="dispatch-probe-free-run" @click="runFree">检测</button>
          <span class="flex-1" />
          <template v-if="data.untested.length">
            <span class="text-xs text-gray-500">每个测</span>
            <Select :model-value="repeat" :options="REPEAT_OPTIONS" size="sm" class="w-20" data-testid="dispatch-probe-repeat" @update:model-value="setRepeat" />
            <span class="text-xs text-gray-500">次</span>
            <button type="button" class="btn btn-secondary btn-sm" :disabled="busy || !data.direct" data-testid="dispatch-probe-batch" @click="runUntested">
              全部未检测 ×{{ data.untested.length }}
            </button>
          </template>
          <button v-if="picked.length" type="button" class="btn btn-primary btn-sm" :disabled="busy || !data.direct" data-testid="dispatch-probe-picked-run" @click="runPicked">
            检测选中 ×{{ picked.length }}
          </button>
        </div>
        <div v-if="!data.direct" class="mt-1.5 text-xs text-amber-600" data-testid="dispatch-probe-direct">不能手动检测：{{ data.direct_why }}</div>
        <div v-else-if="!data.models.length" class="mt-1.5 text-xs text-gray-500" data-testid="dispatch-probe-empty">
          还没有检测记录。<template v-if="data.untested.length">下面列出了账号声明 / 计划里选的模型，点一下选中，再点「检测选中」；也可以输入其他模型名。</template>
        </div>
      </div>

      <div v-if="!data.models.length && !data.untested.length" class="py-10 text-center text-sm text-gray-400">
        既没有检测记录，也没有可测的模型：先在账号上用模型映射声明这个账号支持哪些模型，或在检测计划里选上模型
      </div>

      <div v-if="data.models.length && !data.spec.gallery" class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-gray-500" data-testid="dispatch-probe-legend">
        <span class="inline-flex items-center gap-1.5"><i class="h-2.5 w-2.5 rounded-[3px] bg-primary-500" />通过</span>
        <span class="inline-flex items-center gap-1.5"><i class="h-2.5 w-2.5 rounded-[3px] bg-red-500" />未通过</span>
        <span class="inline-flex items-center gap-1.5"><i class="h-2.5 w-2.5 rounded-[3px] bg-amber-500" />请求出错（如欠费/超时，不计真伪）</span>
        <span class="inline-flex items-center gap-1.5"><i class="h-2.5 w-2.5 rounded-[3px] bg-gray-300 dark:bg-dark-500" />置信度不足/跳过</span>
      </div>

      <div v-for="m in data.models" :key="m.model" class="mt-4 border-t border-gray-100 pt-4 dark:border-dark-700">
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-mono text-sm font-semibold">{{ m.model }}</span>
          <Tag v-if="m.verdict" v-bind="verdictTag(m)" />
          <span class="ml-auto text-xs text-gray-500">{{ m.every ? everyText(m.every) : '没有定时检测' }}</span>
          <button v-if="canIgnore(m)" type="button" class="btn btn-secondary btn-sm" @click="toggleIgnore(m.model, !m.ignore)">{{ m.ignore ? '取消误报' : '标为误报' }}</button>
          <button type="button" class="btn btn-secondary btn-sm" :disabled="busy || !data.direct" data-testid="dispatch-probe-retest" @click="retest([m.model])">再测一次</button>
        </div>
        <div v-if="m.verdict" class="mt-1 text-xs text-gray-500">{{ m.verdict.long }}<template v-if="m.ignore">；{{ m.ignore.operator || '有人' }} 在 {{ dt(m.ignore.created_at) }} 把之前的未通过标为误报</template></div>
        <div class="mt-2 flex flex-wrap gap-1">
          <button
            v-for="r in m.runs" :key="r.id" type="button" class="h-4 w-4 rounded-[5px]"
            :class="[DOT_CLASS[r.outcome] ?? 'bg-gray-300', sel[m.model] === r.id ? 'ring-2 ring-gray-800 ring-offset-2 dark:ring-white' : '']"
            :title="`${dt(r.queued_at)} · ${outcomeOf(data.spec, r.outcome).label}\n${r.error || r.summary}`" @click="sel[m.model] = r.id"
          />
        </div>
        <RunCard v-if="current(m)" :run="current(m)!" :spec="data.spec" class="mt-3" @open="emit('openRun', $event)" />
      </div>

      <template v-if="data.untested.length">
        <div class="mt-5 flex flex-wrap items-baseline gap-x-2 text-xs text-gray-400">
          没测过的模型
          <span class="text-gray-300 dark:text-dark-600">·</span>
          <span>点一下选中（可多选），再点上面的「检测选中」；带「声明」的是模型映射里写的，带「计划」的是检测计划里选的</span>
        </div>
        <div class="mt-2 flex flex-wrap gap-1.5" data-testid="dispatch-probe-untested-list">
          <button
            v-for="m in data.untested" :key="m.model" type="button"
            class="rounded-lg px-3 py-1 font-mono text-xs disabled:opacity-50"
            :class="[picked.includes(m.model) ? 'bg-primary-600 text-white hover:bg-primary-700' : 'bg-gray-100 hover:bg-gray-200 dark:bg-dark-700 dark:hover:bg-dark-600', !m.supports && !picked.includes(m.model) ? 'text-amber-700 dark:text-amber-300' : '']"
            :title="m.supports ? `${SOURCE_TEXT[m.source]}；点一下选中，再点「检测选中」` : `${SOURCE_TEXT[m.source]}；账号自己没声明支持这个模型，测了大概率失败。点一下选中，再点「检测选中」`"
            :disabled="busy || !data.direct" data-testid="dispatch-probe-untested" @click="togglePick(m.model)"
          >{{ m.model }}<span class="ml-1 text-[10px]" :class="picked.includes(m.model) ? 'text-white/70' : 'text-gray-400'">{{ SOURCE_TEXT[m.source] }}</span></button>
        </div>
      </template>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { reactive, ref, watch } from 'vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Select from '@/components/common/Select.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi, type ProbeSheet } from '../api'
import { DOT_CLASS, dt, everyText, outcomeOf } from './format'
import RunCard from './RunCard.vue'
import Tag from './Tag.vue'

const props = defineProps<{ target: { accountId: number; itemId: number; model?: string } | null }>()
const emit = defineEmits<{ close: []; changed: []; openRun: [id: number] }>()
const appStore = useAppStore()
const data = ref<ProbeSheet | null>(null)
const error = ref('')
const busy = ref(false)
const sel = reactive<Record<string, number>>({})
const free = ref('')
const repeat = ref(1)
// 未检测模型：先选中再点「检测选中」，点一下就发请求容易被误触
const picked = ref<string[]>([])
function togglePick(model: string) {
  picked.value = picked.value.includes(model) ? picked.value.filter((m) => m !== model) : [...picked.value, model]
}
async function runPicked() {
  const models = [...picked.value]
  const ok = await retest(models)
  if (!ok) return
  picked.value = []
  void load()
  emit('changed')
}
const REPEAT_OPTIONS = [1, 2, 3, 4, 5].map((n) => ({ value: n, label: String(n) }))
function setRepeat(v: string | number | boolean | null) {
  const n = Number(v)
  repeat.value = n >= 1 && n <= 5 ? n : 1
}

const SOURCE_TEXT: Record<string, string> = { declared: '声明', planned: '计划', traffic: '有流量' }

async function load() {
  const t = props.target
  if (!t) return
  try {
    const d = await dispatchApi.probe(t.accountId, t.itemId)
    // 点进来的那个模型排第一
    if (t.model) d.models.sort((a, b) => Number(b.model === t.model) - Number(a.model === t.model))
    data.value = d
  } catch (e) {
    error.value = extractApiErrorMessage(e)
  }
}
watch(
  () => props.target,
  () => {
    data.value = null
    error.value = ''
    free.value = ''
    repeat.value = 1
    picked.value = []
    Object.keys(sel).forEach((k) => delete sel[k])
    void load()
  },
  { immediate: true }
)

type M = ProbeSheet['models'][number]
const current = (m: M) => m.runs.find((r) => r.id === sel[m.model]) ?? m.runs[m.runs.length - 1]
const canIgnore = (m: M) => !!m.ignore || m.verdict?.level === 'bad'

function verdictTag(m: M): { text: string; tone: 'green' | 'oamber' | 'gray' | 'red' } {
  const v = m.verdict!
  if (v.level === 'bad') return { text: '未通过', tone: data.value?.spec.identity ? 'red' : 'oamber' }
  if (v.level === 'ok') return { text: v.ignored ? '通过（有误报）' : '通过', tone: 'green' }
  if (v.level === 'fault') return { text: '测不了', tone: 'red' }
  if (v.level === 'info') return { text: v.short, tone: 'gray' }
  return { text: '数据不足', tone: 'gray' }
}

function runFree() {
  if (!free.value) return
  void retest([free.value])
  free.value = ''
}

async function runUntested() {
  // 结果由 retest 自己提示；失败（不能直连 / 接口报错）时不再假装成功、也不刷新
  const ok = await retest([], repeat.value, true)
  if (!ok) return
  // 批量测的是「未检测的」：结果出来之前不再列出这些模型，等刷新
  void load()
  emit('changed')
}

// 返回是否真的排上了：不能直连 / 接口报错时为 false（调用方据此决定要不要刷新和提示成功）
async function retest(models: string[], times = 1, only = false): Promise<boolean> {
  const t = props.target!
  busy.value = true
  try {
    const r = await dispatchApi.retest(t.accountId, t.itemId, models, times, only)
    if (r.blocked) {
      appStore.showError(`不能手动检测：${r.direct_why}`)
      return false
    }
    const names = r.models.length > 3 ? `${r.models.slice(0, 3).join('、')} 等 ${r.models.length} 个` : r.models.join('、')
    if (r.queued > 0) appStore.showSuccess(`已开始检测 ${names}${times > 1 ? `，每个 ${times} 次` : ''}，结果出来后显示在这里`)
    else appStore.showSuccess('已经在排队了，等这一轮出结果')
    if (r.skipped > 0) appStore.showSuccess(`另有 ${r.skipped} 个已经在排队，跳过了`)
    return true
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
    return false
  } finally {
    busy.value = false
  }
}

async function toggleIgnore(model: string, on: boolean) {
  const t = props.target!
  try {
    await dispatchApi.ignore(t.accountId, t.itemId, model, on)
    appStore.showSuccess(on ? '已标为误报' : '已取消误报')
    await load()
    emit('changed')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}
</script>
