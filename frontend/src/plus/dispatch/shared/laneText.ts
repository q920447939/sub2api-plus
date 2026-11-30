// [plus] 线路明细里一个账号那一行的说法：权重来源、为什么是现在这样。分组页（LaneTable）和账号详情共用，两边说法一致。
import type { GroupLaneRow } from '../api'

export const sourceText = (s: GroupLaneRow['base_source']): string => (s === 'manual' ? '人工设定' : s === 'migrate' ? '初始基线' : '默认权重')

export const sourceTip = (s: GroupLaneRow['base_source']): string =>
  s === 'migrate'
    ? '切换到分配表时，按这个账号近 7 天在这条线路上的实际占比写入的，不是人工设的；人工设定（不管按模型还是全部模型）都优先于它'
    : s === 'manual'
      ? '人工设定的权重'
      : '没有设置过权重，按默认权重（一份普通份额）'

/** 一句话说明为什么是现在这样：只写运营最常问「为什么没流量」的几种情形 */
export function whyText(r: GroupLaneRow): string {
  if (r.hard) return '人工设成了全停：不接任何请求，线路上没有别的账号时请求会失败'
  if (r.state === 'zero') {
    const from = r.base_source === 'migrate' ? '切换时按近 7 天占比写入的初始基线，当时它在这条线路上没有流量' : r.base_source === 'manual' ? '人工设成了零权重' : '权重为 0'
    return `${from}；不分份额，排在名单最后，前面的账号都失败或被排除时才轮到它`
  }
  if (r.state === 'fresh') return '新接入（创建不足 3 天）：份额从低档起步，攒够成功次数自动升档，走完后按基准权重分'
  return ''
}

/** 份额偏差的口径（表头提示） */
export const DEV_TIP = '实际份额（近 24 小时）减目标份额（现在），单位是百分点。线路上有账号在故障保护或放量时，目标份额是此刻的值，偏差只作参考'
