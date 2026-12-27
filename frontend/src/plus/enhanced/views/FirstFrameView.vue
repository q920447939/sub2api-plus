<!-- [plus] 增强配置 · 首帧过滤：清除上游占位/伪造的首帧事件（总开关 ∧ 分组 ∧ 账号 三级默认关闭门禁，分 Tab 按平台与分组精准管理） -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="first-frame-settings">
      <!-- 初次加载 / 全局失败提示 -->
      <div v-if="!overview && overviewLoading" class="card flex items-center justify-center gap-2.5 py-16 text-sm text-gray-500 dark:text-dark-300">
        <LoadingSpinner size="sm" />
        <span>正在加载首帧过滤配置…</span>
      </div>
      <div v-else-if="!overview && overviewError" class="card flex flex-col items-center justify-center gap-3 py-16 text-center">
        <p class="text-sm text-red-600 dark:text-red-400">{{ overviewError }}</p>
        <button type="button" class="btn btn-secondary btn-sm" @click="initPage">重试</button>
      </div>

      <template v-else-if="overview">
        <!-- 1. 顶部全局总开关卡片（仅做总闸门，打开总开关不会默认强开任何分组或账号） -->
        <div class="card divide-y divide-gray-100 dark:divide-dark-700">
          <div class="flex flex-wrap items-center gap-4 px-5 py-4">
            <div class="min-w-0 flex-1">
              <div class="flex items-center gap-2.5">
                <span class="text-[15px] font-semibold text-gray-900 dark:text-white">首帧过滤总开关</span>
                <span :class="['badge', overview.config.enabled ? 'badge-success' : 'badge-gray']">
                  {{ overview.config.enabled ? '已开启' : '已关闭' }}
                </span>
              </div>
              <p class="mt-1 text-xs leading-relaxed text-gray-500 dark:text-dark-300">
                开启后作为全局总闸门（不会自动开启任何未配置的分组或账号）；仅当请求命中的分组与账号均显式开启时，网关才自动剥离上游抢首字的占位首帧并在仅返回占位时自动换号重试。
              </p>
            </div>
            <div class="flex items-center gap-3">
              <span :class="{ 'pointer-events-none opacity-50': savingGlobal }">
                <Toggle
                  :model-value="overview.config.enabled"
                  data-testid="first-frame-global-toggle"
                  @update:model-value="saveGlobal($event)"
                />
              </span>
            </div>
          </div>
          <div
            class="flex flex-wrap items-center justify-between gap-2 px-5 py-2.5 text-xs"
            :class="
              overview.config.enabled
                ? 'text-gray-500 dark:text-dark-300'
                : 'bg-amber-50/70 text-amber-700 dark:bg-amber-900/15 dark:text-amber-300'
            "
          >
            <span>
              <template v-if="overview.config.enabled">
                生效规则：<b class="text-gray-900 dark:text-white">总开关已开启 + 所属分组已开启 + 命中账号已开启</b>（分组与账号默认均关闭，新建分组/账号亦默认关闭）
              </template>
              <template v-else>
                当前总开关已关闭，所有分组与账号均不执行首帧过滤；分组与账号默认均为关闭，你可提前按需开启目标分组与账号，打开总开关后仅对同时开启的「分组 + 账号」生效。
              </template>
            </span>
            <span v-if="totalEnabledSummary" class="text-gray-400 dark:text-dark-400">
              {{ totalEnabledSummary }}
            </span>
          </div>
        </div>

        <!-- 2. Tab 切换栏（分组配置 / 账号配置） -->
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700" role="tablist">
            <button
              type="button"
              role="tab"
              data-testid="first-frame-tab-groups"
              :aria-selected="activeTab === 'groups'"
              class="inline-flex items-center gap-2 rounded-md px-4 py-1.5 text-sm transition-colors"
              :class="
                activeTab === 'groups'
                  ? 'bg-white font-medium text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white'
                  : 'text-gray-500 hover:text-gray-700 dark:text-dark-300 dark:hover:text-white'
              "
              @click="switchTab('groups')"
            >
              <span>分组配置</span>
              <span
                v-if="currentPlatformSummary"
                class="rounded-full bg-gray-100 px-1.5 py-0.5 text-xs font-normal text-gray-600 dark:bg-dark-700 dark:text-dark-200"
              >
                {{ currentPlatformSummary.group_count }}
              </span>
            </button>
            <button
              type="button"
              role="tab"
              data-testid="first-frame-tab-accounts"
              :aria-selected="activeTab === 'accounts'"
              class="inline-flex items-center gap-2 rounded-md px-4 py-1.5 text-sm transition-colors"
              :class="
                activeTab === 'accounts'
                  ? 'bg-white font-medium text-gray-900 shadow-sm dark:bg-dark-900 dark:text-white'
                  : 'text-gray-500 hover:text-gray-700 dark:text-dark-300 dark:hover:text-white'
              "
              @click="switchTab('accounts')"
            >
              <span>账号配置</span>
              <span
                v-if="currentAccountPlatformSummary"
                class="rounded-full bg-gray-100 px-1.5 py-0.5 text-xs font-normal text-gray-600 dark:bg-dark-700 dark:text-dark-200"
              >
                {{ currentAccountPlatformSummary.account_count }}
              </span>
            </button>
          </div>

          <button
            type="button"
            class="btn btn-secondary"
            :disabled="listLoading"
            title="刷新当前列表"
            data-testid="first-frame-refresh"
            @click="refreshCurrentTab"
          >
            <Icon name="refresh" size="md" :class="listLoading ? 'animate-spin' : ''" />
          </button>
        </div>

        <!-- 3A. 分组配置 Tab -->
        <template v-if="activeTab === 'groups'">
          <!-- 筛选区：平台（必选） + 状态 + 开关状态 + 分组名称防抖搜索 -->
          <div class="card p-4">
            <div class="flex flex-wrap items-center gap-3">
              <div class="w-full sm:w-56" data-testid="first-frame-group-platform-select">
                <Select
                  :model-value="groupQuery.platform"
                  :options="groupPlatformOptions"
                  :searchable="false"
                  aria-label="选择分组平台"
                  @update:model-value="onGroupPlatformChange"
                >
                  <template #selected="{ option }">
                    <span v-if="option" class="inline-flex items-center gap-2">
                      <PlatformIcon v-if="option.value !== 'composite'" :platform="String(option.value)" size="xs" />
                      <Icon v-else name="swap" size="xs" class="text-cyan-600 dark:text-cyan-400" />
                      <span>{{ option.label }}</span>
                      <span
                        v-if="option.applicable === false"
                        class="rounded bg-gray-100 px-1.5 py-0.5 text-[11px] font-normal text-gray-500 dark:bg-dark-700 dark:text-dark-300"
                      >
                        暂不适用
                      </span>
                    </span>
                  </template>
                  <template #option="{ option, selected }">
                    <div class="flex w-full items-center justify-between gap-2">
                      <span class="inline-flex items-center gap-2 truncate">
                        <PlatformIcon v-if="option.value !== 'composite'" :platform="String(option.value)" size="xs" />
                        <Icon v-else name="swap" size="xs" class="text-cyan-600 dark:text-cyan-400" />
                        <span class="truncate">{{ option.label }}</span>
                        <span
                          v-if="option.applicable === false"
                          class="flex-shrink-0 rounded bg-gray-100 px-1.5 py-0.5 text-[11px] text-gray-500 dark:bg-dark-700 dark:text-dark-300"
                        >
                          暂不适用
                        </span>
                      </span>
                      <span class="inline-flex flex-shrink-0 items-center gap-1.5 text-xs text-gray-400 dark:text-dark-400">
                        <span>{{ option.count }} 个分组</span>
                        <Icon v-if="selected" name="check" size="sm" class="text-primary-500" :stroke-width="2" />
                      </span>
                    </div>
                  </template>
                </Select>
              </div>

              <div class="w-[calc(50%-0.375rem)] sm:w-36">
                <Select
                  :model-value="groupQuery.status"
                  :options="groupStatusOptions"
                  :searchable="false"
                  aria-label="分组状态筛选"
                  @update:model-value="onGroupFilterChange('status', $event)"
                />
              </div>

              <div class="w-[calc(50%-0.375rem)] sm:w-44">
                <Select
                  :model-value="groupQuery.override"
                  :options="switchFilterOptions"
                  :searchable="false"
                  aria-label="分组开关状态筛选"
                  @update:model-value="onGroupFilterChange('override', $event)"
                />
              </div>

              <div class="w-full sm:w-64">
                <SearchInput
                  v-model="groupQuery.search"
                  placeholder="搜索分组名称…"
                  @search="onGroupSearch"
                />
              </div>

              <button
                v-if="hasGroupFilterReset"
                type="button"
                class="btn btn-ghost btn-sm text-gray-500"
                @click="resetGroupFilters"
              >
                重置筛选
              </button>
            </div>
          </div>

          <!-- 不适用平台只读提示 -->
          <div
            v-if="!isCurrentGroupPlatformApplicable"
            data-testid="first-frame-platform-not-applicable-banner"
            class="flex items-center gap-2.5 rounded-xl border border-gray-200 bg-gray-50 px-4 py-2.5 text-xs text-gray-600 dark:border-dark-700 dark:bg-dark-800/80 dark:text-dark-300"
          >
            <Icon name="infoCircle" size="sm" class="flex-shrink-0 text-gray-400" />
            <span>
              当前平台 <b>{{ formatPlatformName(groupQuery.platform) }}</b> 走独立协议网关，暂不适用首帧过滤，下方仅做列表展示。
            </span>
          </div>

          <!-- 批量操作条 -->
          <div
            v-if="selectedGroupIds.length > 0"
            class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-primary-200 bg-primary-50/80 px-4 py-2.5 text-sm dark:border-primary-800/50 dark:bg-primary-900/20"
            data-testid="first-frame-group-bulk-bar"
          >
            <span class="font-medium text-primary-800 dark:text-primary-200">
              已选择 {{ selectedGroupIds.length }} 个分组
            </span>
            <div class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                class="btn btn-secondary btn-sm"
                :disabled="batchSaving"
                @click="applyGroupsBatch(true)"
              >
                批量开启
              </button>
              <button
                type="button"
                class="btn btn-secondary btn-sm"
                :disabled="batchSaving"
                @click="applyGroupsBatch(false)"
              >
                批量关闭
              </button>
              <button
                type="button"
                class="btn btn-ghost btn-sm text-gray-600 dark:text-dark-300"
                :disabled="batchSaving"
                @click="selectedGroupIds = []"
              >
                取消选择
              </button>
            </div>
          </div>

          <!-- 分组表格 -->
          <div class="card overflow-hidden p-0">
            <div class="overflow-x-auto">
              <table class="table min-w-[780px]">
                <thead>
                  <tr>
                    <th class="w-10">
                      <input
                        type="checkbox"
                        class="h-4 w-4 cursor-pointer rounded border-gray-300 text-primary-600 focus:ring-primary-500 disabled:cursor-not-allowed disabled:opacity-40"
                        :checked="allVisibleGroupsSelected"
                        :disabled="!selectableGroups.length"
                        aria-label="全选当前页分组"
                        @change="toggleSelectAllGroups($event)"
                      />
                    </th>
                    <th>分组名称</th>
                    <th>平台</th>
                    <th>状态</th>
                    <th>关联适用账号</th>
                    <th>当前生效</th>
                    <th class="w-36">过滤开关</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-if="groupsLoading && !groupList.length">
                    <td colspan="7" class="py-14 text-center text-sm text-gray-400">
                      <div class="inline-flex items-center gap-2">
                        <LoadingSpinner size="sm" />
                        <span>正在加载分组…</span>
                      </div>
                    </td>
                  </tr>
                  <tr v-else-if="!groupList.length">
                    <td colspan="7" class="py-14 text-center text-sm text-gray-400 dark:text-dark-400">
                      当前筛选条件下暂无分组
                    </td>
                  </tr>
                  <tr
                    v-for="g in groupList"
                    v-else
                    :key="g.id"
                    data-testid="first-frame-group-row"
                  >
                    <td>
                      <input
                        type="checkbox"
                        class="h-4 w-4 cursor-pointer rounded border-gray-300 text-primary-600 focus:ring-primary-500 disabled:cursor-not-allowed disabled:opacity-40"
                        :checked="selectedGroupIdSet.has(g.id)"
                        :disabled="!isGroupRowApplicable(g)"
                        @change="toggleGroupSelection(g.id)"
                      />
                    </td>
                    <td>
                      <span class="font-medium text-gray-900 dark:text-white">{{ g.name }}</span>
                    </td>
                    <td>
                      <span :class="['inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium', platformBadgeLightClass(g.platform)]">
                        <PlatformIcon v-if="g.platform !== 'composite'" :platform="g.platform" size="xs" />
                        <Icon v-else name="swap" size="xs" />
                        <span>{{ formatPlatformName(g.platform) }}</span>
                      </span>
                    </td>
                    <td>
                      <span :class="['badge', g.status === 'active' ? 'badge-success' : 'badge-gray']">
                        {{ formatGroupStatus(g.status) }}
                      </span>
                    </td>
                    <td>
                      <div class="flex flex-wrap items-center gap-1.5 text-xs">
                        <button
                          v-if="g.platform !== 'composite' && g.account_count > 0"
                          type="button"
                          class="inline-flex items-center gap-1 font-medium text-primary-600 hover:underline dark:text-primary-400"
                          title="点击查看并配置该分组下的账号开关"
                          @click="jumpToGroupAccounts(g)"
                        >
                          <span>{{ g.account_count }} 个账号</span>
                        </button>
                        <span v-else class="text-gray-400 dark:text-dark-400">
                          {{ g.account_count }} 个账号
                        </span>

                        <template v-if="isGroupRowApplicable(g)">
                          <button
                            v-if="g.enabled_account_count > 0 && g.platform !== 'composite'"
                            type="button"
                            class="badge badge-success cursor-pointer hover:opacity-85"
                            title="点击筛选查看该分组下已开启首帧过滤的账号"
                            @click="jumpToGroupAccounts(g, 'on')"
                          >
                            {{ g.enabled_account_count }}/{{ g.account_count }} 个已开启
                          </button>
                          <span
                            v-else-if="g.enabled_account_count > 0"
                            class="badge badge-success"
                          >
                            {{ g.enabled_account_count }}/{{ g.account_count }} 个已开启
                          </span>
                          <button
                            v-else-if="g.enabled && g.account_count > 0 && g.platform !== 'composite'"
                            type="button"
                            class="badge badge-warning cursor-pointer hover:opacity-85"
                            title="分组已开启，但组内账号默认均为关闭，点击前往开启账号"
                            @click="jumpToGroupAccounts(g)"
                          >
                            0 个账号开启
                          </button>
                          <span
                            v-else-if="g.enabled && g.account_count > 0"
                            class="badge badge-warning"
                          >
                            0 个账号开启
                          </span>
                        </template>
                      </div>
                    </td>
                    <td>
                      <div v-if="!isGroupRowApplicable(g)" class="inline-flex items-center gap-1.5 text-xs text-gray-400 dark:text-dark-400">
                        <i class="h-2 w-2 flex-shrink-0 rounded-full bg-gray-300 dark:bg-dark-500" />
                        <span>不适用</span>
                        <span>· 该平台暂不支持</span>
                      </div>
                      <div v-else class="inline-flex items-center gap-1.5 text-xs">
                        <i
                          class="h-2 w-2 flex-shrink-0 rounded-full"
                          :class="groupEffectiveDotClass(g)"
                        />
                        <span :class="groupEffectiveTextClass(g)">
                          {{ formatGroupEffectiveLabel(g) }}
                        </span>
                        <span class="text-gray-400 dark:text-dark-400">· {{ formatGroupEffectiveNote(g) }}</span>
                      </div>
                    </td>
                    <td>
                      <span v-if="!isGroupRowApplicable(g)" class="badge badge-gray">暂不适用</span>
                      <div
                        v-else
                        class="inline-flex items-center gap-2"
                        :class="{ 'pointer-events-none opacity-50': savingGroupIds.has(g.id) || batchSaving }"
                        data-testid="first-frame-group-switch"
                      >
                        <Toggle
                          :model-value="g.enabled"
                          @update:model-value="onGroupSwitchChange(g, $event)"
                        />
                        <span class="text-xs" :class="g.enabled ? 'font-medium text-emerald-700 dark:text-emerald-400' : 'text-gray-500 dark:text-dark-400'">
                          {{ g.enabled ? '已开启' : '已关闭' }}
                        </span>
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <Pagination
              v-if="groupsTotal > 0"
              :total="groupsTotal"
              :page="groupQuery.page"
              :page-size="groupQuery.pageSize"
              :show-jump="true"
              @update:page="onGroupPageChange"
              @update:page-size="onGroupPageSizeChange"
            />
          </div>
        </template>

        <!-- 3B. 账号配置 Tab -->
        <template v-else>
          <!-- 筛选区：平台（必选） + 所属分组 + 状态 + 开关状态 + 账号名称防抖搜索 -->
          <div class="card p-4">
            <div class="flex flex-wrap items-center gap-3">
              <div class="w-full sm:w-56" data-testid="first-frame-account-platform-select">
                <Select
                  :model-value="accountQuery.platform"
                  :options="accountPlatformOptions"
                  :searchable="false"
                  aria-label="选择账号平台"
                  @update:model-value="onAccountPlatformChange"
                >
                  <template #selected="{ option }">
                    <span v-if="option" class="inline-flex items-center gap-2">
                      <PlatformIcon :platform="String(option.value)" size="xs" />
                      <span>{{ option.label }}</span>
                      <span
                        v-if="option.applicable === false"
                        class="rounded bg-gray-100 px-1.5 py-0.5 text-[11px] font-normal text-gray-500 dark:bg-dark-700 dark:text-dark-300"
                      >
                        暂不适用
                      </span>
                    </span>
                  </template>
                  <template #option="{ option, selected }">
                    <div class="flex w-full items-center justify-between gap-2">
                      <span class="inline-flex items-center gap-2 truncate">
                        <PlatformIcon :platform="String(option.value)" size="xs" />
                        <span class="truncate">{{ option.label }}</span>
                        <span
                          v-if="option.applicable === false"
                          class="flex-shrink-0 rounded bg-gray-100 px-1.5 py-0.5 text-[11px] text-gray-500 dark:bg-dark-700 dark:text-dark-300"
                        >
                          暂不适用
                        </span>
                      </span>
                      <span class="inline-flex flex-shrink-0 items-center gap-1.5 text-xs text-gray-400 dark:text-dark-400">
                        <span>{{ option.count }} 个账号</span>
                        <Icon v-if="selected" name="check" size="sm" class="text-primary-500" :stroke-width="2" />
                      </span>
                    </div>
                  </template>
                </Select>
              </div>

              <div class="w-full sm:w-56" data-testid="first-frame-account-group-filter">
                <Select
                  :model-value="accountQuery.groupId"
                  :options="accountGroupFilterOptions"
                  search-placeholder="搜索分组名称…"
                  aria-label="按所属分组筛选账号"
                  @update:model-value="onAccountFilterChange('groupId', $event)"
                />
              </div>

              <div class="w-[calc(50%-0.375rem)] sm:w-40">
                <Select
                  :model-value="accountQuery.status"
                  :options="accountStatusOptions"
                  :searchable="false"
                  aria-label="账号状态筛选"
                  @update:model-value="onAccountFilterChange('status', $event)"
                />
              </div>

              <div class="w-[calc(50%-0.375rem)] sm:w-44">
                <Select
                  :model-value="accountQuery.override"
                  :options="switchFilterOptions"
                  :searchable="false"
                  aria-label="账号开关状态筛选"
                  @update:model-value="onAccountFilterChange('override', $event)"
                />
              </div>

              <div class="w-full sm:w-64">
                <SearchInput
                  v-model="accountQuery.search"
                  placeholder="搜索账号名称…"
                  @search="onAccountSearch"
                />
              </div>

              <button
                v-if="hasAccountFilterReset"
                type="button"
                class="btn btn-ghost btn-sm text-gray-500"
                @click="resetAccountFilters"
              >
                重置筛选
              </button>
            </div>
          </div>

          <!-- 不适用平台只读提示 -->
          <div
            v-if="!isCurrentAccountPlatformApplicable"
            data-testid="first-frame-platform-not-applicable-banner"
            class="flex items-center gap-2.5 rounded-xl border border-gray-200 bg-gray-50 px-4 py-2.5 text-xs text-gray-600 dark:border-dark-700 dark:bg-dark-800/80 dark:text-dark-300"
          >
            <Icon name="infoCircle" size="sm" class="flex-shrink-0 text-gray-400" />
            <span>
              当前平台 <b>{{ formatPlatformName(accountQuery.platform) }}</b> 走独立协议网关，暂不适用首帧过滤，下方仅做列表展示。
            </span>
          </div>

          <!-- 批量操作条 -->
          <div
            v-if="selectedAccountIds.length > 0"
            class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-primary-200 bg-primary-50/80 px-4 py-2.5 text-sm dark:border-primary-800/50 dark:bg-primary-900/20"
            data-testid="first-frame-account-bulk-bar"
          >
            <span class="font-medium text-primary-800 dark:text-primary-200">
              已选择 {{ selectedAccountIds.length }} 个账号
            </span>
            <div class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                class="btn btn-secondary btn-sm"
                :disabled="batchSaving"
                @click="applyAccountsBatch(true)"
              >
                批量开启
              </button>
              <button
                type="button"
                class="btn btn-secondary btn-sm"
                :disabled="batchSaving"
                @click="applyAccountsBatch(false)"
              >
                批量关闭
              </button>
              <button
                type="button"
                class="btn btn-ghost btn-sm text-gray-600 dark:text-dark-300"
                :disabled="batchSaving"
                @click="selectedAccountIds = []"
              >
                取消选择
              </button>
            </div>
          </div>

          <!-- 账号表格 -->
          <div class="card overflow-hidden p-0">
            <div class="overflow-x-auto">
              <table class="table min-w-[900px]">
                <thead>
                  <tr>
                    <th class="w-10">
                      <input
                        type="checkbox"
                        class="h-4 w-4 cursor-pointer rounded border-gray-300 text-primary-600 focus:ring-primary-500 disabled:cursor-not-allowed disabled:opacity-40"
                        :checked="allVisibleAccountsSelected"
                        :disabled="!selectableAccounts.length"
                        aria-label="全选当前页账号"
                        @change="toggleSelectAllAccounts($event)"
                      />
                    </th>
                    <th>账号名称</th>
                    <th>平台 / 类型</th>
                    <th>运行状态</th>
                    <th>所属分组</th>
                    <th>当前生效</th>
                    <th class="w-36">过滤开关</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-if="accountsLoading && !accountList.length">
                    <td colspan="7" class="py-14 text-center text-sm text-gray-400">
                      <div class="inline-flex items-center gap-2">
                        <LoadingSpinner size="sm" />
                        <span>正在加载账号…</span>
                      </div>
                    </td>
                  </tr>
                  <tr v-else-if="!accountList.length">
                    <td colspan="7" class="py-14 text-center text-sm text-gray-400 dark:text-dark-400">
                      当前筛选条件下没有符合的账号
                    </td>
                  </tr>
                  <tr
                    v-for="a in accountList"
                    v-else
                    :key="a.id"
                    data-testid="first-frame-account-row"
                  >
                    <td>
                      <input
                        type="checkbox"
                        class="h-4 w-4 cursor-pointer rounded border-gray-300 text-primary-600 focus:ring-primary-500 disabled:cursor-not-allowed disabled:opacity-40"
                        :checked="selectedAccountIdSet.has(a.id)"
                        :disabled="!isAccountRowApplicable(a)"
                        @change="toggleAccountSelection(a.id)"
                      />
                    </td>
                    <td>
                      <span class="font-medium text-gray-900 dark:text-white">{{ a.name }}</span>
                    </td>
                    <td>
                      <PlatformTypeBadge
                        :platform="a.platform as AccountPlatform"
                        :type="a.type as AccountType"
                      />
                    </td>
                    <td>
                      <span :class="['badge', accountRuntimeBadgeClass(a.runtime_status)]">
                        {{ formatAccountRuntimeStatus(a.runtime_status) }}
                      </span>
                    </td>
                    <td class="max-w-[280px]">
                      <div v-if="a.groups.length" class="flex flex-wrap items-center gap-1.5">
                        <button
                          v-for="grp in a.groups.slice(0, 3)"
                          :key="grp.id"
                          type="button"
                          class="inline-flex max-w-[160px] items-center gap-1 rounded-md border px-2 py-0.5 text-xs transition-colors"
                          :class="
                            String(grp.id) === accountQuery.groupId
                              ? 'border-primary-300 bg-primary-50 font-medium text-primary-700 dark:border-primary-700 dark:bg-primary-900/30 dark:text-primary-300'
                              : 'border-gray-200 bg-gray-50 text-gray-700 hover:bg-gray-100 dark:border-dark-600 dark:bg-dark-700 dark:text-dark-200 dark:hover:bg-dark-600'
                          "
                          :title="`点击按分组「${grp.name}」筛选（该分组开关${grp.enabled ? '已开启' : '已关闭'}）`"
                          @click="filterByAccountGroup(grp.id)"
                        >
                          <i
                            class="h-1.5 w-1.5 flex-shrink-0 rounded-full"
                            :class="grp.enabled ? 'bg-emerald-500' : 'bg-gray-300 dark:bg-dark-400'"
                          />
                          <span class="truncate">{{ grp.name }}</span>
                        </button>
                        <span
                          v-if="a.groups.length > 3"
                          class="rounded bg-gray-100 px-1.5 py-0.5 text-xs text-gray-500 dark:bg-dark-700 dark:text-dark-300"
                          :title="a.groups.slice(3).map((g) => g.name).join('、')"
                        >
                          +{{ a.groups.length - 3 }}
                        </span>
                      </div>
                      <span v-else class="text-xs text-gray-400 dark:text-dark-400">未分组</span>
                    </td>
                    <td>
                      <div v-if="!isAccountRowApplicable(a)" class="inline-flex items-center gap-1.5 text-xs text-gray-400 dark:text-dark-400">
                        <i class="h-2 w-2 flex-shrink-0 rounded-full bg-gray-300 dark:bg-dark-500" />
                        <span>不适用</span>
                        <span>· 该平台暂不支持</span>
                      </div>
                      <div
                        v-else
                        class="inline-flex items-center gap-1.5 text-xs"
                        :title="accountEffectiveTooltip(a)"
                      >
                        <i
                          class="h-2 w-2 flex-shrink-0 rounded-full"
                          :class="accountEffectiveDotClass(a)"
                        />
                        <span :class="accountEffectiveTextClass(a)">
                          {{ formatAccountEffectiveLabel(a) }}
                        </span>
                        <span class="text-gray-400 dark:text-dark-400">· {{ formatAccountEffectiveNote(a) }}</span>
                      </div>
                    </td>
                    <td>
                      <span v-if="!isAccountRowApplicable(a)" class="badge badge-gray">暂不适用</span>
                      <div
                        v-else
                        class="inline-flex items-center gap-2"
                        :class="{ 'pointer-events-none opacity-50': savingAccountIds.has(a.id) || batchSaving }"
                        data-testid="first-frame-account-switch"
                      >
                        <Toggle
                          :model-value="a.enabled"
                          @update:model-value="onAccountSwitchChange(a, $event)"
                        />
                        <span class="text-xs" :class="a.enabled ? 'font-medium text-emerald-700 dark:text-emerald-400' : 'text-gray-500 dark:text-dark-400'">
                          {{ a.enabled ? '已开启' : '已关闭' }}
                        </span>
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>

            <Pagination
              v-if="accountsTotal > 0"
              :total="accountsTotal"
              :page="accountQuery.page"
              :page-size="accountQuery.pageSize"
              :show-jump="true"
              @update:page="onAccountPageChange"
              @update:page-size="onAccountPageSizeChange"
            />
          </div>
        </template>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import Toggle from '@/components/common/Toggle.vue'
