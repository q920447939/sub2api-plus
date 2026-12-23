import { useI18n } from 'vue-i18n'
import type { Incident, IncidentHint, NameMap } from '../api'
import { platformName } from './format'

type Member = Incident['members'][number]
type Actor = { actor_id?: number; actor_name?: string }
export const needsAction = (x: Incident) => x.priority !== 'P3' && (x.status === 'open' || x.status === 'acknowledged')
export function matchesPlatform(x: Incident, platform: string, history = false) {
  if (!platform) return true
  if (x.scope_type !== 'site') return x.platform === platform
  return x.members.some(m => m.platform === platform && (history || !m.released_at))
}
export function balanceProblem(m: Member) {
  return m.evidence.blocked || m.priority === 'P0' || (m.evidence.balance != null && m.evidence.balance <= 0)
}
function rank(m: Member) {
  return m.released_at ? 2 : m.result === 'unknown' ? 1 : 0
}
export function orderedMembers(x: Incident, platform = '') {
  return [...x.members].sort((a, b) => rank(a) - rank(b) ||
    Number(b.platform === platform) - Number(a.platform === platform) || a.account_id - b.account_id)
}

// Display names only. Never derive an operator-facing label from a URL or a
// scope key. Prefer an ID over showing a credential accidentally pasted as a name.
type LabelSource = 'text' | 'account' | 'group' | 'model' | 'operator'
const credentialLike = /(?:(?:sk|rk|pk|key|token|bearer|secret|password|api[_-]?key)[-_: =]+[a-z0-9_-]{6,}|(?=[a-z0-9_+/=-]*\d)[a-z0-9_+/=-]{32,}|eyJ[\w-]+\.[\w-]+\.)/iu
const directoryEmail = /^[\w.+-]+@[\w-]+(?:\.[\w-]+)+$/u
const dotted = /[\w.-]+\.[a-z]{2,}(?:\b|\/)/iu
// Known host suffixes are not directory labels. Do not classify every short
// suffix as a host: e.g. "claude.pro" and "team.qa" are business names.
const hostSuffix = /\.(?:com|net|org|edu|gov|mil|int|biz|dev|app|xyz|top|ink|fun|icu|one|run|win|io|ai|co|me|cc|tv|gg|to|sh|so|ly|is|im|in|cn|hk|tw|jp|kr|sg|us|uk|au|ca|de|fr|it|nl|ru|eu|br|test|example|invalid|localhost|local|internal|cloud|info|online|site|tech|shop|live|network|systems|world|space|work|asia|name|link|host|digital|tools|email|agency|store|services)(?![\w-])/iu
const modelID = /^(?:(?:us|eu|apac|global|au|jp)\.)?(?:anthropic|amazon|meta|mistral|cohere|ai21|deepseek|openai|qwen|google|nova)\.[\w.-]*\d[\w.:-]*$/iu

