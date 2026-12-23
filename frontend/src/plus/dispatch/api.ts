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
  failed?: number
  score: number | null
  status: Status
  err_pct?: number
  ttft?: number
  reasons?: string[]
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
  /** 分组 ID → 策略：只覆盖这些分组，其余用全局默认 */
  strategies?: Record<string, AutoStrategy>
  interval_minutes: number
  max_step: number
}

export interface AccountRow {
  id: number
  name: string
  platform: string
  serving?: boolean
  schedulable?: boolean
  account_status?: string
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
  /** 余额 / Key 闸门：明确读到用完或 Key 失效时才有，列表上亮「已停分配」 */
  gate?: GateBrief
  incidents?: IncidentHint[]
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
  /** 这个分组生效的自动权重策略；空 = 自动分配关着 */
  strategy?: AutoStrategy
  /** true = 继承全局默认（没单独设） */
  strategy_inherited?: boolean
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
  incident_activity?: (Pick<IncidentEvent, 'id' | 'incident_id' | 'at' | 'action' | 'actor_id' | 'actor_name'> & { type_code: IncidentType; member_priority?: string })[]
  incidents?: Incident[]
  account: AccountRow
  models: ModelRow[]
  quiet: number
  groups: GroupRow[]
  records: RecordView[]
  names: NameMap
  platform: string
  /** 上游余额和实际倍率 */
  billing?: BillingSummary
  /** 余额 / Key 闸门（账号页余额卡上的那一行） */
  gate?: GateView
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
  has_aliases?: boolean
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
  gate: GateConfig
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
  read_result?: 'accepted' | 'skipped' | 'success' | 'failed'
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

export type WindowSec = 900 | 3600 | 86400
export type DiagLevel = 'bad' | 'warn' | 'good' | 'idle'

export interface OverviewPlatform {
  platform: string
  accounts: number
  ok: number
  fail: number
  states: Partial<Record<DispatchState, number>>
  groups_count?: number
  bad_groups?: number
  warn_groups?: number
}

export interface OverviewModelStat {
  model: string
  requests: number
  share: number
  ttft_ms: number | null
  tps: number | null
  cache_rate: number | null
}

export interface OverviewGroup {
  id: number
  name: string
  platform: string
  strategy?: string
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
  // 分组诊断扩展字段
  accounts?: number
  blocked_accounts?: number
  dead_lanes?: number
  dead_models?: string[]
  fallback_lanes?: number
  concurrency?: number
  users?: number
  keys?: number
  requests?: number
  errors?: number
  limited?: number
  no_account_503?: number
  client_total?: number
  client_fail?: number
  client_fail_rate?: number
  ttft_ms?: number | null
  ttft_samples?: number
  ttft_alert?: boolean
  ttft_alert_model?: string
  ttft_alert_text?: string
  tps?: number | null
  tps_samples?: number
  tps_alert?: boolean
  tps_alert_model?: string
  tps_alert_text?: string
  cache_rate?: number | null
  cache_read?: number
  cache_total?: number
  cache_delta?: number | null
  cache_alert?: boolean
  cache_alert_model?: string
  cache_alert_text?: string
  cache_spread_text?: string
  top_models?: OverviewModelStat[]
  level?: DiagLevel
  verdict?: string
  summary?: string
  reasons?: string[]
}

export interface SharedBadAccountGroup {
  id: number
  name: string
  platform: string
  fail_rate: number
  state: string
}

export interface SharedBadAccount {
  account_id: number
  account_name: string
  reason: string
  other_groups: SharedBadAccountGroup[]
}

export interface TrendPoint {
  t: number
  requests: number
  errors: number
  limited: number
  client_total: number
  client_fail_rate: number
  ttft_ms?: number | null
  cache_rate: number | null
  cache_read: number
  cache_total: number
  tps: number | null
  tps_n: number
}

export interface TrendSeries {
  bucket_sec: number
  from: string
  to: string
  points: TrendPoint[]
}

export interface FailureSlice {
  category: string
  label: string
  count: number
  share: number
}

export interface CrossGroupStatus {
  total_groups: number
  failing_groups: number
  other_group_names: string[]
}

export interface AccountAttributionRow {
  account_id: number
  name: string
  platform: string
  status: string
  schedulable: boolean
  share: number
  requests: number
  attempt_fails: number
  attempt_fail_rate: number
  ttft_ms?: number | null
  tps: number | null
  cache_rate: number | null
  top_model?: string
  top_reason?: string
  block_reason?: string
  concurrency: number
  max_concurrency: number
  waiting: number
  probe_item_id: number
  cross_group?: CrossGroupStatus
}

export interface RealtimeUserRow {
  user_id: number
  email: string
  username: string
  keys: number
  concurrency: number
  max: number
  waiting: number
  load_rate: number
}

export interface WindowUserRow {
  user_id: number
  email: string
  username: string
  requests: number
  errors: number
  error_rate: number
  total_tokens: number
  cost_usd: number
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

export type IncidentType = 'BALANCE_LOW' | 'KEY_INVALID' | 'SUCCESS_RATE_LOW' | 'LANE_DEAD' | 'DETECT_FAIL' | 'DETECT_STALE' | 'ZERO_WEIGHT' | 'REPEAT_PAUSE'
export type IncidentStatus = 'open' | 'acknowledged' | 'snoozed' | 'verifying' | 'resolved' | 'dismissed'
export interface IncidentHint {
  result?: 'normal' | 'unknown' | 'abnormal'
  blocked?: boolean
  member_priority?: string
  id: number
  priority: 'P0' | 'P1' | 'P2' | 'P3'
  type_code: IncidentType
  status: IncidentStatus
}
export interface IncidentEvidence {
  source_at?: string
  reading_at?: string
  gate_at?: string
  blocked?: boolean
  balance?: number
  hours_left?: number
  unlimited?: boolean
  reading_status?: string
  ok_15m?: number
  fail_15m?: number
  ok_24h?: number
  fail_24h?: number
  min_samples?: number
  basis?: string
  window?: string
  latest_sample?: string
  reason?: string
  reduced?: boolean
  group_id?: number
  model?: string
  lane_reason?: string
  supported_elsewhere?: boolean
  plan_id?: number
  interval_minutes?: number
  count?: number
}
export interface Incident extends IncidentHint {
  version: number
  platform: string
  scope_type: string
  scope_key: string
  result: 'normal' | 'unknown' | 'abnormal'
  first_at: string
  last_abnormal_at: string
  observed_at: string
  verify_at?: string
  snooze_until?: string
  acknowledged_at?: string
  acknowledged_by?: number
  acknowledged_name?: string
  closed_at?: string
  cleared_at?: string
  close_reason?: string
  actor_id?: number
  recurrence_of?: number
  cause_id?: number
  evidence: IncidentEvidence
  members: {
    account_id: number
    platform: string
    result: string
    priority?: string
    joined_at: string
    released_at?: string
    release_reason?: string
    evidence: IncidentEvidence
  }[]
}
export interface IncidentEvent {
  id: number
  incident_id: number
  at: string
  action: string
  actor_id?: number
  actor_name?: string
  account_id?: number
  before?: Incident
  after: Incident
}

// ---------- 检测健康 / 零流量 / 份额历史（运营可观测） ----------
export interface DetectItemHealth {
  id: number
  name: string
  type: string
  enabled: boolean
  judges: boolean
  last_run_at?: string
  age_seconds: number
  tested: number
  total: number
  runs_24h: number
  faults_24h: number
}

export interface DetectPlanBrief {
  id: number
  item_id: number
  item_name: string
  platform: string
  models: string[]
  interval_minutes: number
  next_run_at: string
  late_seconds: number
  accounts?: number
}

export interface DetectHealth {
  enabled: boolean
  concurrency: number
  fault_runs: number
  queued: number
  running: number
  oldest_queued?: string
  oldest_wait_seconds: number
  plans: { enabled: number; overdue: DetectPlanBrief[] }
  items: DetectItemHealth[]
  coverage: { tested: number; total: number }
  runs_24h: number
  faults_24h: number
  fault_rate_24h: number
}

export interface SilenceLane {
  group_id: number
  group_name: string
  model: string
  requests_24h: number
  last_traffic?: string
  gate: 'open' | 'fallback' | 'block'
  /** 如果现在来流量，能分到的份额（0 = 不会分到） */
  share: number
  reason?: Reason
  chain: Reason[]
}

export interface SilenceView {
  account_id: number
  account_name: string
  platform: string
  as_of: string
  last_seen?: string
  note?: string
  lanes: SilenceLane[]
}

export interface AllocHistoryPoint {
  at: string
  account_id: number
  weight: number
  share: number
}

export interface AllocHistory {
  group_id: number
  model: string
  hours: number
  as_of: string
  points: AllocHistoryPoint[]
  names: NameMap
}

export interface Overview {
  apply: boolean
  as_of: string
  window_sec?: number
  platforms: OverviewPlatform[]
  groups: OverviewGroup[]
  /** 故障保护中的账号，按账号去重（各分组里的「故障保护中」是同一批账号重复出现） */
  guarded: GuardedAcc[]
  incidents: Incident[]
  serving_account_ids?: number[]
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
  client_fail_rate?: number
  ttft_ms?: number | null
  tps?: number | null
  cache_rate?: number | null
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
  window_sec?: number
  group: OverviewGroup
  shared_bad_accounts?: SharedBadAccount[]
  trend?: TrendSeries
  failures?: FailureSlice[]
  accounts: GroupAccount[]
  lanes: GroupLane[]
  account_attributions?: AccountAttributionRow[]
  realtime_users?: RealtimeUserRow[]
  window_users?: WindowUserRow[]
  /** 这个分组里的人工设定（不含初始基线） */
  manual: (Rule & { operator: string; note: string })[]
  /** 这个分组生效的自动权重策略；空 = 自动分配关着 */
  strategy?: AutoStrategy
  /** true = 继承全局默认（没单独设） */
  strategy_inherited?: boolean
  names: NameMap
}

export interface Changes {
  apply: boolean
  active: (Rule & { operator: string; note: string })[]
  records: RecordView[]
  names: NameMap
}

// ---------- 余额 / Key 闸门 ----------
export interface GateConfig {
  enabled: boolean
  /** fallback 只排到最后兜底（默认，线路不会因此没人接）| block 完全不接 */
  mode: 'fallback' | 'block'
  /** 证据多久后失效（秒） */
  stale_seconds: number
  /** 人工「确认已充值」默认压住多久（小时） */
  ack_hours: number
  /** 窗口内被上游以余额不足拒绝几次算「观测到用完」 */
  hot_path_failures: number
  hot_path_window_seconds: number
  /** 窗口内鉴权失败几次算「Key 失效」 */
  key_auth_failures: number
}

export interface GateState {
  account_id: number
  kind: 'balance' | 'key'
  state: 'empty' | 'ok'
  observed_at: string
  last_ok_at?: string
  balance?: number
  source: string
  status?: number
  detail?: string
  ack_until?: string
  acked_at?: string
  acked_by?: string
}

/** 账号页余额卡上的闸门行 */
export interface GateView {
  read_result?: BillingSummary['read_result']
  account_id: number
  state?: GateState
  blocked: boolean
  config: GateConfig
}

/** 列表上「余额用完 · 已停分配」标签 */
export interface GateBrief {
  blocked: boolean
  kind: 'balance' | 'key'
  state: 'empty' | 'ok'
  acked?: boolean
  source?: string
  observed_at?: string
  ack_until?: string
}

// ---------- 统一解释：为什么是这个结果 ----------
export type ReasonCode =
  | 'manual_hard_pause'
  | 'manual_zero'
  | 'manual_lock'
  | 'balance_empty'
  | 'key_invalid'
  | 'model_unavailable'
  | 'model_denied'
  | 'no_channel'
  | 'guard_avoid'
  | 'guard_cap'
  | 'guard_ramp'
  | 'guard_escalate'
  | 'not_serving'
  | 'not_supporting_model'
  | 'auto_weight'
  | 'default_weight'

/** 这条结论的证据：谁在什么时候看到的 */
export interface ReasonEvidence {
  source: string
  at?: string
  status?: number
  balance?: number
  operator?: string
}

export interface Reason {
  code: ReasonCode
  detail: string
  until?: string
  evidence?: ReasonEvidence
}

/** 策略层的一句话（哪个层、做了什么） */
export interface ExplainStep {
  layer: string
  note: string
}

export interface ExplainRow {
  account_id: number
  account_name: string
  group_id: number
  model: string
  /** 还会被选中（零权重也算：没有别的账号时由它接） */
  included: boolean
  gate: 'open' | 'fallback' | 'block'
  /** 现在的目标份额（%） */
  pct: number
  /** 只看人工基准时的份额（%） */
  base_pct: number
  reason?: Reason
  /** 全部原因，按优先级排好 */
  chain: Reason[]
  steps: ExplainStep[]
}

export interface ExplainView {
  as_of: string
  apply: boolean
  group_id?: number
  model?: string
  /** serving 有正常账号 / fallback 只剩零权重账号 / dead 没有账号能接 */
  mode?: 'serving' | 'fallback' | 'dead' | ''
  /** 这条线路没有任何账号能接 */
  lane_dead: boolean
  rows: ExplainRow[]
  names: NameMap
}

export interface ProbeUntested {
  model: string
  /** 账号自己支不支持（不支持也能手动测，只是大概率先失败） */
  supports: boolean
  /** declared 模型映射声明 / planned 计划里选的 / traffic 有真实流量 */
  source: 'declared' | 'planned' | 'traffic'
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
  untested: ProbeUntested[]
  /** 模型映射里声明的模型（新账号没有流量时列出来用） */
  declared: string[]
  /** 启用计划里选的模型 */
  planned: string[]
  /** 能不能账号直连（不能时页面提前说明原因、禁用提交） */
  direct: boolean
  direct_why?: string
}

export interface RetestResult {
  queued: number
  skipped: number
  /** 账号不能直连：没有入队 */
  blocked?: boolean
  direct_why?: string
  /** 实际处理的模型（去重、trim 之后） */
  models: string[]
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
  before?: unknown
  after?: unknown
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
  retest: (id: number, item: number, models: string[], repeat = 1, onlyUntested = false) =>
    post<RetestResult>(`/accounts/${id}/probes/${item}/retest`, { models, repeat, only_untested: onlyUntested }),
  ignore: (id: number, item: number, model: string, on: boolean) => post(`/accounts/${id}/probes/${item}/ignore`, { model, on }),
  incidents: (account_id?: number, before?: number, platform?: string) =>
    get<{ items: Incident[]; has_more: boolean }>('/incidents', { view: 'history', paged: 1, account_id, before, platform }),
  incident: (id: number, before?: number) => get<{ item: Incident; events: IncidentEvent[]; has_more: boolean }>(`/incidents/${id}`, { before }),
  incidentAction: (id: number, version: number, action: string, reason?: string) =>
    post<Incident>(`/incidents/${id}/actions`, { action, reason, version }),
  lock: (id: number, on: boolean) => post(`/accounts/${id}/lock`, { on }),
  billing: (id: number) => get<BillingSummary>(`/accounts/${id}/billing`),
  billingRead: (id: number) => post<BillingSummary>(`/accounts/${id}/billing/read`),
  gate: (id: number) => get<GateView>(`/accounts/${id}/gate`),
  gateAck: (id: number, hours = 0) => post<GateView>(`/accounts/${id}/gate/ack`, { hours }),
  gateClearAck: (id: number) => del<GateView>(`/accounts/${id}/gate/ack`),
  gateProbe: (id: number) => post<GateView>(`/accounts/${id}/gate/probe`),

