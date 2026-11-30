// [plus] 上游调度台：调度总览、分组页共用的成功率、份额、权重文案和配色。
import { STATUS_META } from './format'

export type RateStatus = keyof typeof STATUS_META

/** 成功率（%）；没有请求时为 null */
export const okRate = (ok: number, fail: number): number | null => (ok + fail > 0 ? (ok * 100) / (ok + fail) : null)

export const rateText = (v: number | null): string => (v == null ? '—' : v >= 99.95 ? '100%' : `${v.toFixed(1)}%`)

export const rateTone = (v: number | null): string => (v == null ? 'text-gray-400' : v >= 98 ? 'text-emerald-600' : v >= 90 ? 'text-amber-600' : 'text-red-600')

/** 平台卡片前面的小圆点：成功率 98% 以上正常、90% 以上降级，再低异常 */
export const rateStatus = (v: number | null): RateStatus => (v == null ? 'unknown' : v >= 98 ? 'up' : v >= 90 ? 'warn' : 'down')

/** 份额（%）：不到 1% 写 <1% */
export const shareText = (v: number): string => (v > 0 && v < 1 ? '<1%' : `${Math.round(v)}%`)

/** 份额偏差（实际 − 目标）：单位是百分点，不带「%」（表头写明「百分点」）；不到 0.5 个点不写 */
export const devText = (d: number): string => (Math.abs(d) < 0.5 ? '—' : `${d > 0 ? '+' : '−'}${Math.round(Math.abs(d))}`)

/** 偏差 10 个点以上红、3 个点以上黄 */
export const devTone = (d: number): string => (Math.abs(d) >= 10 ? 'text-red-600' : Math.abs(d) >= 3 ? 'text-amber-600' : 'text-gray-400')

/** 基准权重：最多两位小数，很小的写 <0.01 */
export const weightText = (w: number): string => (w > 0 && w < 0.01 ? '<0.01' : String(Math.round(w * 100) / 100))