// Account names already come from the authorized directory. Never treat
// arbitrary text or an operator's contact information as an account name.
export function displayName(raw?: string, source: LabelSource = 'text', siteKey = '') {
  const name = raw?.trim() ?? ''
  const value = name.normalize('NFKC')
  if (!name || /[\p{Cc}\p{Cf}]|:\/\/|\/\/|www\.|^mailto:|(?:\d{1,3}\.){3}\d{1,3}/iu.test(value) || credentialLike.test(value)) return ''
  const host = /^https?:\/\/(\[[^\]]+\]|[^/:]+)/i.exec(siteKey)?.[1]
  if (host && value.toLowerCase().includes(host.toLowerCase())) return ''
  if (value.includes('@')) return source === 'account' && directoryEmail.test(value) ? name : ''
  if (!dotted.test(value)) return name
  if (source === 'model') {
    // Custom model IDs can be versioned without a Bedrock provider prefix.
    const versioned = /^[\w.-]+[.-]v?\d+(?:[.:]\d+)*$/iu.test(value)
    return modelID.test(value) || versioned ? name : ''
  }
  if (source === 'text' || hostSuffix.test(value)) return ''
  if (source === 'operator') {
    return /^[\p{L}\d_-]+\.[\p{L}\d_-]+$/u.test(value) && !/\.[a-z]{2,3}$/i.test(value) ? name : ''
  }
  // Only account and group directory labels can contain multi-part IDs and
  // spaces. Keep rejecting host:port, paths and other URL punctuation.
  return value.split(/ +/).every(part => /^[\p{L}\d_-]+(?:\.[\p{L}\d_-]+)*$/u.test(part)) ? name : ''
}
const generic = /^(?:default|region|plan|east|west|north|south|production|provider|service|standard|premium|personal|business|normal|user|public|private|server|china|global|official|国内|中国|北美|香港|美国|日本|欧洲|新加坡|官方|主用|中转站|上游账号|测试账号|备用账号|默认账号|公共|公共账号|api|openai|chatgpt|claude|anthropic|gpt|gemini|google|pro|plus|test|prod|account|group|team|key|site|default|shared|main|backup|new|pool|账号|账户|分组|上游|接口|默认|通用|测试|备用|主站|站点|线路|渠道|平台|正式|生产|海外|节点|中转|服务|专线|额度|余额|共享|充值|会员|普通|高级|标准|模型|密钥|供应商|[一二三四五六七八九十]+)$/iu
// Whole words, including names embedded between a region and a sequence
// number. A common prefix is also useful for Chinese names without separators.
export function commonName(names: string[]) {
  if (names.length < 2 || names.some(n => !n || n.normalize('NFKC').includes('@') || !displayName(n, 'account'))) return ''
  const tokens = names.map(n => n.normalize('NFKC').match(/[\p{Script=Han}]+|[a-zA-Z]+/gu) ?? [])
  const candidates = new Set<string>(tokens[0])
  for (const word of tokens[0]) {
    if (!/\p{Script=Han}/u.test(word)) continue
    // Only consider the longest shared prefix. Shortening a generic word
    // until it no longer matches the exclusion list invents false names.
    let prefix = word.slice(0, 24)
    while (prefix.length >= 2 && !tokens.every(ws => ws.some(w => w.startsWith(prefix)))) prefix = prefix.slice(0, -1)
    if (prefix.length >= 2) candidates.add(prefix)
  }
  return [...candidates].filter(word => !generic.test(word) && (/^\p{Script=Han}{2,}$/u.test(word) || word.length >= 4) &&
    tokens.every(ws => ws.some(w => w.toLowerCase() === word.toLowerCase() ||
      (/\p{Script=Han}/u.test(word) && w.startsWith(word)))))
    .sort((a, b) => b.length - a.length)[0] ?? ''
}

const reasons: Record<string, string> = {
  鉴权失败: 'auth', 余额不足: 'emptyBalance', '上游拒绝（403）': 'forbidden', 限流: 'limit',
  超时: 'timeout', 连接中断: 'network', 内容安全拦截: 'security', '上游 5xx': 'server', 上游报错: 'server', 无可用账号: 'none'
}
const basis: Record<string, string> = {
  'dispatch.rules.min_sample': 'dispatchRule', 'channel.rules.min_sample': 'channelRule',
  'default.min_sample': 'defaultRule', unavailable: 'unavailable'
}
const actions = new Set(['opened', 'acknowledge', 'snooze', 'unsnooze', 'dismiss', 'expired', 'cleared', 'resolved',
  'verifying', 'verification_reset', 'escalated', 'deescalated', 'observation_changed', 'members_changed',
  'cause_changed', 'out_of_scope', 'superseded', 'imported_snooze'])