import Select from '@/components/common/Select.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import Pagination from '@/components/common/Pagination.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import PlatformTypeBadge from '@/components/common/PlatformTypeBadge.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Icon from '@/components/icons/Icon.vue'
import type { AccountPlatform, AccountType } from '@/types'
import { CONCRETE_PLATFORM_OPTIONS, GROUP_PLATFORM_OPTIONS } from '@/constants/platforms'
import { getPlatformSpec } from '@/constants/platformCatalog'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { platformBadgeLightClass, platformLabel } from '@/utils/platformColors'
import {
  firstFrameApi,
  type FirstFrameAccountRow,
  type FirstFrameEffectiveSource,
  type FirstFrameGroupRow,
  type FirstFrameOverview,
  type FirstFramePlatformGroupOption,
  type FirstFramePlatformSummary,
  type FirstFrameRuntimeStatus
} from '../api'

type TabKey = 'groups' | 'accounts'

const appStore = useAppStore()
const route = useRoute()
const router = useRouter()

const overview = ref<FirstFrameOverview | null>(null)
const overviewLoading = ref(false)
const overviewError = ref('')
const savingGlobal = ref(false)
const batchSaving = ref(false)

const activeTab = ref<TabKey>(route.query.tab === 'accounts' ? 'accounts' : 'groups')

