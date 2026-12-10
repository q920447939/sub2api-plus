// [plus] 上游调度台路由（只有管理端）。router/index.ts 只展开 plusDispatchRoutes 这一个数组。
import type { RouteRecordRaw } from 'vue-router'

export const DISPATCH_BASE = '/admin/dispatch'

// nav：详情页（分组详情、账号详情）没有自己的菜单项，侧边栏高亮它所属的菜单（AppSidebar 里标了 [plus] 的两处读 meta.plusNav）
const admin = (path: string, name: string, title: string, component: () => Promise<unknown>, nav?: string): RouteRecordRaw => ({
  path: `${DISPATCH_BASE}/${path}`,
  name,
  component: component as RouteRecordRaw['component'],
  meta: { requiresAuth: true, requiresAdmin: true, title, ...(nav ? { plusNav: `${DISPATCH_BASE}/${nav}` } : {}) }
} as RouteRecordRaw)

export const plusDispatchRoutes: RouteRecordRaw[] = [
  { path: DISPATCH_BASE, redirect: `${DISPATCH_BASE}/overview` },
  admin('overview', 'PlusDispatchOverview', '调度总览', () => import('./views/OverviewView.vue')),
  admin('group/:id', 'PlusDispatchGroup', '分组详情', () => import('./views/GroupView.vue'), 'overview'),
  admin('board', 'PlusDispatchBoard', '上游账号', () => import('./views/BoardView.vue')),
  admin('account/:id', 'PlusDispatchAccount', '账号详情', () => import('./views/AccountView.vue'), 'board'),
  admin('records', 'PlusDispatchRecords', '调度记录', () => import('./views/RecordsView.vue')),
  admin('explain', 'PlusDispatchExplain', '调度依据', () => import('./views/ExplainView.vue')),
  // 旧地址（书签、站内链接）：流量分配、自动处置已并入调度总览、分组页和调度记录
  { path: `${DISPATCH_BASE}/allocation`, redirect: `${DISPATCH_BASE}/overview` },
  { path: `${DISPATCH_BASE}/changes`, redirect: `${DISPATCH_BASE}/records` },
  { path: `${DISPATCH_BASE}/actions`, redirect: { path: `${DISPATCH_BASE}/records`, query: { tab: 'runtime' } } },
  { path: `${DISPATCH_BASE}/runtime`, redirect: { path: `${DISPATCH_BASE}/records`, query: { tab: 'runtime' } } },
  admin('runs', 'PlusDispatchRuns', '检测记录', () => import('./views/RunsView.vue')),
  admin('config', 'PlusDispatchConfig', '调度配置', () => import('./views/ConfigView.vue')),
  admin('audit', 'PlusDispatchAudit', '操作日志', () => import('./views/AuditView.vue'))
]
