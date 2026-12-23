<template>
  <section class="card min-w-0 space-y-3 px-4 py-4 text-sm text-gray-900 [overflow-wrap:anywhere] dark:text-gray-100 sm:px-5" data-testid="dispatch-incidents">
    <div class="flex flex-wrap items-center gap-3">
      <h2 class="font-semibold">{{ label('heading') }}</h2>
      <Select v-if="!accountId" size="sm" :model-value="platform" :options="platformOptions" :aria-label="label('platform')"
              class="w-44 max-w-full" data-testid="incident-platform" @update:model-value="emit('platform', String($event ?? ''))" />
      <span class="text-xs tabular-nums text-gray-600 dark:text-dark-300" data-testid="incident-count">
        {{ label(mode === 'history' ? 'loaded' : 'count', { n: filtered.length }) }}
      </span>
      <router-link v-if="!accountId" class="ml-auto text-xs font-medium text-primary-600 hover:underline dark:text-primary-400" :to="DISPATCH_BASE + '/board'">
        {{ label('board') }} →
      </router-link>
    </div>
    <div class="inline-flex flex-wrap rounded-lg bg-gray-100 p-0.5 dark:bg-dark-800" role="group" :aria-label="label('heading')">
      <button v-for="tab in tabs" :key="tab" type="button" class="rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors"
              :class="mode === tab ? 'bg-white text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white' : 'text-gray-600 hover:text-gray-900 dark:text-dark-300 dark:hover:text-white'"
              :aria-pressed="mode === tab" :data-testid="'incident-tab-' + tab" @click="changeTab(tab)">
        {{ label(tab) }}<span v-if="tab !== 'history'" class="ml-1.5 tabular-nums">{{ lists[tab].length }}</span>
      </button>
    </div>
    <p v-if="feedback" role="status" class="text-xs" :class="feedback.startsWith('done_') ? 'text-emerald-600 dark:text-emerald-400' : 'text-red-600 dark:text-red-400'">{{ label(feedback) }}</p>
    <p v-if="!shown.length && !historyBusy && !historyFailed" class="py-4 text-center text-gray-500 dark:text-dark-300">{{ label('empty') }}</p>
    <article v-for="{ x, name, extra } in shown" :key="x.id" class="border-t border-gray-100 pt-3 dark:border-dark-700" data-testid="incident">
      <button type="button" class="flex w-full min-w-0 flex-col gap-1.5 rounded-md text-left focus-visible:ring-2 focus-visible:ring-primary-500"
              :aria-expanded="selected === x.id" data-testid="incident-summary" @click="toggle(x)">
        <span class="flex w-full flex-wrap items-center gap-2">
          <Tag :text="x.priority" :tone="x.closed_at ? 'gray' : x.priority === 'P0' ? 'red' : x.priority === 'P1' ? 'amber' : 'gray'" />
          <strong class="min-w-0 font-semibold">{{ name }}</strong>
          <span v-if="extra" class="min-w-0 text-xs text-gray-500 dark:text-dark-300">{{ extra }}</span>
          <span class="ml-auto inline-flex items-center gap-1 text-xs text-primary-600 dark:text-primary-400">
            {{ label(selected === x.id ? 'collapse' : 'details') }}
            <Icon name="chevronDown" size="sm" :class="{ 'rotate-180': selected === x.id }" />
          </span>
        </span>
        <span class="flex w-full flex-wrap items-center gap-x-2 gap-y-1 text-xs">
          <span class="font-medium">{{ title(x) }}</span>
          <Tag :text="state(x)" :tone="x.status === 'resolved' && state(x) === label('resolved') ? 'green' : x.status === 'verifying' ? 'tint' : 'gray'" />
          <span v-if="x.members.length > 1 && x.scope_type === 'site'" class="text-gray-600 dark:text-dark-300">{{ counts(x, platform) }}</span>
          <span v-else-if="x.platform || x.members.length" class="text-gray-500 dark:text-dark-300">{{ platformText(x.scope_type === 'site' ? x.members[0]?.platform || x.platform : x.platform) }}</span>
          <span v-if="x.priority !== 'P3' && (!x.closed_at || x.acknowledged_at)" class="text-gray-600 dark:text-dark-300">{{ seen(x) }}</span>
          <span v-if="x.snooze_until">{{ label('until', { time: dt(x.snooze_until) }) }}</span>
          <span class="ml-auto text-gray-500 dark:text-dark-300">{{ label(x.closed_at ? 'closed' : 'observed') }} {{ dt(x.closed_at || x.observed_at) }}</span>
        </span>
        <span class="text-xs leading-5 text-gray-600 dark:text-dark-300">{{ advice(x) }}</span>
        <span v-if="x.type_code === 'LANE_DEAD' && (x.evidence.fail_24h || x.evidence.ok_24h || x.evidence.latest_sample)" class="text-xs text-gray-500 dark:text-dark-300">
          {{ label('laneTraffic', { ok: x.evidence.ok_24h || 0, fail: x.evidence.fail_24h || 0 }) }}<span v-if="x.evidence.latest_sample"> · {{ label('laneLatest', { time: dt(x.evidence.latest_sample) }) }}</span>
        </span>
        <span v-if="x.type_code === 'SUCCESS_RATE_LOW'" class="text-xs text-gray-500 dark:text-dark-300">
          {{ rateText(x) }} · {{ label('background', { ok: x.evidence.ok_24h || 0, fail: x.evidence.fail_24h || 0 }) }}
        </span>
      </button>
      <div v-if="selected === x.id" class="mt-3 min-w-0 space-y-3 rounded-lg bg-gray-50 p-3 text-xs leading-5 dark:bg-dark-900">
        <p class="text-gray-600 dark:text-dark-300">
          {{ label('incidentId', { id: x.id }) }} · {{ label('first') }} {{ dt(x.first_at) }} · {{ label('last') }} {{ dt(x.last_abnormal_at) }}
          <span v-if="x.verify_at && x.type_code === 'SUCCESS_RATE_LOW'"> · {{ label('started') }} {{ dt(x.verify_at) }}</span>
          <span v-if="x.close_reason && x.status === 'dismissed'"> · {{ label(x.close_reason) }}</span>
          <span v-if="x.recurrence_of"> · {{ label('previous', { id: x.recurrence_of }) }}</span>
          <span v-if="x.cause_id"> · {{ label('cause', { id: x.cause_id }) }}</span>
          <span v-if="x.acknowledged_at"> · {{ label('acknowledged') }} {{ dt(x.acknowledged_at) }}</span>
        </p>
        <p v-if="x.type_code === 'SUCCESS_RATE_LOW'">
          {{ label('rateRule') }} {{ basisText(x) }}
          <span v-if="x.evidence.min_samples"> · {{ label('minimum', { n: x.evidence.min_samples }) }}</span>
        </p>
        <p v-if="x.evidence.plan_id">
          {{ label('plan', { id: x.evidence.plan_id, model: displayName(x.evidence.model, 'model'), n: x.evidence.interval_minutes }) }}
          <span v-if="x.evidence.count"> · {{ label('failCount', { n: x.evidence.count }) }}</span>
        </p>
        <p v-if="x.type_code === 'KEY_INVALID' || x.evidence.plan_id">{{ label('observed') }} {{ dt(x.evidence.source_at) }}</p>
        <p v-if="x.type_code === 'REPEAT_PAUSE'">{{ label('pauses', { n: x.evidence.count }) }}</p>
        <router-link v-if="x.evidence.group_id" class="text-primary-600 dark:text-primary-400" :to="DISPATCH_BASE + '/group/' + x.evidence.group_id">{{ label('groupLink') }} →</router-link>
        <div v-if="x.members.length" class="max-h-64 space-y-2 overflow-y-auto" data-testid="incident-members" tabindex="0">
          <div v-for="m in orderedMembers(x, platform)" :key="m.account_id" class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <router-link class="min-w-0 font-medium text-primary-600 hover:underline dark:text-primary-400" :to="DISPATCH_BASE + '/account/' + m.account_id">
              {{ accountName(names, m.account_id, x.scope_key) }} →
            </router-link>
            <span v-if="displayName(names.accounts[String(m.account_id)], 'account', x.scope_key)">#{{ m.account_id }}</span>
            <span v-if="m.platform">{{ platformText(m.platform) }}</span>
            <span v-if="m.released_at">{{ label(m.release_reason || 'released') }} {{ dt(m.released_at) }}</span>
            <template v-else>
              <span>{{ !x.closed_at && x.type_code === 'BALANCE_LOW' ? balanceState(m) : state(x) }}</span>
              <span class="text-gray-500 dark:text-dark-300">{{ label('joined') }} {{ dt(m.joined_at) }}</span>
            </template>
            <template v-if="x.type_code === 'BALANCE_LOW'">
              <span v-if="x.closed_at || m.result === 'unknown' || m.released_at">{{ label('prior') }}</span>
              <span v-if="m.evidence.balance != null">{{ money(m.evidence.balance) }}</span>
              <span v-if="m.evidence.unlimited">{{ label('unlimited') }}</span>
              <span v-if="m.evidence.hours_left != null">{{ label('remaining', { n: +m.evidence.hours_left.toFixed(1) }) }}</span>
              <span v-if="m.evidence.reading_at">{{ label('reading') }} {{ dt(m.evidence.reading_at) }}</span>
              <span v-if="!x.closed_at && !m.released_at && m.result === 'abnormal' && m.evidence.blocked" class="text-red-600 dark:text-red-400">
                {{ label('restricted') }} {{ dt(m.evidence.gate_at) }}
              </span>
            </template>
          </div>
        </div>
        <div v-if="!x.closed_at && x.priority !== 'P3'" class="space-y-2 border-t border-gray-200 pt-3 dark:border-dark-700">
          <p class="font-medium">{{ scopeEffect(x) }}</p>
          <p v-if="x.status === 'open'">{{ label('effect_acknowledge') }}</p>
          <div class="flex flex-wrap items-center gap-2">
            <button v-if="x.status === 'open'" class="btn btn-primary btn-sm" type="button" :disabled="actionDisabled(x)" data-testid="incident-ack" @click="ask(x, 'acknowledge')">{{ label('acknowledge') }}</button>
            <button v-if="needsAction(x)" class="btn btn-secondary btn-sm" type="button" :disabled="actionDisabled(x)" data-testid="incident-snooze" @click="ask(x, 'snooze')">{{ label('snooze') }}</button>
            <button v-if="x.snooze_until" class="btn btn-secondary btn-sm" type="button" :disabled="actionDisabled(x)" @click="ask(x, 'unsnooze')">{{ label('unsnooze') }}</button>
            <Select v-model="reason" size="sm" :options="reasons" :aria-label="label('reason')" :placeholder="label('reason')" class="w-48 max-w-full" data-testid="incident-reason" />
            <button class="btn btn-secondary btn-sm" type="button" :disabled="actionDisabled(x) || !reason" data-testid="incident-dismiss" @click="ask(x, 'dismiss')">{{ label('dismiss') }}</button>
          </div>
          <p v-if="x.type_code === 'BALANCE_LOW' || x.type_code === 'KEY_INVALID'" class="text-gray-600 dark:text-dark-300">{{ label(x.type_code === 'KEY_INVALID' ? 'keyAccountOnly' : 'accountOnly') }}</p>
        </div>
        <h3 class="font-semibold">{{ label('timeline') }}</h3>
        <div v-if="events.length" class="max-h-80 space-y-2 overflow-y-auto" tabindex="0">
          <div v-for="e in events" :key="e.id" class="flex flex-wrap gap-x-2 gap-y-1" data-testid="incident-event">
            <time>{{ dt(e.at) }}</time><strong>{{ actionText(e.action) }}</strong>
            <span v-if="e.before">{{ e.before.priority }} {{ state(e.before) }} →</span>
            <span>{{ e.after.priority }} {{ state(e.after) }}</span>
            <span v-if="e.account_id">{{ accountName(names, e.account_id, x.scope_key) }}</span>
            <span>{{ actorText(e) }}</span>
            <span v-if="e.after.type_code === 'BALANCE_LOW'">{{ counts(e.after) }}</span>
            <span v-if="e.after.type_code === 'SUCCESS_RATE_LOW'">{{ rateText(e.after) }}</span>
          </div>
        </div>
        <IncidentPager timeline :count="events.length" :more="moreEvents" :busy="eventBusy" :failed="eventFailed" @next="timeline.next" />
      </div>
    </article>
    <button v-if="mode !== 'history' && filtered.length > 5" type="button" class="btn btn-secondary btn-sm w-full" @click="expand">
      {{ expanded ? label('collapse') : label('expand', { n: filtered.length }) }}
    </button>
    <IncidentPager v-if="mode === 'history'" :count="past.length" :more="moreHistory" :busy="historyBusy" :failed="historyFailed" @next="history.next" />
    <ConfirmDialog :show="!!pending" :title="pending ? label(pending.action) : ''" :message="pending ? label('effect_' + pending.action) : ''"
                   :confirm-text="pending ? label(pending.action) : ''" :cancel-text="label('cancel')" :danger="pending?.action === 'dismiss'"
                   @cancel="pending = null" @confirm="confirm">
      <div v-if="pending" class="space-y-2 text-sm [overflow-wrap:anywhere]">
        <p class="font-medium">{{ subject(pending.x, names, platform).name }} · {{ title(pending.x) }}</p>
        <p v-if="pending.x.scope_type === 'site' && pending.x.members.length > 1">{{ counts(pending.x, platform) }}</p>
        <p>{{ scopeEffect(pending.x) }}</p>
        <p v-if="pending.reason">{{ label(pending.reason) }}</p>
      </div>
    </ConfirmDialog>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import Icon from '@/components/icons/Icon.vue'