// ── 分组 Tab 状态 ──
const groupQuery = reactive({
  platform: typeof route.query.platform === 'string' ? route.query.platform : '',
  status: '',
  override: '',
  search: '',
  page: 1,
  pageSize: 20
})
const groupList = ref<FirstFrameGroupRow[]>([])
const groupsTotal = ref(0)
const groupsLoading = ref(false)
const selectedGroupIds = ref<number[]>([])
const savingGroupIds = ref<Set<number>>(new Set())

// ── 账号 Tab 状态 ──
const accountQuery = reactive({
  platform: typeof route.query.platform === 'string' && route.query.platform !== 'composite' ? route.query.platform : '',
  groupId: typeof route.query.group_id === 'string' ? route.query.group_id : '',
  status: '',
  override: '',
  search: '',
  page: 1,
  pageSize: 20
})
const accountList = ref<FirstFrameAccountRow[]>([])
const platformGroupOptions = ref<FirstFramePlatformGroupOption[]>([])
const accountsTotal = ref(0)
const accountsLoading = ref(false)
const selectedAccountIds = ref<number[]>([])
const savingAccountIds = ref<Set<number>>(new Set())

const listLoading = computed(() => (activeTab.value === 'groups' ? groupsLoading.value : accountsLoading.value))

// ── 静态筛选项 ──
const groupStatusOptions = [
  { value: '', label: '全部状态' },
  { value: 'active', label: '正常' },
  { value: 'inactive', label: '停用' }
]

