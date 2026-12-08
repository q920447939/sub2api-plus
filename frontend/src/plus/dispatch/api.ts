/**
 * [plus] 上游调度台 · 管理端 API。只有管理端，没有用户端接口（菜单即身份）。
 * 检测项的表单、结果分类都由 meta 里的注册表生成，这里不出现具体题目名或指标名。
 */
import { apiClient } from '@/api/client'

const BASE = '/plus/admin/dispatch'

export type Status = 'up' | 'warn' | 'down' | 'unknown'
export type Gran = 'hour' | 'day'

export interface Slot {
  t: number
  n: number
  score: number | null
  status: Status
  err_pct?: number
  ttft?: number
}

export interface Cols {
  score: number | null
  status: Status
  hours: number
  n24: number
  failed: number
  err_pct: number | null
  ttft: number | null
  tps: number | null
  cache: number | null
  cache_read: number
}

export type ProbeState = 'fail' | 'pass' | 'ignored' | 'fault' | 'few' | 'none' | 'info'

export interface ProbeTag {
  item_id: number
  name: string
  state: ProbeState
  models?: string[]
  short?: string
  /** 判的是模型身份：未通过 = 模型异常 */
  identity?: boolean
  /** 还没测过的模型 */
  untested?: string[]
}

/** 调用失败多（真实流量，只看最近几小时） */
export interface FailModel {
  model: string
  failed: number
  total: number
  hours: number
}

export interface Rule {
  account_id: number
  group_id: number
  model: string
  /** 基准权重：1 = 一份普通的份额；0 = 暂停 */
  weight: number
  hard: boolean
  locked_until?: string
  pct?: number
  /** manual = 人设的；auto = 系统按真实流量算的自动权重 */
  source: 'manual' | 'auto'
  /** 人工设定什么时候到期（空 = 一直有效） */
  expires_at?: string
  /** 自动权重是怎么算出来的 */
  auto_detail?: AutoDetail
  record_id?: number
  created_at: string
}

/** 自动权重是怎么算出来的（客户等待秒数 × 有效倍率，按策略打分，平均是 1） */
export interface AutoDetail {
  strategy: AutoStrategy
  /** 近 24 小时的请求（按时间衰减后的次数） */
  samples: number
  ttft_sec: number
  gen_sec: number
  fail_sec: number
  wait_sec: number
  lane_wait: number
  rate: number
  rate_source: 'measured' | 'declared' | 'account' | 'median' | 'unknown'
  cache_hit: number
  eff_rate: number
  lane_rate: number
  score: number
  /** 这次算出来的权重（还没平滑） */
  target: number
  smoothed?: boolean
  /** 线路没有首字和生成时间的数据（非流式）时，按这么多秒算底数 */
  base_sec?: number
}

export type AutoStrategy = 'balanced' | 'quality' | 'cost'

/** 自动分配 */
export interface AutoConfig {
  enabled: boolean
  strategy: AutoStrategy
  interval_minutes: number
  max_step: number
}

export interface AccountRow {
  id: number
  name: string
  platform: string
  group_ids: number[]
  created_at: string
  is_new: boolean
  last_at: string | null
  last_hour: number | null
  cols: Cols
  bars: Slot[]
  week_ok: number
  week_fail: number
  fail_models: FailModel[]
  probes: ProbeTag[]
  rules: Rule[]
  marks: string[]
  needs: boolean
  /** 故障保护现在的状态（暂停分配中、恢复期久未升档、建议转入受限） */
  guard: GuardTag[]
  /** 调度状态（和调度总览同一个口径）：暂停分配、故障降权、零权重等 */
  state?: DispatchState
  /** 近 24 小时最多的失败原因，例如「上游余额不足」 */
  fail_reason?: string
  /** 上游余额快用完（或已用完）时才有：列表上亮「余额不足」 */
  billing?: BillingBrief
  /** 「已知」：到这个时间之前不提醒 */
  snooze_until?: string
  /** 人工锁定：到这个时间之前系统不自动调整 */
  lock_until?: string
}

export interface GuardTag {
  model: string
  /** avoid 暂停分配中 | stalled 恢复期久未升档 | escalate 反复暂停，建议转入受限 */
  kind: 'avoid' | 'stalled' | 'escalate'
  until?: string
  tier?: number
  tiers?: number
  tier_cap?: number
}

export interface Group {
  id: number
  name: string
  platform: string
}