import { dispatchApi, type Incident, type IncidentEvent, type NameMap } from '../api'
import { DISPATCH_BASE } from '../routes'
import { dt } from './format'
import { usd } from './billingText'
import { balanceProblem, displayName, matchesPlatform, needsAction, orderedMembers, useIncidentText } from './incidents'
import { incidentCursor } from './incidentCursor'
import IncidentPager from './IncidentPager.vue'
import Tag from './Tag.vue'

const props = withDefaults(defineProps<{ items: Incident[]; names: NameMap; accountId?: number; platform?: string; platforms?: string[] }>(), { platform: '' })
const emit = defineEmits<{ changed: []; platform: [value: string] }>()
const { locale } = useI18n()
const { label, actorText, seen, actionText, state, title, advice, counts, rateText, basisText, platformText, subject, accountName } = useIncidentText()
const tabs = ['current', 'paused', 'checking', 'tips', 'history'] as const
type Tab = typeof tabs[number]
type Action = 'acknowledge' | 'dismiss' | 'snooze' | 'unsnooze'
const mode = ref<Tab>('current')
const selected = ref(0)
const expanded = ref(false)
const actionBusy = ref(false)
// The response can arrive before the parent refresh. Never resubmit that version.
const committed = ref(new Map<number, number>())
const actionDisabled = (x: Incident) => actionBusy.value || committed.value.get(x.id) === x.version
const feedback = ref('')
const reason = ref('')
const pending = shallowRef<{ action: Action; x: Incident; reason?: string } | null>(null)
const reasons = computed(() => ['false_positive', 'no_action', 'duplicate'].map(value => ({ value, label: label(value) })))
const platformOptions = computed(() => {
  const values = new Set(['', ...(props.platforms ?? [])])
  for (const x of props.items) {
    if (x.scope_type === 'site') x.members.forEach(m => { if (m.platform) values.add(m.platform) })
    else if (x.platform) values.add(x.platform)
  }
  values.add(props.platform)
  return [...values].map(value => ({ value, label: platformText(value) }))
})
const history = incidentCursor<Incident>(before => dispatchApi.incidents(props.accountId, before, props.platform || undefined))
const timeline = incidentCursor<IncidentEvent>(async before => {
  const page = await dispatchApi.incident(selected.value, before)
  return { items: page.events, has_more: page.has_more }
})
const { rows: past, busy: historyBusy, failed: historyFailed, more: moreHistory } = history
const { rows: events, busy: eventBusy, failed: eventFailed, more: moreEvents } = timeline
const lists = computed(() => {
  const items = props.items.filter(x => matchesPlatform(x, props.platform))
  return {
    current: items.filter(needsAction),
    paused: items.filter(x => x.status === 'snoozed' && x.priority !== 'P3'),
    checking: items.filter(x => x.status === 'verifying'),
    tips: items.filter(x => x.priority === 'P3'),
    history: past.value
  }
})
const filtered = computed(() => lists.value[mode.value])
const shown = computed(() => (expanded.value || mode.value === 'history' ? filtered.value : filtered.value.slice(0, 5))
  .map(x => ({ x, ...subject(x, props.names, props.platform) })))
