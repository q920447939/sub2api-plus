// [plus] 运营可观测：检测健康卡 + 零流量线路说明（纯展示组件，不依赖接口）
import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { DetectHealth, SilenceView } from '../api'
import DetectHealthCard from '../shared/DetectHealthCard.vue'
import SilenceRows from '../shared/SilenceRows.vue'

function health(patch: Partial<DetectHealth> = {}): DetectHealth {
  return {
    enabled: true,
    concurrency: 4,
    fault_runs: 3,
    queued: 5,
    running: 2,
    oldest_wait_seconds: 130,
    plans: { enabled: 2, overdue: [] },
    items: [],
    coverage: { tested: 7, total: 12 },
    runs_24h: 40,
    faults_24h: 3,
    fault_rate_24h: 0.075,
    ...patch
  }
}

describe('DetectHealthCard · 检测健康', () => {
  it('显示队列、覆盖和出错情况', () => {
    const w = mount(DetectHealthCard, { props: { health: health() } })
    const text = w.text()
    expect(text).toContain('定时检测已打开')
    expect(text).toContain('正在跑 2 个，排队 5 个')
    expect(text).toContain('最久等了 2 分钟')
    expect(text).toContain('覆盖 7 / 12 个 账号 × 模型')
    expect(text).toContain('近 24 小时 40 次检测，3 次出错')
    expect(text).toContain('启用中的计划都在按时跑')
  })

  it('计划到期没跑时单独列出来', () => {
    const w = mount(DetectHealthCard, {
      props: {
        health: health({
          plans: {
            enabled: 2,
            overdue: [
              {
                id: 7,
                item_id: 1,
                item_name: '糖果题',
                platform: 'anthropic',
                models: ['a'],
                interval_minutes: 60,
                next_run_at: '',
                late_seconds: 3 * 3600
              }
            ]
          }
        })
      }
    })
    const rows = w.findAll('[data-testid="dispatch-detect-overdue"]')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('到期没跑')
    expect(rows[0].text()).toContain('糖果题')
    expect(rows[0].text()).toContain('晚了 3 小时')
  })

  it('出错率高时提示先查账号直连和 Key', () => {
    const w = mount(DetectHealthCard, { props: { health: health({ fault_rate_24h: 0.5 }) } })
    expect(w.text()).toContain('出错率 50%')
  })
})

function silence(patch: Partial<SilenceView> = {}): SilenceView {
  return {
    account_id: 10,
    account_name: 'acc10',
    platform: 'anthropic',
    as_of: '2026-12-09T12:00:00Z',
    last_seen: '2026-12-09T10:00:00Z',
    lanes: [
      {
        group_id: 1,
        group_name: '稳定组',
        model: 'a',
        requests_24h: 0,
        gate: 'fallback',
        share: 0,
        reason: {
          code: 'balance_empty',
          detail: '上游余额用完',
          evidence: { source: 'poll', at: '2026-12-09T11:58:00Z', balance: 0 }
        },
        chain: []
      },
      {
        group_id: 1,
        group_name: '稳定组',
        model: 'b',
        requests_24h: 0,
        gate: 'open',
        share: 100,
        chain: []
      }
    ],
    ...patch
  }
}

describe('SilenceRows · 为什么没有流量', () => {
  it('每条线路写出闸门状态、原因和能分到的份额', () => {
    const w = mount(SilenceRows, { props: { view: silence() } })
    const lanes = w.findAll('[data-testid="dispatch-silence-lane"]')
    expect(lanes).toHaveLength(2)
    expect(lanes[0].text()).toContain('上游余额用完')
    expect(lanes[0].text()).toContain('余额轮询')
    expect(lanes[0].text()).toContain('能分到 0%')
    expect(lanes[1].text()).toContain('没有额外限制')
    expect(lanes[1].text()).toContain('能分到 100%')
    expect(w.text()).toContain('网关最近一次请求')
  })

  it('账号停用时给出说明；没有线路时不留空', () => {
    const w = mount(SilenceRows, { props: { view: silence({ note: '调度已关闭', lanes: [] }) } })
    expect(w.text()).toContain('调度已关闭')
    expect(w.text()).toContain('账号还没有加入任何分组')
  })
})
