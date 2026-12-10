// [plus] 线路明细里一个账号那一行的说法：权重来源、为什么是现在这样。分组页（LaneTable）和账号详情共用，两边说法一致。
import type { AutoDetail, GroupLaneRow } from '../api'

export const sourceText = (s: GroupLaneRow['base_source']): string => (s === 'manual' ? '人工设定' : s === 'auto' ? '自动权重' : '普通份额')

export const sourceTip = (s: GroupLaneRow['base_source']): string =>
  s === 'auto'
    ? '系统每 10 分钟按近 24 小时的真实流量算：客户等待时间（首字 + 生成 + 失败折算）和有效倍率，线路平均是 1。人工设定（不管按模型还是全部模型）都优先于它'
    : s === 'manual'
      ? '人工设定的权重：是例外，到期后回到自动权重'
      : '还没有自动权重（这条线路刚有流量，或者刚算完一轮之前），按一份普通份额（权重 1）分'

export const STRATEGY_TEXT: Record<AutoDetail['strategy'], string> = { balanced: '均衡', quality: '质量优先', cost: '成本优先' }

const RATE_SOURCE: Record<AutoDetail['rate_source'], string> = {
  measured: '实测',
  declared: '上游声明',
  account: '账号倍率',
  median: '不知道，按同线路中位数',
  unknown: '同线路都不知道，不按成本区分'
}

const sec = (v: number): string => (v >= 10 ? v.toFixed(0) : v.toFixed(1))

/** 自动权重的一句话解释：等待和成本两边各比线路平均好多少 */
export function autoText(d?: AutoDetail): string {
  if (!d) return ''
  const wait = `等 ${sec(d.wait_sec)} 秒（线路平均 ${sec(d.lane_wait)}）`
  const rate = `有效倍率 ${d.eff_rate}（${RATE_SOURCE[d.rate_source]} ${d.rate}，线路平均 ${d.lane_rate}）`
  return `${STRATEGY_TEXT[d.strategy]}：${wait} · ${rate}`
}

/** 自动权重的明细（悬停提示） */
export function autoTip(d?: AutoDetail): string {
  if (!d) return ''
  const lines = [
    `近 24 小时约 ${Math.round(d.samples)} 次请求（越近越重；样本少时各项往线路平均靠）`,
    d.base_sec
      ? `客户等待 ${sec(d.wait_sec)} 秒 = 底数 ${sec(d.base_sec)}（这条线路没有首字和生成时间的数据）+ 失败折算 ${sec(d.fail_sec)}`
      : `客户等待 ${sec(d.wait_sec)} 秒 = 首字 ${sec(d.ttft_sec)} + 生成 ${sec(d.gen_sec)} + 失败折算 ${sec(d.fail_sec)}`,
    `缓存命中 ${(d.cache_hit * 100).toFixed(0)}%，有效倍率 ${d.eff_rate}`,
    `这次算出来 ${d.target}${d.smoothed ? '；每次最多变 1.5 倍，正在逐步靠过去' : ''}`
  ]
  return lines.join('\n')
}

/** 人工设定的到期时间 */
export function expiresText(at?: string): string {
  if (!at) return ''
  const d = new Date(at)
  const p = (n: number) => String(n).padStart(2, '0')
  return `到 ${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

/** 一句话说明为什么是现在这样：只写运营最常问「为什么没流量」的几种情形 */
export function whyText(r: GroupLaneRow): string {
  if (r.hard) return '人工设成了全停：不分配任何请求，线路上没有别的账号时请求会失败'
  if (r.state === 'zero') {
    const from = r.base_source === 'manual' ? '人工设成了零权重' : '权重为 0'
    return `${from}；不分份额，排在名单最后，前面的账号都失败或被排除时才轮到它`
  }
  if (r.state === 'fresh')
    return '放量验证：它在这个模型上最近 24 小时没有成功过（新账号、新加的模型、或者很久没流量），份额从低档起步，攒够成功次数自动升档'
  return ''
}

/** 实际份额的口径（表头提示） */
export const ACTUAL_TIP = '最近：上一个整点到现在（60 到 120 分钟）的实际占比，和此刻的目标份额比才有意义；下面的小字是近 24 小时的累计，配置刚变过时会和最近差很多'

/** 份额偏差的口径（表头提示） */
export const DEV_TIP = '最近的实际份额（上一个整点到现在）减目标份额（现在），单位是百分点。老会话会一直粘在原来的账号上，新的比例要过一阵才完全体现；线路上有账号在故障保护或放量时，偏差只作参考'