const money = (v: number) => locale.value.startsWith('zh') ? usd(v) : '$' + v.toFixed(2)
function balanceState(m: Incident['members'][number]) {
  return label(m.result === 'unknown' ? 'waiting' : balanceProblem(m) ? 'emptyBalance' : 'BALANCE_LOW')
}
function scopeEffect(x: Incident) {
  return x.members.length > 1 ? label('whole', { n: x.members.length }) : label('single')
}
function resetDetail() {
  timeline.reset()
  selected.value = 0
  reason.value = ''
  pending.value = null
}
function resetList() {
  resetDetail()
  history.reset()
  feedback.value = ''
  expanded.value = false
  if (mode.value === 'history') void history.refresh()
}
function changeTab(tab: Tab) {
  if (tab === mode.value) return
  mode.value = tab
  resetList()
}
watch([() => props.accountId, () => props.platform], ([id], [oldId]) => {
  if (id !== oldId) mode.value = 'current'
  resetList()
})
watch(() => props.items, () => {
  for (const [id, version] of committed.value) {
    if (!props.items.some(x => x.id === id && x.version === version)) committed.value.delete(id)
  }
  if (mode.value === 'history') void history.refresh()
  if (!selected.value) return
  const index = filtered.value.findIndex(x => x.id === selected.value)
  if (pending.value && filtered.value[index]?.version !== pending.value.x.version) {
    pending.value = null
    feedback.value = 'conflict'
  }
  if (index < 0) return resetDetail()
  if (index >= 5) expanded.value = true
  void timeline.refresh()
})
function expand() {
  expanded.value = !expanded.value
  if (!expanded.value && filtered.value.findIndex(x => x.id === selected.value) >= 5) resetDetail()
}
function toggle(x: Incident) {
  const open = selected.value !== x.id
  resetDetail()
  feedback.value = ''
  if (open) {
    selected.value = x.id
    void timeline.refresh()
  }
}
function ask(x: Incident, action: Action) {
  if (actionBusy.value || pending.value || committed.value.get(x.id) === x.version) return
  pending.value = { action, x, reason: action === 'dismiss' ? reason.value : undefined }
}
async function confirm() {
  const request = pending.value
  if (!request || actionBusy.value) return
  pending.value = null
  const { action, x } = request
  if (filtered.value.find(row => row.id === x.id)?.version !== x.version) {
    feedback.value = 'conflict'
    return
  }
  actionBusy.value = true
  feedback.value = ''
  try {
    await dispatchApi.incidentAction(x.id, x.version, action, request.reason)
    committed.value.set(x.id, x.version)
    if (selected.value === x.id) {
      resetDetail()
      feedback.value = 'done_' + action
    }
  } catch (e) {
    const err = e as { status?: number; response?: { status?: number } }
    if (selected.value === x.id) feedback.value = (err?.response?.status ?? err?.status) === 409 ? 'conflict' : 'actionError'
  } finally {
    actionBusy.value = false
    emit('changed')
  }
}
</script>