export interface PlatformSum {
  platform: string
  accounts: number
  worst: Status
  bad: number
  cols: Cols
}

export interface Board {
  now: string
  apply: boolean
  platforms: PlatformSum[]
  groups: Group[]
  accounts: AccountRow[]
}

export interface NameMap {
  accounts: Record<string, string>
  groups: Record<string, string>
}

export interface ModelRow {
  model: string
  cols: Cols
  bars: Slot[]
  probes: ProbeTag[]
  rules: Rule[]
  fail?: FailModel
}

export interface LaneRow {
  account_id: number
  pct: number
}

/** 账号在它所在的一个分组里：都是这个账号自己的数据（分组整体好不好看分组页） */
export interface GroupRow {
  group_id: number
  name: string
  /** 它在这个分组近 24 小时（按小时） */
  bars: Slot[]
  /** 它在这个分组的健康分 */
  score: number | null
  status: Status
  ok: number
  fail: number
  /** 目标份额（%）：各线路按请求量折算，和分组页账号表同一个口径 */
  target: number
  /** 实际份额（%）：最近（上一个整点到现在） */
  actual: number
  /** 近 24 小时的实际份额（%） */
  actual_24h: number
  recent?: boolean
  /** 和分组页账号表同一套状态；没有流量时为空 */
  states: DispatchState[]
  /** 它在这个分组每条线路上（零权重又没流量的也列） */
  lanes: AccountLane[]
}

/** 账号在一个分组里的一条线路：分组页线路明细里它那一行，带上模型 */
export interface AccountLane extends GroupLaneRow {
  model: string
}

export interface RuleState {
  weight: number
  hard: boolean
  pct?: number
  /** 切换到分配表之前的记录：只能看，不能恢复原样 */
  legacy?: boolean
}

export interface EffectItem {
  key: string
  label: string
  unit: string
  before: number | null
  after: number | null
  trend: 'worse' | 'better' | 'flat' | 'na'
}

export interface EffectPart {
  group_id?: number
  model?: string
  nb: number
  na: number
  sb: number | null
  sa: number | null
  cols: Record<string, EffectItem>
  bars?: Slot[]
}

export interface Effect {
  fresh: boolean
  enough: boolean
  hours: number
  nb: number
  na: number
  score_before: number | null
  score_after: number | null
  items: EffectItem[]
  shares: { account_id: number; before: number; after: number | null }[]
  groups: EffectPart[]
  models: EffectPart[]
  dead: { account_id: number; models: string[]; n: number }[]
  better: number
  worse: number
}

export interface RecordView {
  id: number
  account_id: number
  model: string
  kind: 'adjust' | 'restore' | 'undo'
  note: string
  groups: { group_id: number; from: RuleState | null; to: RuleState | null }[]
  side: { account_id: number; group_id: number; model: string; from: RuleState | null; to: RuleState | null }[]
  predicted: { group_id: number; now: number; next: number }[]
  undone_at?: string
  operator: string
  created_at: string
  effect: Effect
}

export interface AccountDetail {
  account: AccountRow
  models: ModelRow[]
  quiet: number
  groups: GroupRow[]
  records: RecordView[]
  names: NameMap
  platform: string
  /** 上游余额和实际倍率 */
  billing?: BillingSummary
}

export interface MetricRow {
  key: string
  name: string
  unit: string
  value: number | null
  peer: number | null
  worse: boolean
}

export interface RunDot {
  id: number
  outcome: string
  summary: string
  at: string
}

export interface ModelDetail {
  hours: number
  metrics: MetricRow[]
  probes: (ProbeTag & { long: string; dots: RunDot[] })[]
  trend: { labels: number[]; mine: Record<string, (number | null)[]>; peers: Record<string, (number | null)[]> }
  peers: { account_id: number; name: string; me: boolean; cols: Cols; bars: Slot[]; probes: ProbeTag[] }[]
}

export interface Verdict {
  level: 'ok' | 'bad' | 'few' | 'fault' | 'info'
  short: string
  long: string
  valid: number
  bad: number
  ignored?: boolean
}

export interface Run {
  id: number
  plan_id: number | null
  item_id: number
  account_id: number
  platform: string
  model: string
  trigger: string
  status: string
  outcome: string
  summary: string
  detail: Record<string, any>
  prompt?: string
  reply?: string
  error: string
  duration_ms: number | null
  input_tokens: number | null
  output_tokens: number | null
  queued_at: string
  preview_url?: string
}