const switchFilterOptions = [
  { value: '', label: '全部开关' },
  { value: 'on', label: '已开启' },
  { value: 'off', label: '已关闭（默认）' }
]

const accountStatusOptions = [
  { value: '', label: '全部状态' },
  { value: 'active', label: '正常' },
  { value: 'unschedulable', label: '未启用调度' },
  { value: 'throttled', label: '限流 / 临时不可调度' },
  { value: 'error', label: '错误' },
  { value: 'inactive', label: '停用 / 已过期' }
]

// ── 平台下拉候选项：严格复用「创建分组」的全平台列表与固定展示优先级顺序（不按数量二次重排） ──
function isDefaultPlatformApplicable(platform: string): boolean {
  if (platform === 'composite' || platform === 'anthropic') return true
  return getPlatformSpec(platform)?.gateway === 'openai'
}

const summaryByPlatform = computed(() => {
  const map = new Map<string, FirstFramePlatformSummary>()
  for (const p of overview.value?.platforms || []) {
    map.set(p.platform, p)
  }
  return map
})

const groupPlatformOptions = computed(() =>
  GROUP_PLATFORM_OPTIONS.map((opt) => {
    const summary = summaryByPlatform.value.get(opt.value)
    return {
      value: opt.value,
      label: opt.label,
      count: summary?.group_count ?? 0,
      applicable: summary?.applicable ?? isDefaultPlatformApplicable(opt.value)
    }
  })
)