  explain: (q: { account_id?: number; group_id?: number; model?: string }) => get<ExplainView>('/explain', q as Record<string, unknown>),
  explainAccount: (id: number, model = '') => get<ExplainView>(`/explain/account/${id}`, { model }),
  explainLane: (groupId: number, model: string) => get<ExplainView>('/explain/lane', { group_id: groupId, model }),

  sheet: (accountId: number, model = '') => get<Sheet>('/weights/sheet', { account_id: accountId, model }),
  sheetPreview: (req: SheetReq) => post<Sheet>('/weights/preview', req),
  sheetSave: (req: SheetReq) => post<Sheet>('/weights', req),
  changes: (window: string) => get<Changes>('/changes', { window }),
  restore: (accountId: number, groupId: number, model: string) => post('/rules/restore', { account_id: accountId, group_id: groupId, model }),
  resetWeights: (accountId: number) => post<{ reset: number }>(`/accounts/${accountId}/weights/reset`),
  undo: (id: number) => post(`/records/${id}/undo`),
  badges: () => get<Record<string, string>>('/badges'),
  runtime: () => get<RuntimeView>('/runtime'),
  timeline: (accountId = 0, days = 30, beforeId?: number, limit?: number) =>
    get<TimelineEntry[]>('/timeline', {
      account_id: accountId,
      days,
      ...(beforeId ? { before_id: beforeId } : {}),
      ...(limit ? { limit } : {})
    }),
  overview: (windowSec?: number) => get<Overview>('/overview', windowSec != null ? { window: windowSec } : undefined),
  detectHealth: () => get<DetectHealth>('/detect/health'),
  silence: (id: number) => get<SilenceView>(`/accounts/${id}/silence`),
  allocHistory: (groupId: number, model: string, hours = 24) => get<AllocHistory>('/allocation/history', { group_id: groupId, model, hours }),
  overviewGroup: (id: number, windowSec?: number) => get<GroupDetail>(`/overview/groups/${id}`, windowSec != null ? { window: windowSec } : undefined),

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