export interface OutcomeSpec {
  key: string
  label: string
  tone: 'ok' | 'bad' | 'few' | 'err' | 'info'
}

export interface RuleField {
  key: string
  min: number
  max: number
  unit?: string
}

export interface TypeSpec {
  key: string
  name: string
  description: string
  judges: boolean
  gallery: boolean
  identity: boolean
  has_prompt: boolean
  has_answers: boolean
  rule_text: string
  rule_fields: RuleField[]
  default_every: number
  outcomes: OutcomeSpec[]
}

export interface Item {
  id: number
  name: string
  type: string
  params: Record<string, any>
  rule: Record<string, any>
  enabled: boolean
}

export interface Plan {
  id: number
  item_id: number
  platform: string
  models: string[]
  account_ids: number[]
  interval_minutes: number
  timeout_seconds: number
  enabled: boolean
  next_run_at?: string
}

export interface PlanView extends Plan {
  targets: number
}

export interface PlatformModel {
  model: string
  n: number
  share: number
}

export interface ItemView extends Item {
  spec: TypeSpec
  plans: PlanView[]
  runs24: number
  pass24: number
  judged24: number
  tokens24: number
  failing: number
  targets: number
  covered: number | null
  missing: PlatformModel[]
}

export interface PickAccount {
  id: number
  name: string
  serving: boolean
  direct: boolean
  why?: string
  models: string[]
}

export interface Meta {
  types: TypeSpec[]
  metrics: { key: string; name: string; unit: string; better: string }[]
  platforms: string[]
  models: Record<string, PlatformModel[]>
  accounts: Record<string, PickAccount[]>
  library: { known: boolean; models?: string[]; built_at?: string }
}

export interface HealthRules {
  up_min: number
  warn_min: number
  min_sample: number
  history_min_sample: number
  warning_error_rate: number
  critical_error_rate: number
  target_ttft_ms: number
  critical_ttft_ms: number
  error_weight: number
  ttft_weight: number
  ignored_error_categories: string[]
  exclude_user_side_errors: boolean
}

export interface Config {
  detect: boolean
  apply: boolean
  concurrency: number
  fault_runs: number
  works_keep: number
  audit_days: number
  same_as_channel: boolean
  rules: HealthRules
  runtime: RuntimeConfig
  timeline_days: number
  billing: BillingConfig
  auto: AutoConfig
}

// ---------- 上游余额和实际倍率 ----------
/** 用账号自己的 Key 只读读取上游（New API / Sub2API）的设置 */
export interface BillingConfig {
  enabled: boolean
  /** 平时多久读一次（小时） */
  interval_hours: number
  /** 预计不到 alert_hours 小时用完时多久读一次（小时） */
  low_interval_hours: number
  /** 预计不到这么多小时用完就提醒 */
  alert_hours: number
  /** 算实际倍率至少要有多少美元的请求（按原价） */
  min_sample_usd: number
}

export interface BillingBrief {
  balance?: number
  hours_left?: number
  empty?: boolean
}

export interface BillingSummary {
  account_id: number
  /** sub2api | newapi | unsupported；空 = 还没读过 */
  kind: '' | 'sub2api' | 'newapi' | 'unsupported'
  /** ok | failed | skipped */
  status: '' | 'ok' | 'failed' | 'skipped'
  message?: string
  at?: string
  next_at?: string
  /** 剩余额度（美元） */
  balance?: number
  balance_at?: string
  unlimited?: boolean
  plan?: string
  /** 每小时花多少（美元） */
  burn_per_hour?: number
  /** balance 按余额下降（含同用户别的 Key）| key 只按这个 Key 的扣费 */
  burn_source?: '' | 'balance' | 'key'
  hours_left?: number
  /** 实际倍率（近 24 小时） */
  rate?: number
  /** 算倍率用到的请求，按原价是多少美元 */
  rate_sample: number
  rate_note?: string
  low?: boolean
  empty?: boolean
  /** 上游自己声明的倍率（Sub2API 计费探测） */
  declared_rate?: number
  /** 账号上填的账号倍率 */
  account_rate?: number
}

// ---------- 故障保护 ----------
export interface Attribution {
  ignore_statuses: number[]
  count_statuses: number[]
}