export function useIncidentText() {
  const { t, te, locale } = useI18n()
  function label(key: string, params: Record<string, unknown> = {}) {
    const singular = locale.value.startsWith('en') && params.n === 1 && ['count', 'events', 'loaded', 'others', 'blockedCount'].includes(key)
    const path = 'plus.incidents.' + key + (singular ? 'One' : '')
    return te(path) ? t(path, params) : t('plus.incidents.event')
  }
  function platformText(p: string) {
    return !p ? label('all') : p === 'composite' ? t('plus.dispatchDiag.compositePlatform') : platformName(p)
  }
  function accountName(names: NameMap, id: number, siteKey = '') {
    return displayName(names.accounts[String(id)], 'account', siteKey) || label('account', { id })
  }
  function subject(x: Incident, names: NameMap, platform = '') {
    if (x.evidence.group_id) {
      const id = x.evidence.group_id
      const group = displayName(names.groups[String(id)], 'group') || label('group', { id })
      return { name: group, extra: displayName(x.evidence.model, 'model') }
    }
    const members = orderedMembers(x, platform)
    const first = members[0]
    if (!first) return { name: label(x.scope_type === 'site' ? 'site' : 'route'), extra: '' }
    const example = accountName(names, first.account_id, x.scope_key)
    if (members.length === 1) return { name: example, extra: '' }
    const allNames = members.map(m => displayName(names.accounts[String(m.account_id)], 'account', x.scope_key))
    const common = commonName(allNames)
    if (allNames.every(n => n === example)) return { name: example, extra: label('accounts', { n: members.length }) }
    return common
      ? { name: common, extra: example + ' · ' + label('accounts', { n: members.length }) }
      : { name: example, extra: label('others', { n: members.length - 1 }) }
  }
  function actorText(e: Actor) {
    if (!e.actor_id) return label('system')
    const name = displayName(e.actor_name, 'operator')
    return label('operator') + ' ' + (name && name.length <= 64 ? name + ' ' : '') + '#' + e.actor_id
  }
  function seen(x: Incident) {
    if (!x.acknowledged_at && x.status !== 'acknowledged') return label('notSeen')
    const id = x.acknowledged_by
    return id ? label('seen', { who: actorText({ actor_id: id, actor_name: x.acknowledged_name }) }) : label('acknowledged')
  }
  function actionText(action: string) {
    const receipt = /^(gate_ack|gate_clear_ack|gate_probe|billing_read)(?:_(accepted|success|failed|skipped))?$/.exec(action)
    if (receipt) return label(receipt[1]) + ' · ' + label(receipt[2] ?? 'requested')
    return label(actions.has(action) ? action : 'event')
  }
  function state(x: IncidentHint & { close_reason?: string; members?: Member[] }) {
    if (x.status === 'resolved') {
      if (x.close_reason === 'no_demand') return label('no_demand')
      const retired = x.members?.length && x.members.every(m => m.release_reason && m.release_reason !== 'verified')
      return label(retired || (x.close_reason && x.close_reason !== 'verified') ? 'out_of_scope' : 'resolved')
    }
    if (x.status === 'verifying' || x.status === 'dismissed' || x.status === 'snoozed') return label(x.status)
    if (x.priority === 'P3') return label('tips')
    if (x.result === 'unknown') return label(x.type_code === 'LANE_DEAD' ? 'awaitSuccess' : x.type_code === 'BALANCE_LOW' ? 'waiting' : x.type_code === 'SUCCESS_RATE_LOW' ? 'samples' : 'awaitCheck')
    return label('open')
  }
  function title(x: IncidentHint & { members?: Member[]; evidence?: Incident['evidence'] }) {
    if (x.type_code === 'LANE_DEAD') {
      const reason = x.evidence?.lane_reason
      if (reason === 'no_candidate') return label(x.evidence?.supported_elsewhere ? 'laneNoCandidateHere' : 'laneNoCandidateAnywhere')
      if (reason && reason !== 'blocked') return label('lane_' + reason)
      return label('LANE_DEAD')
    }
    if (x.type_code !== 'BALANCE_LOW') return label(x.type_code)
    const live = x.members?.filter(m => !m.released_at) ?? []
    const active = live.filter(m => m.result === 'abnormal')
    const prior = x.blocked || (x.member_priority || x.priority) === 'P0'
    if (x.result === 'unknown' && x.status !== 'resolved' && x.status !== 'dismissed') {
      return label(prior || live.some(balanceProblem) ? 'priorEmpty' : 'priorLow')
    }
    // A stale P0 reading on another member is not evidence of a current outage.
    const empty = active.some(balanceProblem) || (prior && !live.some(m => m.result === 'unknown'))
    return label(empty ? 'emptyBalance' : 'BALANCE_LOW')
  }
  function advice(x: Incident) {
    if (x.status === 'dismissed') return label('manualEnd')
    if (x.status === 'resolved') return state(x) === label('resolved') ? label('recovered') : label('no_action')
    if (x.status === 'verifying') return label(x.result === 'unknown' ? 'verifyWait' : 'verifyAdvice')
    if (x.type_code === 'LANE_DEAD') {
      if (x.result === 'unknown') return label('laneWaitSuccess')
      const reason = x.evidence?.lane_reason
      if (reason === 'no_candidate') return label(x.evidence?.supported_elsewhere ? 'laneAdvice_here' : 'laneAdvice_anywhere')
      return label('laneAdvice_upstream')
    }
    if (x.result === 'unknown') return label(x.type_code === 'SUCCESS_RATE_LOW' ? 'rateWait' : x.type_code === 'BALANCE_LOW' ? 'lastKnown' : 'awaitCheck')
    if (x.type_code === 'BALANCE_LOW') {
      const active = x.members.filter(m => !m.released_at && m.result === 'abnormal')
      const n = active.filter(m => m.evidence.blocked).length
      const impact = n ? label(x.members.length > 1 ? 'blockedCount' : 'blocked', { n }) + ' · ' : ''
      return impact + label(active.some(balanceProblem) || (!active.length && x.priority === 'P0') ? 'emptyAdvice' : 'low')
    }
    return label('next_' + x.type_code)
  }
  function counts(x: Incident, platform = '') {
    const total = x.members.length
    const live = x.members.filter(m => !m.released_at)
    const unknown = live.filter(m => m.result === 'unknown').length
    const historical = x.status === 'resolved' || x.status === 'dismissed'
    const local = (historical ? x.members : live).filter(m => m.platform === platform).length
    const parts = [platform && x.scope_type === 'site'
      ? label(historical ? 'localHistory' : 'local', { n: local, total, platform: platformText(platform) })
      : historical ? label('historical', { n: total }) : label('affected', { n: live.length, total })]
    if (!historical && x.type_code === 'BALANCE_LOW' && total > 1) {
      const low = live.filter(m => m.result === 'abnormal' && !balanceProblem(m)).length
      const empty = live.length - unknown - low
      if (empty) parts.push(label('emptyBalance') + ' ' + empty)
      if (low) parts.push(label('BALANCE_LOW') + ' ' + low)
      if (unknown) parts.push(label('waiting') + ' ' + unknown)
      if (total > live.length) parts.push(label('released') + ' ' + (total - live.length))
    }
    return parts.join(' · ')
  }
  function rateText(x: Incident) {
    const e = x.evidence
    if (e.basis === 'unavailable') return label('unavailable')
    const failed = e.fail_15m ?? 0
    const total = failed + (e.ok_15m ?? 0)
    const pieces = [label('rate', { failed, total, pct: total ? (100 * failed / total).toFixed(1) + '%' : '—' })]
    if (e.window) pieces.push(label(e.window))
    if (e.reason && reasons[e.reason]) pieces.push(label(reasons[e.reason]))
    if (e.reduced) pieces.push(label('reduced'))
    return pieces.join(' · ')
  }
  const basisText = (x: Incident) => label(basis[x.evidence.basis ?? ''] ?? 'defaultRule')
  return { label, actorText, seen, actionText, state, title, advice, counts, rateText, basisText, platformText, subject, accountName }
}
