// [plus] 上游调度台：调度状态的名称、配色和说明。调度总览、分组页、上游账号页共用，名称沿用总纲和现有页面。
import type { DispatchState } from '../api'

export type StateTone = 'dark' | 'amber' | 'red' | 'gray' | 'violet' | 'green'

export interface StateMeta {
  label: string
  tone: StateTone
  tip: string
}

export const STATE_META: Record<DispatchState, StateMeta> = {
  paused: { label: '暂停分配', tone: 'dark', tip: '故障保护暂停了它的分配，到期后自动进入恢复期' },
  reduced: { label: '故障降权', tone: 'amber', tip: '故障保护压低了它的份额上限：失败率比同线路其他账号高，或者在恢复期里' },
  failing: { label: '调用失败多', tone: 'red', tip: '近 24 小时几乎没有成功的请求（成功不到失败的一成）' },
  zero: { label: '零权重', tone: 'gray', tip: '多数线路的基准权重为 0：不分份额，排在候选名单最后；同线路其他账号都失败或被排除时才会轮到它' },
  fresh: { label: '放量验证', tone: 'violet', tip: '最近 24 小时在这个模型上没有成功过（新账号、新加的模型、很久没流量）：份额从低档起步，攒够成功次数自动升档；进度存在数据库里，重启后接着走' },
  normal: { label: '常规调度', tone: 'green', tip: '按基准权重参与分配' }
}

/** 从重到轻，页面上按这个顺序列 */
export const STATE_ORDER: DispatchState[] = ['paused', 'reduced', 'failing', 'zero', 'fresh', 'normal']

export const stateOf = (k: string): StateMeta => STATE_META[k as DispatchState] ?? { label: k, tone: 'gray', tip: '' }