export interface RuntimeConfig {
  enabled: boolean
  min_share: number
  dead_zone: number
  window_seconds: number
  min_samples: number
  evidence_samples: number
  evidence_max_seconds: number
  avoid_failures: number
  avoid_rate: number
  avoid_base_seconds: number
  avoid_max_seconds: number
  escalate_count: number
  escalate_minutes: number
  ramp_steps: number[]
  ramp_successes: number
  ramp_stay_seconds: number
  ramp_stall_minutes: number
  ramp_fail_rate: number
  keep_healthy: number
  /** 放量 / 恢复期的保底：小流量线路上每小时至少分到这么多次真实请求 */
  probe_per_hour: number
  /** 账号在一个模型上这么多小时内没有成功过，就先少量放量验证 */
  proven_hours: number
  attribution: Attribution
}

export interface RuntimeItem {
  account_id: number
  model: string
  attempts: number
  failures: number
  span_seconds?: number // 次数和失败数是往前看了多少秒得到的（请求少时比统计窗口长）
  avoid_until?: string
  ramping: boolean
  tier?: number
  tiers?: number
  tier_cap?: number
  stalled?: boolean
  /** 这个恢复期是新接入放量（不是故障） */
  fresh?: boolean
  avoids_hour: number
  escalated_at?: string
  last_cause?: string
  last_seen: string
  /** 近 24 小时的真实成功 / 失败次数（来自小时统计，不受服务重启影响） */
  ok24: number
  fail24: number
}

export interface TimelineEntry {
  id: number
  account_id: number
  model: string
  kind: 'avoid' | 'escalate' | string
  summary: string
  detail: Record<string, unknown>
  at: string
}

export interface SqueezedRow {
  account_id: number
  group_id: number
  model: string
  /** 只看人工基准时的占比（%） */
  base_pct: number
  /** 现在的占比（%） */
  pct: number
  cap: number
  why: string
}

export interface RuntimeView {
  apply: boolean
  config: RuntimeConfig
  items: RuntimeItem[]
  /** 份额被故障保护压低的账号 × 线路 */
  squeezed: SqueezedRow[]
  events: TimelineEntry[]
  names: NameMap
  now_unix: number
}

export interface ConfigView {
  config: Config
  version: number
  effective_rules: HealthRules
  counts: Partial<Record<Status, number>>
  serving: number
  closed: number
}

export interface CoverRow {
  account_id: number
  model: string
  ok: boolean
  why?: string
  same_as?: number
}

export interface SheetRow {
  group_id: number
  mode: 'normal' | 'share' | 'pause'
  pct: number
  hard: boolean
}

export interface GroupView {
  group_id: number
  total: number
  pct: number
  locked: number
  reach: number
  alone: string[]
  dead: string[]
  kept: string[]
  rows: LaneRow[]
}

export interface Sheet {
  account_id: number
  name: string
  model: string
  also: string[]
  groups: {
    group_id: number
    name: string
    row: SheetRow
    now: GroupView
    next: GroupView
    from: RuleState | null
    to: RuleState | null
    changed: boolean
    only: boolean
  }[]
  changed: boolean
  danger: boolean
  /** 人工锁定：到这个时间之前系统不自动调整这个账号（账号级） */
  lock_until?: string
  names: NameMap
}

export interface SheetReq {
  account_id: number
  model: string
  also: string[]
  rows: SheetRow[]
  note?: string
  /** 人工设定多少小时后自动失效，回到自动权重（0 = 一直有效） */
  expires_hours?: number
}

// ---------- 调度总览：平台 → 分组 → 线路 ----------
/** 一个账号（或线路上的一个账号）的调度状态，同时满足几个时取最重的 */
export type DispatchState = 'paused' | 'reduced' | 'failing' | 'zero' | 'fresh' | 'normal'

export interface OverviewPlatform {
  platform: string
  accounts: number
  ok: number
  fail: number
  states: Partial<Record<DispatchState, number>>
}

export interface OverviewGroup {
  id: number
  name: string
  platform: string
  /** 在岗账号数 */
  serving: number
  ok: number
  fail: number
  /** 在这个分组里多数线路权重为 0 的账号数 */
  zero_accounts: number
  /** 在这个分组里被故障保护暂停或压低的账号数 */
  guarded: number
  /** 就是这几个账号和各自的模型 */
  guarded_accounts: GuardedAcc[]
}

/** 被故障保护暂停或压低的账号：故障保护按「账号 × 模型」记，不分分组 */
export interface GuardedAcc {
  account_id: number
  platform?: string
  models: string[]
  /** 有模型在暂停分配（否则是份额被压低） */
  paused?: boolean
  /** 总览去重列表里：涉及几个分组 */
  groups?: number
}

