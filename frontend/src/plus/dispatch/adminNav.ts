// [plus] 管理端侧边栏「上游调度台」分组；AppSidebar 只引用这一项。
import { DISPATCH_BASE } from './routes'
import { AdjustIcon, AuditIcon, ConfigIcon, DispatchIcon, OverviewIcon, RunsIcon, SummaryIcon, WhyIcon } from './navIcon'

export const dispatchAdminNav = {
  path: DISPATCH_BASE,
  label: '上游调度台',
  icon: DispatchIcon,
  expandOnly: true,
  children: [
    { path: `${DISPATCH_BASE}/overview`, label: '调度总览', icon: SummaryIcon },
    { path: `${DISPATCH_BASE}/board`, label: '上游账号', icon: OverviewIcon },
    { path: `${DISPATCH_BASE}/records`, label: '调度记录', icon: AdjustIcon },
    { path: `${DISPATCH_BASE}/explain`, label: '调度诊断', icon: WhyIcon },
    { path: `${DISPATCH_BASE}/runs`, label: '检测记录', icon: RunsIcon },
    { path: `${DISPATCH_BASE}/audit`, label: '操作日志', icon: AuditIcon },
    { path: `${DISPATCH_BASE}/config`, label: '调度配置', icon: ConfigIcon }
  ]
}
