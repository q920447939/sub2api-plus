import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zhPlus from '@/i18n/locales/zh/plus'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import Select from '@/components/common/Select.vue'
import { commonName, displayName, matchesPlatform } from '../shared/incidents'
import { incidentCursor } from '../shared/incidentCursor'
import type { Incident } from '../api'
import IncidentPanel from '../shared/IncidentPanel.vue'

const api = vi.hoisted(() => ({ incidents: vi.fn(), incident: vi.fn(), incidentAction: vi.fn() }))
vi.mock('../api', () => ({ dispatchApi: api }))
vi.mock('../routes', () => ({ DISPATCH_BASE: '/admin/dispatch' }))
const at = '2026-12-01T00:30:00Z'
function incident(id: number, patch: Partial<Incident> = {}): Incident {
  return {
    id, version: 12, platform: 'anthropic', type_code: 'BALANCE_LOW', scope_type: 'site', scope_key: 'https://site.test',
    status: 'open', priority: 'P1', result: 'abnormal', first_at: at, last_abnormal_at: at, observed_at: at,
    evidence: {}, members: Array.from({ length: 5 }, (_, i) => ({
      account_id: i + 1, platform: 'anthropic', result: i === 0 ? 'abnormal' : 'normal', joined_at: at,
      released_at: i === 0 ? undefined : at, evidence: { reading_at: at, balance: 5 }
    })), ...patch
  }
}
function panel(items: Incident[]) {
  return mount(IncidentPanel, {
    props: { items, names: { accounts: {}, groups: {} }, accountId: 1 },
    global: { plugins: [createI18n({ legacy: false, locale: 'zh', messages: { zh: zhPlus } })], stubs: { teleport: true, RouterLink: { template: '<a><slot /></a>' } } }
  })
}
describe('incident lifecycle', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    api.incident.mockResolvedValue({ item: incident(1), events: [{ id: 1, action: 'gate_ack', actor_id: 23, at, after: incident(1) }] })
  })

  it('keeps directory names and Bedrock IDs in current, details and history, not contact fields', async () => {
    const model = 'us.anthropic.claude-3-5-sonnet-20241022-v2:0'
    const lane = incident(1, { type_code: 'LANE_DEAD', scope_type: 'group_model', evidence: { group_id: 7, model } })
    const account = incident(2, { acknowledged_by: 42, acknowledged_at: at, acknowledged_name: '  ', members: lane.members.slice(0, 1) })
    const w = panel([lane, account])
    await w.setProps({ names: { accounts: { '1': 'fixture.ops@example.test', '2': 'site.test', '3': 'sk-test1234567' }, groups: { '7': 'Grok-heavy.snap' } } })
    api.incident.mockResolvedValue({ item: lane, events: [{ id: 1, action: 'acknowledge', actor_id: 42, actor_name: 'private@example.test', at, after: lane }] })
    api.incidents.mockResolvedValue({ items: [lane, account].map(x => ({ ...x, status: 'resolved', closed_at: at })), has_more: false })
    for (const history of [false, true]) {
      if (history) await w.get('[data-testid=incident-tab-history]').trigger('click')
      await flushPromises()
      expect(w.text()).toContain('Grok-heavy.snap')
      expect(w.text()).toContain(model)
      expect(w.text()).toContain('fixture.ops@example.test')
      expect(w.text()).toContain('操作人 #42')
      await w.get('[data-testid=incident-summary]').trigger('click')
      await flushPromises()
      expect(w.get('[data-testid=incident-members]').text()).toContain('fixture.ops@example.test')
      expect(w.text()).not.toMatch(/private@|site[.]test|sk-test/)
    }
    expect(commonName(['alice@example.test', 'bob@example.test'])).toBe('')
    expect(commonName(['AzureSky.ops-01', 'AzureSky.ops-02'])).toBe('AzureSky')
  })
  it('keeps short dotted group and account names in summaries and member details', async () => {
    const lane = incident(1, { type_code: 'LANE_DEAD', scope_type: 'group_model', evidence: { group_id: 7 } })
    const account = incident(2, { members: lane.members.slice(0, 1) })
    const w = panel([lane, account])
    await w.setProps({ accountId: undefined, names: { accounts: { '1': 'claude.pro' }, groups: { '7': 'East team.claude.pro 01' } } })
    expect(w.findAll('strong').map(el => el.text())).toEqual(['East team.claude.pro 01', 'claude.pro'])
    await w.findAll('[data-testid=incident-summary]')[1].trigger('click')
    await flushPromises()
    expect(w.get('[data-testid=incident-members]').text()).toContain('claude.pro')
    w.unmount()
  })

  it('allows short dotted directory labels without relaxing host, operator or free text filtering', () => {
    for (const kind of ['account', 'group'] as const) {
      for (const name of ['claude.pro', 'team.qa', 'team.us-01', 'Claude.pro 专线', '分组 East.team.ops']) {
        expect(displayName(name, kind)).toBe(name)
      }
      for (const raw of ['relay.io', 'api.company.ai 02', '运营 relay.com', 'relay.co.uk', 'test.cloud', 'relay.net:8848', 'relay.xyz', 'relay.snap/path', 'claude.\u200bpro']) {
        expect(displayName(raw, kind)).toBe('')
      }
    }
    for (const source of ['operator', 'text'] as const) {
      expect(displayName('claude.pro', source)).toBe('')
      expect(displayName('East team.claude.pro', source)).toBe('')
    }
  })

  it('distinguishes short business suffixes from the current site and sensitive labels', () => {
    for (const name of ['node.vip', 'gpt.max', 'prod.ops']) {
      for (const kind of ['account', 'group'] as const) {
        expect(displayName(name, kind)).toBe(name)
        expect(displayName(name, kind, 'https://' + name + ':8443')).toBe('')
        expect(displayName('https://' + name, kind)).toBe('')
      }
      expect(displayName('user@' + name, 'account', 'https://' + name)).toBe('')
      expect(displayName(name, 'operator')).toBe('')
      expect(displayName(name, 'text')).toBe('')
    }
  })

  it('checks the same-site host before accepting authorized email-style account names', () => {
    const site = 'https://Claude.Pro:8443/v1'
    for (const raw of ['claude.pro', 'East claude.pro 02', 'fixture@claude.pro', 'fixture＠ＣＬＡＵＤＥ．ＰＲＯ']) {
      expect(displayName(raw, 'account', site)).toBe('')
    }
    expect(displayName('fixture@example.test', 'account', site)).toBe('fixture@example.test')
  })

  it('distinguishes site identifiers from names by their source', () => {
    for (const [raw, source] of [['Grok-heavy.snap', 'group'], ['BrightSky.alpha', 'account'], ['us.anthropic.claude-3-5-sonnet-20241022-v2:0', 'model'], ['global.anthropic.claude-sonnet-4-20250514-v1:0', 'model'], ['team.chat-v2.1', 'model'], ['Claude.sonnet-v4', 'model']] as const) {
      expect(displayName(raw, source)).toBe(raw)
    }
    expect(displayName('relay.snap', 'account', 'https://RELAY.snap:8443/#123')).toBe('')
    expect(displayName('relay.snap-02', 'account', 'https://relay.snap')).toBe('')
    expect(displayName('tenant.internal', 'group')).toBe('')
    for (const host of ['relay.a1', 'localhost', 'relay.snap', '[::1]']) {
      expect(displayName(host, 'account', 'https://' + host + ':8443')).toBe('')
    }
    expect(commonName(['Name＠example.test', 'Name＠example.test'])).toBe('')
    expect(displayName('myToken-synthetic1234567', 'group')).toBe('')
    for (const kind of ['text', 'operator', 'model', 'group'] as const) expect(displayName('person@example.test', kind)).toBe('')
    for (const kind of ['text', 'account', 'operator', 'model', 'group'] as const) {
      for (const raw of ['sk-fixture123456', 'ｓｋ－fixture123456', 'https://host.test/q', 'name@host.test/x', 'Bearer synthetic123456789', 'a.test/v1', '127.0.0.1', 'ops.example.com']) expect(displayName(raw, kind)).toBe('')
    }
  })
  it('does not lift privacy restrictions for untrusted labels', () => {
    for (const text of ['https://api.example.test/q', 'tenant.test', 'ops@example.test', 'sk-test123456', 'Bearer abcdefghi', '']) {
      expect(displayName(text)).toBe('')
    }
    expect(commonName(['', 'Aurora'])).toBe('')
  })
  it('keeps all site members visible and requires a reason for a versioned dismissal', async () => {
    const w = panel([incident(1)])
    expect(w.text()).toContain('1/5')
    await w.get('article button').trigger('click')
    await flushPromises()
    expect(w.findAll('article a')).toHaveLength(5)
    expect(w.text()).toContain('操作人 #23')
    expect(w.text()).toContain('读数')
    const close = w.findAll('button').find(b => b.text() === '人工关闭')!
    expect(close.attributes('disabled')).toBeDefined()
    w.getComponent(Select).vm.$emit('update:modelValue', 'false_positive')
    await flushPromises()
    await close.trigger('click')
    expect(api.incidentAction).not.toHaveBeenCalled()
    w.getComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()
    expect(api.incidentAction).toHaveBeenCalledWith(1, 12, 'dismiss', 'false_positive')
    expect(w.emitted('changed')).toHaveLength(1)
  })
  it('separates suppressed, verifying, P3 and historical episodes', async () => {
    const w = panel([incident(1, { status: 'snoozed', snooze_until: at }), incident(2, {
      type_code: 'SUCCESS_RATE_LOW', status: 'verifying', evidence: { ok_15m: 90, fail_15m: 10, ok_24h: 123, min_samples: 50 }
    }), incident(3, { priority: 'P3', type_code: 'ZERO_WEIGHT' })])
    const tab = (name: string) => w.findAll('button').find(b => b.text().startsWith(name))!.trigger('click')
    expect(w.findAll('article')).toHaveLength(0)
    await tab('已暂停提醒')
    expect(w.get('article').text()).toContain('已暂停提醒')
    await tab('正在确认是否恢复')
    expect(w.get('article').text()).toContain('15 分钟失败 10/100')
    expect(w.get('article').text()).toContain('24 小时背景：成功 123')
    await tab('提示')
    await w.get('article button').trigger('click')
    await flushPromises()
    expect(w.find('select').exists()).toBe(false)
    api.incidents.mockResolvedValue({ has_more: false, items: [incident(4, { status: 'dismissed', closed_at: at }), incident(5, { status: 'resolved', closed_at: at })] })
    await tab('历史')
    await flushPromises()
    expect(api.incidents).toHaveBeenCalledWith(1, undefined, undefined)
    expect(w.text()).toContain('已恢复')
    expect(w.text()).toContain('人工关闭')
  })

  it('separates active, pending and released members and translates policy', async () => {
    const x = incident(1)
    x.members[1].result = 'unknown'
    x.members[1].released_at = undefined
    const w = panel([x, incident(2, { type_code: 'SUCCESS_RATE_LOW', scope_type: 'account', evidence: { basis: 'dispatch.rules.min_sample' } })])
    expect(w.text()).toContain('余额预警 1')
    expect(w.text()).toContain('等候新读数 1')
    expect(w.text()).toContain('已解除 3')
    await w.get('article button').trigger('click')
    expect(w.text()).toContain('$5.00')
    await w.findAll('article [data-testid=incident-summary]')[1].trigger('click')
    expect(w.text()).not.toContain('undefined')
    expect(w.text()).not.toContain('dispatch.rules')
    expect(w.text()).toContain('调度健康规则')
  })

  it('keeps older events during polling and ignores a late response after a switch', async () => {
    const w = panel([incident(1), incident(2)])
    const ev = (id: number) => ({ id, action: 'acknowledge', actor_id: id, actor_name: 'Operator' + id, at, after: incident(1) })
    const page = { has_more: true, events: Array.from({ length: 50 }, (_, i) => ev(60 - i)) }
    api.incident.mockResolvedValueOnce(page).mockResolvedValueOnce({ events: [ev(10)] })
    await w.get('article button').trigger('click')
    await flushPromises()
    await w.findAll('button').find(b => b.text().includes('更早的记录'))!.trigger('click')
    await flushPromises()
    let resolve!: (p: typeof page) => void
    api.incident.mockReturnValueOnce(new Promise(r => { resolve = r }))
    await w.setProps({ items: [incident(1, { version: 13 }), incident(2)] })
    expect(w.text()).toContain('Operator10')
    resolve(page)
    await flushPromises()
    expect(w.text()).toContain('Operator10')
    let late!: (p: typeof page) => void
    api.incident.mockReturnValueOnce(new Promise(r => { late = r }))
    await w.setProps({ items: [incident(1, { version: 14 }), incident(2)] })
    await w.findAll('article [data-testid=incident-summary]')[1].trigger('click')
    late(page)
    await flushPromises()
    expect(w.text()).not.toContain('Operator10')
    expect(w.text()).not.toContain('Operator60')
    expect(w.text()).toContain('操作人 #23')
  })

  it('makes acknowledgement cancellable, versioned, single-shot and distinct from account actions', async () => {
    const w = panel([incident(13)])
    expect(w.text()).not.toContain('#13')
    expect(w.text()).not.toContain('site.test')
    expect(w.text()).toContain('余额预警')
    expect(w.text()).not.toContain('暂停常规分配')
    await w.get('article button').trigger('click')
    expect(w.text()).toContain('事项编号：13')
    const ack = w.get('[data-testid=incident-ack]')
    await ack.trigger('click')
    const dialog = w.getComponent(ConfirmDialog)
    expect(dialog.props('message')).toContain('不会暂停提醒、关闭事项或恢复分配')
    dialog.vm.$emit('cancel')
    await flushPromises()
    expect(api.incidentAction).not.toHaveBeenCalled()
    expect(w.emitted('changed')).toBeUndefined()
    await ack.trigger('click')
    await w.setProps({ items: [incident(13, { version: 17 })] })
    dialog.vm.$emit('confirm')
    expect(api.incidentAction).not.toHaveBeenCalled()
    expect(w.text()).toContain('事项已更新')
    await ack.trigger('click')
    dialog.vm.$emit('confirm')
    dialog.vm.$emit('confirm')
    await flushPromises()
    expect(api.incidentAction).toHaveBeenCalledTimes(1)
    expect(api.incidentAction).toHaveBeenCalledWith(13, 17, 'acknowledge', undefined)
    expect(w.text()).toContain('检测和提醒继续')
    w.unmount()
  })

  it('separates active site membership, historical membership, account and route platforms', async () => {
    const site = incident(13, { priority: 'P0', platform: 'other' })
    site.members[0].evidence.blocked = true
    site.members[1].platform = 'other'
    const lane = incident(14, { scope_type: 'group_model', platform: 'composite', type_code: 'LANE_DEAD' })
    const account = incident(15, { scope_type: 'account', platform: 'other' })
    expect(matchesPlatform(site, 'other')).toBe(false)
    expect(matchesPlatform(site, 'other', true)).toBe(true)
    expect(matchesPlatform(lane, 'anthropic')).toBe(false)
    expect(matchesPlatform(account, 'anthropic')).toBe(false)
    const w = panel([site, lane, account])
    await w.setProps({ accountId: undefined, platform: 'anthropic', names: { accounts: { 1: '永安-1', 2: '永安-2', 3: '永安-3', 4: '永安-4', 5: '永安-5' }, groups: {} } })
    expect(w.findAll('article')).toHaveLength(1)
    expect(w.get('strong').text()).toBe('永安')
    expect(w.text()).toContain('1 个账号因余额不足暂停常规分配')
    expect(w.text()).toContain('受影响 1 个，整单涉及 5 个账号')
    await w.get('article button').trigger('click')
    expect(w.text()).toContain('操作作用于整条事项')
    await w.setProps({ platform: '' })
    expect(w.findAll('article')).toHaveLength(3)
    expect(w.find('[data-testid=incident-members]').exists()).toBe(false)
    w.unmount()
  })

  it('does not describe a key replacement as a top-up or stale P0 as a current outage', async () => {
    const w = panel([incident(1, { type_code: 'KEY_INVALID', scope_type: 'account' })])
    await w.get('article button').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('更换密钥后')
    expect(w.text()).not.toContain('充值')
    const site = incident(13, { priority: 'P0', result: 'unknown' })
    site.members[0].result = 'unknown'
    site.members[0].priority = 'P0'
    site.members[0].evidence.blocked = true
    await w.setProps({ items: [site] })
    expect(w.text()).toContain('上次余额不足')
    expect(w.text()).toContain('等候新读数')
    const second = { ...site.members[1], released_at: undefined, priority: 'P1', result: 'abnormal' }
    await w.setProps({ items: [{ ...site, result: 'abnormal', members: [site.members[0], second] }] })
    expect(w.text()).toContain('余额预警')
    expect(w.text()).not.toMatch(/余额不足|暂停常规分配/)
    w.unmount()
  })

  it('uses conservative names and does not turn URLs, credential-like strings or generic labels into titles', () => {
    expect(commonName(['East Aurora 01', 'West Aurora 03'])).toBe('Aurora')
    expect(commonName(['天河一号', '天河二号'])).toBe('天河')
    expect(commonName(['Northwind', 'Northwind'])).toBe('Northwind')
    for (const pair of [['API-01', 'API-02'], ['备用账号1', '备用账号2'], ['12345', '12345'], ['上游-123', '上游-456'], ['OpenAI A', 'OpenAI B'], ['North', 'South'], ['天河', '']]) {
      expect(commonName(pair)).toBe('')
    }
    expect(displayName('账户' + '天'.repeat(240))).toHaveLength(242)
    expect(displayName('sk-test123456789')).toBe('')
    expect(displayName('https://site.test/v1')).toBe('')
  })

  it('resets history cursor between platforms and ignores stale responses while preserving polled pages', async () => {
    const w = panel([])
    const closed = (id: number) => incident(id, { status: 'resolved', closed_at: at, members: [{ ...incident(id).members[0], account_id: id }] })
    const first = Array.from({ length: 50 }, (_, i) => closed(101 - i))
    api.incidents.mockResolvedValueOnce({ items: first, has_more: true })
      .mockResolvedValueOnce({ items: [closed(51)], has_more: false })
      .mockResolvedValueOnce({ items: first, has_more: true })
    await w.get('[data-testid=incident-tab-history]').trigger('click')
    await flushPromises()
    await w.get('[data-testid=older-incidents]').trigger('click')
    await flushPromises()
    expect(api.incidents).toHaveBeenLastCalledWith(1, 52, undefined)
    await w.setProps({ items: [incident(19)] })
    await flushPromises()
    expect(w.findAll('article')).toHaveLength(51)
    expect(w.text()).toContain('已到末页')
    let late!: (x: unknown) => void
    api.incidents.mockReturnValueOnce(new Promise(r => { late = r })).mockResolvedValueOnce({ items: [], has_more: false })
    await w.setProps({ platform: 'openai' })
    await w.setProps({ platform: 'gemini' })
    late({ items: first, has_more: true })
    await flushPromises()
    expect(api.incidents).toHaveBeenLastCalledWith(1, undefined, 'gemini')
    expect(w.findAll('article')).toHaveLength(0)
    expect(w.text()).toContain('此范围暂无事项')
    w.unmount()
  })

  it.each([50, 51, 100, 101])('pages through %i rows without duplicates, missing IDs or an empty extra page', async n => {
    const data = Array.from({ length: n }, (_, i) => ({ id: n - i }))
    const fetch = vi.fn(async (before?: number) => {
      const rest = data.filter(x => !before || x.id < before)
      return { items: rest.slice(0, 50), has_more: rest.length > 50 }
    })
    const page = incidentCursor(fetch)
    await page.refresh()
    while (page.more.value && fetch.mock.calls.length < 4) await page.next()
    expect(fetch).toHaveBeenCalledTimes(Math.ceil(n / 50))
    expect(page.rows.value).toEqual(data)
    expect(page.more.value).toBe(false)
  })

  it('shows a prior acknowledgement rather than the most recent operator and does not assert recovery after departure', async () => {
    const x = incident(7, { status: 'acknowledged', actor_id: 3, acknowledged_at: at, acknowledged_by: 8, acknowledged_name: 'Anna' })
    const w = panel([x])
    expect(w.text()).toContain('Anna #8 已知晓')
    expect(w.text()).not.toContain('#3')
    const exited = { ...x, status: 'resolved', close_reason: 'verified', closed_at: at,
      members: x.members.map(m => ({ ...m, released_at: at, release_reason: 'deleted' })) }
    api.incidents.mockResolvedValueOnce({ items: [exited], has_more: false })
    await w.get('[data-testid=incident-tab-history]').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('已退出检测范围')
    expect(w.text()).not.toContain('已恢复')
    w.unmount()
  })

  it('keeps waiting for fresh samples distinct from observing recovery and hides unknown receipt codes', async () => {
    const x = incident(1, { type_code: 'SUCCESS_RATE_LOW', result: 'unknown', evidence: { window: 'quiet', reason: 'unmapped_private_key' } })
    const w = panel([x])
    expect(w.get('article').text()).toContain('等待新样本')
    expect(w.get('article').text()).not.toContain('正在确认是否恢复')
    await w.setProps({ items: [{ ...x, status: 'verifying', verify_at: at }] })
    await w.get('[data-testid=incident-tab-checking]').trigger('click')
    expect(w.get('article').text()).toContain('仍需新的成功请求')
    api.incident.mockResolvedValueOnce({ events: [{ id: 10, at, action: 'internal_receipt', after: x }], has_more: false })
    await w.get('article button').trigger('click')
    await flushPromises()
    expect(w.text()).not.toMatch(/internal_receipt|unmapped_private_key|验证中/)
    w.unmount()
  })

  it('explains a dead lane by reason and shows 24h traffic without promising recovery too early', async () => {
    const base = { type_code: 'LANE_DEAD' as const, scope_type: 'group_model' as const, priority: 'P2' as const,
      evidence: { group_id: 7, model: 'gpt-6-luna', ok_24h: 0, fail_24h: 53, latest_sample: at } }
    const here = incident(1, { ...base, evidence: { ...base.evidence, lane_reason: 'no_candidate', supported_elsewhere: true } })
    const w = panel([here])
    expect(w.get('article').text()).toContain('分组里没有账号支持此模型')
    expect(w.get('article').text()).toContain('其他分组有')
    expect(w.get('article').text()).toContain('近 24 小时成功 0 次、失败 53 次')
    await w.setProps({ items: [incident(1, { ...base, priority: 'P3', evidence: { ...base.evidence, lane_reason: 'no_candidate' } })] })
    await w.get('[data-testid=incident-tab-tips]').trigger('click')
    expect(w.get('article').text()).toContain('平台未提供此模型')
    await w.setProps({ items: [incident(1, { ...base, priority: 'P0', result: 'abnormal',
      evidence: { ...base.evidence, lane_reason: 'model_unavailable' } })] })
    await w.get('[data-testid=incident-tab-current]').trigger('click')
    expect(w.get('article').text()).toContain('上游没有此模型（404）')
    expect(w.get('article').text()).toContain('出现成功请求后会自动确认恢复')
    await w.setProps({ items: [incident(1, { ...base, priority: 'P0', result: 'unknown',
      evidence: { ...base.evidence, lane_reason: 'model_unavailable' } })] })
    expect(w.get('article').text()).toContain('等候一次成功请求')
    expect(w.get('article').text()).toContain('还需要一次真实成功请求')
    w.unmount()
  })
})