export interface TodoItem {
  platform: string
  level: 'bad' | 'warn'
  /** 标签：具体失败原因 / 成功率偏低 / 故障降权 / 反复暂停 / 零权重 */
  kind: string
  account_id: number
  name: string
  groups: string[]
  ok: number
  fail: number
  detail: string
}

export interface Overview {
  apply: boolean
  as_of: string
  platforms: OverviewPlatform[]
  groups: OverviewGroup[]
  /** 故障保护中的账号，按账号去重（各分组里的「故障保护中」是同一批账号重复出现） */
  guarded: GuardedAcc[]
  todo: TodoItem[]
  /** 标了「已知」、暂时不列出的账号数 */
  snoozed: number
  names: NameMap
}

export interface GroupLaneRow {
  account_id: number
  weight: number
  /** manual 人工设定 / auto 自动权重 / 空 = 还没有自动权重（按普通份额） */
  base_source: 'manual' | 'auto' | ''
  /** 自动权重是怎么算出来的 */
  auto?: AutoDetail
  /** 人工设定什么时候到期 */
  expires_at?: string
  state: DispatchState
  /** 这条线路上没有自己的证据，状态随账号整体 */
  inherited?: boolean
  locked?: boolean
  /** 权重 0 且勾了「一起停掉」：不接任何请求 */
  hard?: boolean
  /** 这条线路上有人工设定刚调整过（不足 24 小时），实际份额还含调整前的流量，偏差先不判断 */
  recent?: boolean
  /** 只看基准权重时的份额（%） */
  base_pct: number
  /** 目标份额（%） */
  target: number
  /** 实际份额（%）：最近（上一个整点到现在） */
  actual: number
  /** 近 24 小时的实际份额（%） */
  actual_24h: number
  /** 最近的实际 − 目标（百分点） */
  dev: number
  ok: number
  fail: number
}

export interface GroupLane {
  model: string
  ok: number
  fail: number
  rows: GroupLaneRow[]
  /** 零权重又没有流量的账号，不占一行 */
  idle: number[]
  /** 这些账号的明细（权重来源、状态），页面用来写「为什么没流量」 */
  idle_rows: GroupLaneRow[]
  only_zero: boolean
  /** 整条线路没有成功请求 */
  dead: boolean
  failing: number
  guarded: number
  max_dev: number
  bad: boolean
  /** 最近窗口内没有请求：各账号 actual 是没有数据，不是 0%；显示「—」 */
  no_recent?: boolean
}

export interface GroupAccount {
  account_id: number
  states: DispatchState[]
  target: number
  /** 最近（上一个整点到现在） */
  actual: number
  /** 近 24 小时 */
  actual_24h: number
  dev: number
  ok: number
  fail: number
  lanes: number
  /** 其中份额偏差大的线路数 */
  off_lanes: number
  /** 有线路的权重刚调整过，偏差先不判断 */
  recent?: boolean
  /** 最近窗口内没有请求：actual 是没有数据，不是 0%；显示「—」 */
  no_recent?: boolean
}

export interface GroupDetail {
  apply: boolean
  as_of: string
  group: OverviewGroup
  accounts: GroupAccount[]
  lanes: GroupLane[]
  /** 这个分组里的人工设定（不含初始基线） */
  manual: (Rule & { operator: string; note: string })[]
  names: NameMap
}

export interface Changes {
  apply: boolean
  active: (Rule & { operator: string; note: string })[]
  records: RecordView[]
  names: NameMap
}

export interface ProbeSheet {
  item: Item
  spec: TypeSpec
  account: string
  models: {
    model: string
    verdict: Verdict | null
    every: number | null
    ignore: { up_to_run: number; operator: string; created_at: string } | null
    runs: Run[]
  }[]
  untested: string[]
}

export interface RunsRow {
  account_id: number
  account: string
  group_ids: number[]
  model: string
  item_id: number
  item: string
  dots: RunDot[]
  verdict: Verdict | null
  last: RunDot | null
  every: number | null
  works?: { id: number; at: string; summary: string; preview_url: string }[]
}

export interface RunsBoard {
  kpi: { total: number; outcomes: Record<string, number>; tokens: number; tested: number; targets: number }
  rows: RunsRow[]
  names: NameMap
  no_plan: boolean
}