const accountPlatformOptions = computed(() =>
  CONCRETE_PLATFORM_OPTIONS.map((opt) => {
    const summary = summaryByPlatform.value.get(opt.value)
    return {
      value: opt.value,
      label: opt.label,
      count: summary?.account_count ?? 0,
      applicable: summary?.applicable ?? isDefaultPlatformApplicable(opt.value)
    }
  })
)

const isCurrentGroupPlatformApplicable = computed(() => {
  const hit = groupPlatformOptions.value.find((o) => o.value === groupQuery.platform)
  return hit ? hit.applicable : true
})

const isCurrentAccountPlatformApplicable = computed(() => {
  const hit = accountPlatformOptions.value.find((o) => o.value === accountQuery.platform)
  return hit ? hit.applicable : true
})

function isGroupRowApplicable(row: FirstFrameGroupRow): boolean {
  if (typeof row.applicable === 'boolean') return row.applicable
  return row.effective_source !== 'not_applicable' && isCurrentGroupPlatformApplicable.value
}

function isAccountRowApplicable(row: FirstFrameAccountRow): boolean {
  if (typeof row.applicable === 'boolean') return row.applicable
  return row.effective_source !== 'not_applicable' && isCurrentAccountPlatformApplicable.value
}

const accountGroupFilterOptions = computed(() => {
  const opts: Array<{ value: string; label: string }> = [
    { value: '', label: '全部分组' },
    { value: 'ungrouped', label: '未分组' }
  ]
  for (const g of platformGroupOptions.value) {
    const suffix = g.status !== 'active' ? '（停用）' : ''
    opts.push({
      value: String(g.id),
      label: `${g.name}${suffix}`
    })
  }
  return opts
})

