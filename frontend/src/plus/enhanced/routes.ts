// [plus] 增强配置路由（只有管理端）。后续新增增强项直接在这里加子路径。
import type { RouteRecordRaw } from 'vue-router'

export const ENHANCED_BASE = '/admin/enhanced-config'
export const FIRST_FRAME_PATH = `${ENHANCED_BASE}/first-frame`

export const plusEnhancedRoutes: RouteRecordRaw[] = [
  { path: ENHANCED_BASE, redirect: FIRST_FRAME_PATH },
  {
    path: FIRST_FRAME_PATH,
    name: 'PlusEnhancedFirstFrame',
    component: () => import('./views/FirstFrameView.vue'),
    meta: { requiresAuth: true, requiresAdmin: true, title: '首帧过滤' }
  }
]