export interface RunsQuery {
  item_id?: number
  platform?: string
  result?: string
  q?: string
}

export interface AuditEntry {
  id: number
  operator: string
  action: string
  target_type: 'weight' | 'detect' | 'config'
  target_id: string
  summary: string
  created_at: string
}

const get = <T>(url: string, params?: Record<string, unknown>) => apiClient.get<T>(BASE + url, { params }).then((r) => r.data)
const post = <T>(url: string, body?: unknown) => apiClient.post<T>(BASE + url, body ?? {}).then((r) => r.data)
const put = <T>(url: string, body?: unknown) => apiClient.put<T>(BASE + url, body ?? {}).then((r) => r.data)
const del = <T>(url: string) => apiClient.delete<T>(BASE + url).then((r) => r.data)

export const dispatchApi = {
  meta: () => get<Meta>('/meta'),
  config: () => get<ConfigView>('/config'),
  saveConfig: (config: Config, version: number) => put<ConfigView>('/config', { config, version }),

  board: (gran: Gran) => get<Board>('/board', { gran }),
  account: (id: number, gran: Gran) => get<AccountDetail>(`/accounts/${id}`, { gran }),
  model: (id: number, model: string) => get<ModelDetail>(`/accounts/${id}/model`, { model }),
  probe: (id: number, item: number) => get<ProbeSheet>(`/accounts/${id}/probes/${item}`),
  retest: (id: number, item: number, models: string[]) => post<{ queued: number }>(`/accounts/${id}/probes/${item}/retest`, { models }),
  ignore: (id: number, item: number, model: string, on: boolean) => post(`/accounts/${id}/probes/${item}/ignore`, { model, on }),
  snooze: (id: number, on: boolean) => post(`/accounts/${id}/snooze`, { on }),
  lock: (id: number, on: boolean) => post(`/accounts/${id}/lock`, { on }),
  billing: (id: number) => get<BillingSummary>(`/accounts/${id}/billing`),
  billingRead: (id: number) => post<BillingSummary>(`/accounts/${id}/billing/read`),

  sheet: (accountId: number, model = '') => get<Sheet>('/weights/sheet', { account_id: accountId, model }),
  sheetPreview: (req: SheetReq) => post<Sheet>('/weights/preview', req),
  sheetSave: (req: SheetReq) => post<Sheet>('/weights', req),
  changes: (window: string) => get<Changes>('/changes', { window }),
  restore: (accountId: number, groupId: number, model: string) => post('/rules/restore', { account_id: accountId, group_id: groupId, model }),
  undo: (id: number) => post(`/records/${id}/undo`),
  badges: () => get<Record<string, string>>('/badges'),
  runtime: () => get<RuntimeView>('/runtime'),
  timeline: (accountId = 0, days = 30) => get<TimelineEntry[]>('/timeline', { account_id: accountId, days }),
  overview: () => get<Overview>('/overview'),
  overviewGroup: (id: number) => get<GroupDetail>(`/overview/groups/${id}`),

  runsBoard: (q: RunsQuery) => get<RunsBoard>('/runs/board', q as Record<string, unknown>),
  runsList: (q: RunsQuery, beforeId?: number) => get<Run[]>('/runs', { ...q, before_id: beforeId }),
  run: (id: number) => get<Run>(`/runs/${id}`),

  items: () => get<ItemView[]>('/items'),
  saveItem: (item: Partial<Item>, plans: Partial<Plan>[]) =>
    item.id ? put<{ id: number }>(`/items/${item.id}`, { item, plans }) : post<{ id: number }>('/items', { item, plans }),
  deleteItem: (id: number) => del(`/items/${id}`),
  toggleItem: (id: number, on: boolean) => post(`/items/${id}/toggle`, { on }),
  tryGrade: (params: Record<string, any>, reply: string) => post<{ answer: string; pass: boolean }>('/items/try-grade', { params, reply }),
  previewPlan: (type: string, plan: Partial<Plan>) => post<CoverRow[]>('/plans/preview', { type, plan }),
  runPlan: (id: number) => post<{ queued: number }>(`/plans/${id}/run`),
  togglePlan: (id: number, on: boolean) => post(`/plans/${id}/toggle`, { on }),

  audit: (q: { kind?: string; q?: string; page?: number; page_size?: number }) =>
    get<{ list: AuditEntry[]; total: number; counts: Record<string, number> }>('/audit', q)
}
