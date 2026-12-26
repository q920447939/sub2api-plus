/**
 * [plus] 增强配置 · 首帧过滤 API（管理端）
 * 响应拦截器会拆掉 {code,data} 外壳，这里拿到的就是 data。
 */
import { apiClient } from '@/api/client'

const A = '/plus/admin/first-frame'

export interface FirstFrameConfig {
  enabled: boolean
  groups?: Record<string, boolean>
}

export interface FirstFramePlatformSummary {
  platform: string
  display_name: string
  applicable?: boolean
  supports_groups: boolean
  supports_accounts: boolean
  group_count: number
  active_group_count: number
  group_override_count: number
  account_count: number
  active_account_count: number
  account_override_count: number
}

export interface FirstFrameOverview {
  config: FirstFrameConfig
  version: number
  platforms: FirstFramePlatformSummary[]
}

export type FirstFrameEffectiveSource =
  | 'global_off'
  | 'group_on'
  | 'group_off'
  | 'account_on'
  | 'account_off'
  | 'inherit_group'
  | 'inherit_group_partial'
  | 'inherit_global'
  | 'not_applicable'

export interface FirstFrameGroupRow {
  id: number
  name: string
  platform: string
  applicable?: boolean
  status: string
  account_count: number
  account_override_count: number
  explicit: boolean | null // null = 继承全局
  effective: boolean
  effective_source: FirstFrameEffectiveSource
}

export interface FirstFrameGroupListView {
  config: FirstFrameConfig
  version: number
  platform: string
  applicable?: boolean
  items: FirstFrameGroupRow[]
  total: number
  page: number
  page_size: number
}

export interface FirstFrameAccountGroupBrief {
  id: number
  name: string
  platform: string
  status: string
  effective: boolean
}

export interface FirstFramePlatformGroupOption {
  id: number
  name: string
  platform: string
  status: string
  account_count: number
}

export type FirstFrameRuntimeStatus =
  | 'active'
  | 'unschedulable'
  | 'temp_unschedulable'
  | 'rate_limited'
  | 'error'
  | 'expired'
  | 'inactive'

export interface FirstFrameAccountRow {
  id: number
  name: string
  platform: string
  applicable?: boolean
  type: string
  status: string
  schedulable: boolean
  runtime_status: FirstFrameRuntimeStatus
  groups: FirstFrameAccountGroupBrief[]
  explicit: boolean | null // null = 继承上级
  effective: boolean
  effective_mode: 'on' | 'off' | 'partial'
  effective_source: FirstFrameEffectiveSource
}

export interface FirstFrameAccountListView {
  config: FirstFrameConfig
  version: number
  platform: string
  applicable?: boolean
  platform_groups: FirstFramePlatformGroupOption[]
  items: FirstFrameAccountRow[]
  total: number
  page: number
  page_size: number
}

export const firstFrameApi = {
  overview: async () => (await apiClient.get<FirstFrameOverview>(`${A}/settings`)).data,
  saveGlobal: async (req: { enabled: boolean; groups?: Record<string, boolean>; version: number }) =>
    (await apiClient.put<{ version: number }>(`${A}/settings`, req)).data,
  listGroups: async (params: {
    platform: string
    status?: string
    override?: string
    search?: string
    page?: number
    page_size?: number
  }) => (await apiClient.get<FirstFrameGroupListView>(`${A}/groups`, { params })).data,
  setGroup: async (id: number, value: boolean | null) =>
    (await apiClient.put<{ id: number; value: boolean | null }>(`${A}/groups/${id}`, { value })).data,
  setGroupsBatch: async (ids: number[], value: boolean | null) =>
    (await apiClient.put<{ updated: number; value: boolean | null }>(`${A}/groups/batch`, { ids, value })).data,
  listAccounts: async (params: {
    platform: string
    group_id?: string
    status?: string
    override?: string
    search?: string
    page?: number
    page_size?: number
  }) => (await apiClient.get<FirstFrameAccountListView>(`${A}/accounts`, { params })).data,
  setAccount: async (id: number, value: boolean | null) =>
    (await apiClient.put<{ id: number; value: boolean | null }>(`${A}/accounts/${id}`, { value })).data,
  setAccountsBatch: async (ids: number[], value: boolean | null) =>
    (await apiClient.put<{ updated: number; value: boolean | null }>(`${A}/accounts/batch`, { ids, value })).data
}
