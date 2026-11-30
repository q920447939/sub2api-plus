// [plus] 上游余额和实际倍率的说法：列表上的「余额不足」标签和账号详情的卡片共用
import type { BillingSummary } from '../api'

export const usd = (v?: number | null): string => (v == null ? '—' : `$${v >= 100 ? v.toFixed(0) : v.toFixed(2)}`)

/** 还能用多久：不到 1 小时写分钟，不到 2 天写小时，再长写天 */
export function hoursText(h?: number | null): string {
  if (h == null) return '—'
  if (h < 1) return `${Math.max(1, Math.round(h * 60))} 分钟`
  if (h < 48) return `${Math.round(h)} 小时`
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
