// [plus] 统一解释的文案：原因码 → 一句话、颜色、悬停说明。调度解释页和「为什么」弹层共用，和调度实际用的原因码一一对应。
import type { ExplainRow, Reason, ReasonCode } from '../api'

export const REASON_TEXT: Record<ReasonCode, { label: string; tone: 'red' | 'amber' | 'gray' | 'tint' | 'dark'; tip: string }> = {
  manual_hard_pause: { label: '人工全停', tone: 'dark', tip: '人工设成了全停：不分这个分组的任何请求' },
  manual_zero: { label: '人工零权重', tone: 'gray', tip: '人工设成了零权重：不分份额，排在名单最后，前面的账号都不可用时才轮到它' },
  manual_lock: { label: '人工锁定', tone: 'gray', tip: '人工锁定期间系统不自动压它的份额、也不暂停它；人设的权重照常生效' },
  balance_empty: { label: '上游余额用完', tone: 'red', tip: '读到的上游余额已经用完，或者最近调用被上游以余额不足拒绝；充值后可点「确认已充值」恢复' },
  key_invalid: { label: 'Key 失效', tone: 'red', tip: '上游 Key 认证失败（401），换 Key 之前它的请求都会失败' },
  model_unavailable: { label: '上游没有这个模型', tone: 'red', tip: '上游返回 404：这个账号的上游分组没有这个模型，10 分钟内不再往它上面送这个模型' },
  model_denied: { label: 'Key 没有模型权限', tone: 'red', tip: '上游返回 403：这个 Key 没有这个模型的权限，10 分钟内不再往它上面送这个模型' },
  no_channel: { label: '上游分组没有可用渠道', tone: 'red', tip: '上游返回 503 且说分组没有可用渠道，10 分钟内不再往它上面送这个模型' },
  guard_avoid: { label: '故障保护暂停分配', tone: 'amber', tip: '这个账号在这个模型上短时间内失败太多，故障保护暂停给它分请求，之后自动进入恢复期' },
  guard_cap: { label: '故障保护压低份额', tone: 'amber', tip: '故障保护按失败情况把它在这个模型上的份额压低了' },
  guard_ramp: { label: '放量验证中', tone: 'amber', tip: '它在这个模型上最近没有成功记录（新接入、新加模型或停了很久），份额从低档起步，攒够成功次数自动升档' },
  guard_escalate: { label: '反复暂停待处理', tone: 'red', tip: '短时间内多次被暂停分配，建议人工决定是继续压着、转受限还是停用' },
  not_serving: { label: '账号停用 / 调度关闭', tone: 'gray', tip: '账号已停用或调度开关已关，不分配任何请求' },
  not_supporting_model: { label: '不支持这个模型', tone: 'gray', tip: '账号的模型范围里没有这个模型' },
  auto_weight: { label: '自动权重', tone: 'tint', tip: '系统按近 24 小时的真实流量算的权重，人工设定优先于它' },
  default_weight: { label: '默认权重', tone: 'gray', tip: '没有人工设定，也还没有自动权重：按一份普通份额分' }
}

const SOURCE_TEXT: Record<string, string> = {
  poll: '余额轮询',
  hot_path: '调用结果',
  probe: '手动读取',
  manual: '人工确认',
  upstream_404: '上游 404',
  upstream_403: '上游 403',
  upstream_503: '上游 503'
}

/** 证据的一句话：什么时候、谁看到的、看到了什么 */
export function evidenceText(r: Reason): string {
  const e = r.evidence
  if (!e) return ''
  const parts: string[] = [SOURCE_TEXT[e.source] ?? e.source]
  if (e.at) parts.push(new Date(e.at).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }))
  if (e.status) parts.push(`HTTP ${e.status}`)
  if (e.balance != null) parts.push(`余额 ${e.balance.toFixed(2)}`)
  if (e.operator) parts.push(`操作人 ${e.operator}`)
  return parts.join(' · ')
}

export const GATE_TEXT: Record<ExplainRow['gate'], { label: string; tone: 'green' | 'amber' | 'red' }> = {
  open: { label: '正常分配', tone: 'green' },
  fallback: { label: '仅兜底', tone: 'amber' },
  block: { label: '不分配', tone: 'red' }
}

/** 一行最重要的那句原因（带证据）；只有自动/默认权重时不需要额外解释 */
export function rowReason(r: ExplainRow): string {
  const d = r.reason
  if (!d) return ''
  const ev = evidenceText(d)
  return ev ? `${d.detail}（${ev}）` : d.detail
}

/** 一行的完整依据：每条原因一行，加上策略层做过什么 */
export function rowTip(r: ExplainRow): string {
  const lines = (r.chain ?? []).map((c) => `${REASON_TEXT[c.code]?.label ?? c.code}：${c.detail}${evidenceText(c) ? `（${evidenceText(c)}）` : ''}`)
  const steps = r.steps ?? []
  if (steps.length) lines.push('', ...steps.map((s) => `${s.layer}：${s.note}`))
  return lines.join('\n')
}

export const MODE_TEXT: Record<string, string> = {
  serving: '有正常账号在承接',
  fallback: '只剩零权重账号兜底',
  dead: '没有可分配的账号'
}
