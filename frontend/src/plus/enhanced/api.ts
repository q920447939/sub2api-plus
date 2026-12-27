/**
 * [plus] 增强配置 · 首帧过滤 API（管理端）
 * 响应拦截器会拆掉 {code,data} 外壳，这里拿到的就是 data。
 */
import { apiClient } from '@/api/client'

const A = '/plus/admin/first-frame'

export interface FirstFrameConfig {
  enabled: boolean
  groups?: Record<string, boolean>
  group_accounts?: Record<string, Record<string, boolean>>
  ungrouped_accounts?: Record<string, boolean>
}

export interface FirstFramePlatformSummary {
  platform: string
  display_name: string
  applicable?: boolean
  supports_groups: boolean
  supports_accounts: boolean
  group_count: number
  active_group_count: number
  group_enabled_count: number
  account_count: number
  active_account_count: number
  account_enabled_count: number
}

export interface FirstFrameOverview {
  config: FirstFrameConfig
  version: number
  platforms: FirstFramePlatformSummary[]
}

export type FirstFrameEffectiveSource =
  | 'global_off'
  | 'group_off'
  | 'account_off'
  | 'need_account_on'
  | 'need_group_on'
  | 'partial_accounts'
  | 'both_on'
  | 'ungrouped_account_on'
  | 'not_applicable'

export interface FirstFrameGroupRow {
  id: number
  name: string
  platform: string
  applicable?: boolean
  status: string
  account_count: number
  enabled_account_count: number
  enabled: boolean
  effective: boolean
  effective_mode: 'on' | 'partial' | 'pending_account' | 'off'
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
  enabled: boolean
  account_enabled: boolean
  effective: boolean
}

export interface FirstFramePlatformGroupOption {
  id: number
  name: string
  platform: string
  status: string
  enabled: boolean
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
  enabled: boolean
  effective: boolean
  effective_mode: 'on' | 'off'
  effective_source: FirstFrameEffectiveSource
}

export interface FirstFrameAccountListView {
  config: FirstFrameConfig
  version: number
  platform: string
  applicable?: boolean
  selected_group: string
  selected_group_name: string
  selected_group_enabled: boolean
  ungrouped_account_count: number
  platform_groups: FirstFramePlatformGroupOption[]
  items: FirstFrameAccountRow[]
  total: number
  page: number
  page_size: number
}

export const firstFrameApi = {
  overview: async () => (await apiClient.get<FirstFrameOverview>(`${A}/settings`)).data,
  saveGlobal: async (req: {
    enabled: boolean
    groups?: Record<string, boolean>
    group_accounts?: Record<string, Record<string, boolean>>
    ungrouped_accounts?: Record<string, boolean>
    version: number
  }) => (await apiClient.put<{ version: number }>(`${A}/settings`, req)).data,
  listGroups: async (params: {
    platform: string
    status?: string
    override?: string
    search?: string
    page?: number
    page_size?: number
  }) => (await apiClient.get<FirstFrameGroupListView>(`${A}/groups`, { params })).data,
  setGroup: async (id: number, value: boolean) =>
    (await apiClient.put<{ id: number; value: boolean }>(`${A}/groups/${id}`, { value })).data,
  setGroupsBatch: async (ids: number[], value: boolean) =>
    (await apiClient.put<{ updated: number; value: boolean }>(`${A}/groups/batch`, { ids, value })).data,
  listAccounts: async (params: {
    platform: string
    group_id?: string
    status?: string
    override?: string
    search?: string
    page?: number
    page_size?: number
  }) => (await apiClient.get<FirstFrameAccountListView>(`${A}/accounts`, { params })).data,
  setAccount: async (groupId: string, id: number, value: boolean) =>
    (await apiClient.put<{ id: number; group_id: string; value: boolean }>(`${A}/accounts/${id}`, {
      group_id: groupId,
      value
    })).data,
  setAccountsBatch: async (groupId: string, ids: number[], value: boolean) =>
    (await apiClient.put<{ updated: number; group_id: string; value: boolean }>(`${A}/accounts/batch`, {
      group_id: groupId,
      ids,
      value
    })).data
}
