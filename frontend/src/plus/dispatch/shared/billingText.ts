// [plus] 上游余额和实际倍率的说法：列表上的「余额不足」标签和账号详情的卡片共用
import type { BillingSummary } from '../api'

/** 金额：100 美元以上不写小数；上游给的超大额度（几百万、上万亿）换成「万」「亿」，免得一长串数字 */
export function usd(v?: number | null): string {
  if (v == null) return '—'
  if (v >= 1e8) return `$${trim(v / 1e8)} 亿`
  if (v >= 1e6) return `$${trim(v / 1e4)} 万`
  return `$${v >= 100 ? v.toFixed(0) : v.toFixed(2)}`
}
const trim = (v: number): string => String(Math.round(v * 10) / 10)

/** 还能用多久：不到 1 小时写分钟，不到 2 天写小时，再长写天，一年以上不写具体数 */
export function hoursText(h?: number | null): string {
  if (h == null) return '—'
  if (h < 1) return `${Math.max(1, Math.round(h * 60))} 分钟`
  if (h < 48) return `${Math.round(h)} 小时`
  if (h >= 24 * 365) return '一年以上'
  return `${Math.round(h / 24)} 天`
}

export const KIND_TEXT: Record<BillingSummary['kind'], string> = {
  '': '还没读过',
  sub2api: 'Sub2API',
  newapi: 'New API',
  unsupported: '不支持读取'
}

/** 倍率写成 0.052 这样，最多三位小数 */
export const rateText = (v?: number | null): string => (v == null ? '—' : String(Math.round(v * 1000) / 1000))

/** 余额不足的严重程度：已用完或 6 小时内用完是红色 */
export const urgent = (b: { empty?: boolean; hours_left?: number }): boolean => !!b.empty || (b.hours_left != null && b.hours_left < 6)

/** 「立即读取余额」之后该说什么：读不到或没去读时不能说「已读取」，否则页面上一片绿、实际什么都没读到 */
export function readToast(b: { status?: string; message?: string }): { kind: 'success' | 'warning' | 'info'; text: string } {
  if (b.status === 'ok') return { kind: 'success', text: '已读取上游余额' }
  if (b.status === 'skipped') return { kind: 'info', text: b.message || '这个上游不读余额' }
  return { kind: 'warning', text: `读取失败：${b.message || '上游没有给出原因'}` }
}