const currentPlatformSummary = computed(() =>
  overview.value?.platforms.find((p) => p.platform === groupQuery.platform)
)

const currentAccountPlatformSummary = computed(() =>
  overview.value?.platforms.find((p) => p.platform === accountQuery.platform)
)

const totalEnabledSummary = computed(() => {
  if (!overview.value) return ''
  const gCount = overview.value.platforms.reduce((s, p) => s + (p.group_enabled_count || 0), 0)
  const aCount = overview.value.platforms.reduce((s, p) => s + (p.account_enabled_count || 0), 0)
  if (!gCount && !aCount) return '当前所有分组与账号均为默认关闭'
  return `已开启 ${gCount} 个分组、${aCount} 个账号`
})

const hasGroupFilterReset = computed(
  () => Boolean(groupQuery.status || groupQuery.override || groupQuery.search.trim())
)

const hasAccountFilterReset = computed(
  () => Boolean(accountQuery.groupId || accountQuery.status || accountQuery.override || accountQuery.search.trim())
)

// ── 多选计算属性 ──
const selectableGroups = computed(() => groupList.value.filter((g) => isGroupRowApplicable(g)))
const selectedGroupIdSet = computed(() => new Set(selectedGroupIds.value))
const allVisibleGroupsSelected = computed(
  () => selectableGroups.value.length > 0 && selectableGroups.value.every((g) => selectedGroupIdSet.value.has(g.id))
)

const selectableAccounts = computed(() => accountList.value.filter((a) => isAccountRowApplicable(a)))
const selectedAccountIdSet = computed(() => new Set(selectedAccountIds.value))
const allVisibleAccountsSelected = computed(
  () =>
    selectableAccounts.value.length > 0 && selectableAccounts.value.every((a) => selectedAccountIdSet.value.has(a.id))
)

// ── 展示格式化辅助（零原始英文枚举泄露、零 #ID 泄露） ──
function formatPlatformName(platform: string): string {
  const opt = GROUP_PLATFORM_OPTIONS.find((o) => o.value === platform)
  if (opt) return opt.label
  const hit = overview.value?.platforms.find((p) => p.platform === platform)
  return hit?.display_name || platformLabel(platform)
}

function formatGroupStatus(status: string): string {
  switch (status) {
    case 'active':
      return '正常'
    case 'inactive':
    case 'disabled':
      return '停用'
    default:
      return '停用'
  }
}

function formatAccountRuntimeStatus(status: FirstFrameRuntimeStatus): string {
  switch (status) {
    case 'active':
      return '正常'
    case 'unschedulable':
      return '未启用调度'
    case 'temp_unschedulable':
      return '临时不可调度'
    case 'rate_limited':
      return '限流中'
    case 'error':
      return '错误'
    case 'expired':
      return '已过期'
    case 'inactive':
    default:
      return '停用'
  }
}

function accountRuntimeBadgeClass(status: FirstFrameRuntimeStatus): string {
  switch (status) {
    case 'active':
      return 'badge-success'
    case 'temp_unschedulable':
    case 'rate_limited':
      return 'badge-warning'
    case 'error':
    case 'expired':
      return 'badge-danger'
    case 'unschedulable':
    case 'inactive':
    default:
      return 'badge-gray'
  }
}

function formatEffectiveSource(source: FirstFrameEffectiveSource): string {
  switch (source) {
    case 'global_off':
      return '总开关已关'
    case 'group_off':
      return '分组默认关闭'
    case 'account_off':
      return '账号默认关闭'
    case 'need_account_on':
      return '需同时开启组内账号'
    case 'need_group_on':
      return '所属分组未开启'
    case 'partial_accounts':
      return '组内部分账号开启'
    case 'partial_groups':
      return '部分所属分组开启'
    case 'both_on':
      return '分组与账号均已开启'
    case 'ungrouped_account_on':
      return '未分组账号已开启'
    case 'not_applicable':
    default:
      return '该平台暂不支持'
  }
}

function groupEffectiveDotClass(row: FirstFrameGroupRow): string {
  if (row.effective_mode === 'partial' || row.effective_mode === 'pending_account') return 'bg-amber-500'
  return row.effective ? 'bg-emerald-500' : 'bg-gray-300 dark:bg-dark-500'
}

function groupEffectiveTextClass(row: FirstFrameGroupRow): string {
  if (row.effective_mode === 'partial' || row.effective_mode === 'pending_account') {
    return 'font-medium text-amber-700 dark:text-amber-400'
  }
  return row.effective ? 'font-medium text-emerald-700 dark:text-emerald-400' : 'text-gray-500 dark:text-dark-300'
}

function formatGroupEffectiveLabel(row: FirstFrameGroupRow): string {
  switch (row.effective_mode) {
    case 'on':
      return '过滤'
    case 'partial':
      return '部分账号过滤'
    case 'pending_account':
      return '待开启账号'
    case 'off':
    default:
      return '不过滤'
  }
}

function formatGroupEffectiveNote(row: FirstFrameGroupRow): string {
  if (row.effective_mode === 'partial') {
    return `${row.enabled_account_count}/${row.account_count} 个账号开启`
  }
  if (row.effective_mode === 'pending_account') {
    return row.account_count > 0 ? '组内账号均未开启' : '组内暂无适用账号'
  }
  return formatEffectiveSource(row.effective_source)
}

function accountEffectiveDotClass(row: FirstFrameAccountRow): string {
  if (row.effective_mode === 'partial' || row.effective_source === 'need_group_on') return 'bg-amber-500'
  return row.effective ? 'bg-emerald-500' : 'bg-gray-300 dark:bg-dark-500'
}

function accountEffectiveTextClass(row: FirstFrameAccountRow): string {
  if (row.effective_mode === 'partial' || row.effective_source === 'need_group_on') {
    return 'font-medium text-amber-700 dark:text-amber-400'
  }
  return row.effective ? 'font-medium text-emerald-700 dark:text-emerald-400' : 'text-gray-500 dark:text-dark-300'
}

function formatAccountEffectiveLabel(row: FirstFrameAccountRow): string {
  if (row.effective_mode === 'partial') return '部分分组过滤'
  if (row.effective_source === 'need_group_on') return '待开启分组'
  if (row.effective_source === 'ungrouped_account_on') return '无分组请求过滤'
  return row.effective ? '过滤' : '不过滤'
}

function formatAccountEffectiveNote(row: FirstFrameAccountRow): string {
  if (row.effective_mode === 'partial') {
    const onCount = row.groups.filter((g) => g.enabled).length
    return `${onCount}/${row.groups.length} 个分组开启`
  }
  if (row.effective_source === 'need_group_on') {
    if (accountQuery.groupId && accountQuery.groupId !== 'ungrouped') {
      return '当前筛选分组未开启'
    }
    return '所属分组均未开启'
  }
  if (row.effective_source === 'both_on' && accountQuery.groupId && accountQuery.groupId !== 'ungrouped') {
    return '当前分组与账号均开启'
  }
  return formatEffectiveSource(row.effective_source)
}

function accountEffectiveTooltip(row: FirstFrameAccountRow): string {
  if (row.effective_mode !== 'partial') return ''
  const onNames = row.groups.filter((g) => g.enabled).map((g) => g.name)
  const offNames = row.groups.filter((g) => !g.enabled).map((g) => g.name)
  return `开启过滤的分组：${onNames.join('、') || '无'}\n未开启过滤的分组：${offNames.join('、') || '无'}`
}

// ── 路由 Query 同步与默认平台选择（严格遵循 GROUP_PLATFORM_OPTIONS / CONCRETE_PLATFORM_OPTIONS 排序优先级） ──
function pickDefaultGroupPlatform(): string {
  const candidates = groupPlatformOptions.value
  if (groupQuery.platform && candidates.some((p) => p.value === groupQuery.platform)) {
    return groupQuery.platform
  }
  const withGroups = candidates.find((p) => p.applicable && p.count > 0)
  const firstApplicable = candidates.find((p) => p.applicable)
  return withGroups?.value || firstApplicable?.value || candidates[0]?.value || 'anthropic'
}

function pickDefaultAccountPlatform(preferred?: string): string {
  const candidates = accountPlatformOptions.value
  if (preferred && candidates.some((p) => p.value === preferred)) {
    return preferred
  }
  if (accountQuery.platform && candidates.some((p) => p.value === accountQuery.platform)) {
    return accountQuery.platform
  }
  const withAccounts = candidates.find((p) => p.applicable && p.count > 0)
  const firstApplicable = candidates.find((p) => p.applicable)
  return withAccounts?.value || firstApplicable?.value || candidates[0]?.value || 'anthropic'
}

function syncRouteQuery() {
  const q: Record<string, string> = {}
  if (activeTab.value === 'accounts') {
    q.tab = 'accounts'
    if (accountQuery.platform) q.platform = accountQuery.platform
    if (accountQuery.groupId) q.group_id = accountQuery.groupId
  } else if (groupQuery.platform) {
    q.platform = groupQuery.platform
  }
  void router.replace({ path: route.path, query: q })
}

// ── 数据加载 ──
async function loadOverview() {
  overviewLoading.value = true
  try {
    const data = await firstFrameApi.overview()
    overview.value = data
    overviewError.value = ''
    groupQuery.platform = pickDefaultGroupPlatform()
    accountQuery.platform = pickDefaultAccountPlatform(
      groupQuery.platform !== 'composite' ? groupQuery.platform : undefined
    )
  } catch (e) {
    overviewError.value = extractApiErrorMessage(e)
  } finally {
    overviewLoading.value = false
  }
}

async function loadGroups() {
  if (!groupQuery.platform) return
  groupsLoading.value = true
  try {
    const res = await firstFrameApi.listGroups({
      platform: groupQuery.platform,
      status: groupQuery.status || undefined,
      override: groupQuery.override || undefined,
      search: groupQuery.search.trim() || undefined,
      page: groupQuery.page,
      page_size: groupQuery.pageSize
    })
    groupList.value = res.items
    groupsTotal.value = res.total
    if (overview.value) {
      overview.value.config = res.config
      overview.value.version = res.version
    }
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    groupsLoading.value = false
  }
}

async function loadAccounts() {
  if (!accountQuery.platform) return
  accountsLoading.value = true
  try {
    const res = await firstFrameApi.listAccounts({
      platform: accountQuery.platform,
      group_id: accountQuery.groupId || undefined,
      status: accountQuery.status || undefined,
      override: accountQuery.override || undefined,
      search: accountQuery.search.trim() || undefined,
      page: accountQuery.page,
      page_size: accountQuery.pageSize
    })
    accountList.value = res.items
    platformGroupOptions.value = res.platform_groups
    accountsTotal.value = res.total
    if (overview.value) {
      overview.value.config = res.config
      overview.value.version = res.version
    }
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    accountsLoading.value = false
  }
}

async function initPage() {
  await loadOverview()
  if (!overview.value) return
  syncRouteQuery()
  if (activeTab.value === 'groups') {
    await loadGroups()
  } else {
    await loadAccounts()
  }
}

async function refreshCurrentTab() {
  await loadOverview()
  if (activeTab.value === 'groups') {
    await loadGroups()
  } else {
    await loadAccounts()
  }
}

// ── Tab 与筛选联动 ──
function switchTab(next: TabKey) {
  if (activeTab.value === next) return
  activeTab.value = next
  if (next === 'accounts' && overview.value) {
    if (groupQuery.platform && groupQuery.platform !== 'composite' && accountQuery.platform !== groupQuery.platform) {
      accountQuery.platform = groupQuery.platform
      accountQuery.groupId = ''
      accountQuery.page = 1
      selectedAccountIds.value = []
    } else if (!accountQuery.platform) {
      accountQuery.platform = pickDefaultAccountPlatform()
    }
    syncRouteQuery()
    void loadAccounts()
    return
  }
  if (next === 'groups') {
    if (accountQuery.platform && groupQuery.platform !== 'composite' && groupQuery.platform !== accountQuery.platform) {
      groupQuery.platform = accountQuery.platform
      groupQuery.page = 1
      selectedGroupIds.value = []
    }
    syncRouteQuery()
    void loadGroups()
  }
}

function jumpToGroupAccounts(group: FirstFrameGroupRow, overrideFilter = '') {
  if (group.platform === 'composite') return
  accountQuery.platform = group.platform
  accountQuery.groupId = String(group.id)
  accountQuery.status = ''
  accountQuery.override = overrideFilter
  accountQuery.search = ''
  accountQuery.page = 1
  selectedAccountIds.value = []
  activeTab.value = 'accounts'
  syncRouteQuery()
  void loadAccounts()
}

function onGroupPlatformChange(val: string | number | boolean | null) {
  if (typeof val !== 'string' || !val || val === groupQuery.platform) return
  groupQuery.platform = val
  groupQuery.page = 1
  selectedGroupIds.value = []
  syncRouteQuery()
  void loadGroups()
}

function onGroupFilterChange(field: 'status' | 'override', val: string | number | boolean | null) {
  groupQuery[field] = typeof val === 'string' ? val : ''
  groupQuery.page = 1
  selectedGroupIds.value = []
  void loadGroups()
}

function onGroupSearch() {
  groupQuery.page = 1
  selectedGroupIds.value = []
  void loadGroups()
}

function resetGroupFilters() {
  groupQuery.status = ''
  groupQuery.override = ''
  groupQuery.search = ''
  groupQuery.page = 1
  selectedGroupIds.value = []
  void loadGroups()
}

function onGroupPageChange(page: number) {
  groupQuery.page = page
  selectedGroupIds.value = []
  void loadGroups()
}

function onGroupPageSizeChange(size: number) {
  groupQuery.pageSize = size
  groupQuery.page = 1
  selectedGroupIds.value = []
  void loadGroups()
}

function onAccountPlatformChange(val: string | number | boolean | null) {
  if (typeof val !== 'string' || !val || val === accountQuery.platform) return
  accountQuery.platform = val
  accountQuery.groupId = ''
  accountQuery.page = 1
  selectedAccountIds.value = []
  syncRouteQuery()
  void loadAccounts()
}

function onAccountFilterChange(field: 'groupId' | 'status' | 'override', val: string | number | boolean | null) {
  accountQuery[field] = typeof val === 'string' ? val : ''
  accountQuery.page = 1
  selectedAccountIds.value = []
  if (field === 'groupId') syncRouteQuery()
  void loadAccounts()
}

function filterByAccountGroup(groupId: number) {
  const next = String(groupId)
  accountQuery.groupId = accountQuery.groupId === next ? '' : next
  accountQuery.page = 1
  selectedAccountIds.value = []
  syncRouteQuery()
  void loadAccounts()
}

function onAccountSearch() {
  accountQuery.page = 1
  selectedAccountIds.value = []
  void loadAccounts()
}

function resetAccountFilters() {
  accountQuery.groupId = ''
  accountQuery.status = ''
  accountQuery.override = ''
  accountQuery.search = ''
  accountQuery.page = 1
  selectedAccountIds.value = []
  syncRouteQuery()
  void loadAccounts()
}

function onAccountPageChange(page: number) {
  accountQuery.page = page
  selectedAccountIds.value = []
  void loadAccounts()
}

function onAccountPageSizeChange(size: number) {
  accountQuery.pageSize = size
  accountQuery.page = 1
  selectedAccountIds.value = []
  void loadAccounts()
}

// ── 勾选与批量保存 ──
function toggleGroupSelection(id: number) {
  const row = groupList.value.find((g) => g.id === id)
  if (row && !isGroupRowApplicable(row)) return
  if (selectedGroupIdSet.value.has(id)) {
    selectedGroupIds.value = selectedGroupIds.value.filter((x) => x !== id)
  } else {
    selectedGroupIds.value = [...selectedGroupIds.value, id]
  }
}

function toggleSelectAllGroups(e: Event) {
  const checked = (e.target as HTMLInputElement).checked
  selectedGroupIds.value = checked ? selectableGroups.value.map((g) => g.id) : []
}

function toggleAccountSelection(id: number) {
  const row = accountList.value.find((a) => a.id === id)
  if (row && !isAccountRowApplicable(row)) return
  if (selectedAccountIdSet.value.has(id)) {
    selectedAccountIds.value = selectedAccountIds.value.filter((x) => x !== id)
  } else {
    selectedAccountIds.value = [...selectedAccountIds.value, id]
  }
}

function toggleSelectAllAccounts(e: Event) {
  const checked = (e.target as HTMLInputElement).checked
  selectedAccountIds.value = checked ? selectableAccounts.value.map((a) => a.id) : []
}

// ── 保存操作（全局 / 单行独立 loading / 批量） ──
async function saveGlobal(enabled: boolean) {
  if (!overview.value || savingGlobal.value) return
  savingGlobal.value = true
  try {
    const r = await firstFrameApi.saveGlobal({ enabled, version: overview.value.version })
    overview.value.version = r.version
    overview.value.config.enabled = enabled
    await refreshCurrentTab()
    appStore.showSuccess(enabled ? '已开启首帧过滤总开关' : '已关闭首帧过滤总开关')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
    await refreshCurrentTab()
  } finally {
    savingGlobal.value = false
  }
}

async function onGroupSwitchChange(row: FirstFrameGroupRow, next: boolean) {
  if (next === row.enabled || savingGroupIds.value.has(row.id)) return
  const nextSet = new Set(savingGroupIds.value)
  nextSet.add(row.id)
  savingGroupIds.value = nextSet
  try {
    await firstFrameApi.setGroup(row.id, next)
    await Promise.all([loadOverview(), loadGroups()])
    appStore.showSuccess(next ? `已开启分组「${row.name}」首帧过滤` : `已关闭分组「${row.name}」首帧过滤`)
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
    await loadGroups()
  } finally {
    const doneSet = new Set(savingGroupIds.value)
    doneSet.delete(row.id)
    savingGroupIds.value = doneSet
  }
}

async function applyGroupsBatch(value: boolean) {
  if (!selectedGroupIds.value.length || batchSaving.value) return
  batchSaving.value = true
  try {
    const count = selectedGroupIds.value.length
    await firstFrameApi.setGroupsBatch(selectedGroupIds.value, value)
    selectedGroupIds.value = []
    await Promise.all([loadOverview(), loadGroups()])
    appStore.showSuccess(`已批量${value ? '开启' : '关闭'} ${count} 个分组的首帧过滤开关`)
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    batchSaving.value = false
  }
}

async function onAccountSwitchChange(row: FirstFrameAccountRow, next: boolean) {
  if (next === row.enabled || savingAccountIds.value.has(row.id)) return
  const nextSet = new Set(savingAccountIds.value)
  nextSet.add(row.id)
  savingAccountIds.value = nextSet
  try {
    await firstFrameApi.setAccount(row.id, next)
    await Promise.all([loadOverview(), loadAccounts()])
    appStore.showSuccess(next ? `已开启账号「${row.name}」首帧过滤` : `已关闭账号「${row.name}」首帧过滤`)
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
    await loadAccounts()
  } finally {
    const doneSet = new Set(savingAccountIds.value)
    doneSet.delete(row.id)
    savingAccountIds.value = doneSet
  }
}

async function applyAccountsBatch(value: boolean) {
  if (!selectedAccountIds.value.length || batchSaving.value) return
  batchSaving.value = true
  try {
    const count = selectedAccountIds.value.length
    await firstFrameApi.setAccountsBatch(selectedAccountIds.value, value)
    selectedAccountIds.value = []
    await Promise.all([loadOverview(), loadAccounts()])
    appStore.showSuccess(`已批量${value ? '开启' : '关闭'} ${count} 个账号的首帧过滤开关`)
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    batchSaving.value = false
  }
}

onMounted(() => {
  void initPage()
})
</script>
