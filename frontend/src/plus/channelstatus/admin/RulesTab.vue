<template>
  <div v-if="r" class="space-y-5">
    <section class="card p-5">
      <h3 class="font-semibold text-gray-900 dark:text-white">状态分档</h3>
      <p class="mb-4 text-xs text-gray-400">
        请求数 &lt; 最小样本时没有健康分，显示「暂无数据」（灰色，不会显示为正常）。
        历史条每一格的时段更短、请求更少，因此单独设一个更低的门槛。
      </p>
      <div class="grid gap-4 md:grid-cols-4">
        <NumField v-model="r.up_min" label="正常：健康分 ≥" suffix="分" :min="1" :max="100" />
        <NumField v-model="r.warn_min" label="降级：健康分 ≥（以下为异常）" suffix="分" :min="1" :max="99" />
        <NumField v-model="r.min_sample" label="当前状态最小样本" suffix="次请求" :min="1" :max="10000" />
        <NumField v-model="r.history_min_sample" label="历史条每格最小样本" suffix="次请求" :min="1" :max="10000" />
      </div>
    </section>

    <section class="card p-5">
      <h3 class="font-semibold text-gray-900 dark:text-white">健康分口径</h3>
      <p class="mb-4 text-xs text-gray-400">
        健康分 = 错误率、首字延迟两项各自 0–100 分后按权重加权；首字延迟样本不足时只看错误率。
        缓存命中率取决于用户的使用方式，不反映渠道是否可用，不计入健康分。
      </p>
      <div class="grid gap-4 md:grid-cols-3">
        <NumField v-model="errorWeight" label="错误率权重" suffix="%" :min="0" :max="100" />
        <NumField v-model="ttftWeight" label="首字延迟权重" suffix="%" :min="0" :max="100" />
        <p class="self-end text-xs text-gray-400">两项合计 100%，修改一项时另一项自动补齐</p>
      </div>

      <div class="mt-5 grid gap-4 md:grid-cols-3">
        <NumField v-model="warnErr" label="错误率告警线" suffix="%" :min="0" :max="100" :step="0.1" />
        <NumField v-model="critErr" label="错误率严重线（达到即 0 分）" suffix="%" :min="0" :max="100" :step="0.1" />
        <div />
        <NumField v-model="r.target_ttft_ms" label="TTFT 目标（不高于即满分）" suffix="ms" :min="1" />
        <NumField v-model="r.critical_ttft_ms" label="TTFT 严重线（达到即 0 分）" suffix="ms" :min="1" />
      </div>
    </section>

    <section class="card p-5">
      <div class="flex items-center justify-between gap-4">
        <div>
          <h3 class="font-semibold text-gray-900 dark:text-white">排除用户侧错误</h3>
          <p class="text-xs text-gray-400">
            按原因排除：余额/订阅不足、图片未开通、参数错误、上下文超限、内容安全、客户端取消、鉴权失败，
            以及「模型不在本分组提供」（含渠道定价限制）等用户侧原因，不计入请求数和错误率。
            账号全部冷却、上游 5xx/403、超时、流中断等平台侧真故障仍计为错误。
          </p>
        </div>
        <Toggle v-model="r.exclude_user_side_errors" />
      </div>
    </section>

    <section class="card p-5">
      <h3 class="font-semibold text-gray-900 dark:text-white">忽略的错误分类</h3>
      <p class="mb-4 text-xs text-gray-400">勾选的分类不计入错误率（例如用户自己取消、上下文超限这类与渠道健康无关的错误）</p>
      <div class="grid grid-cols-2 gap-2 md:grid-cols-4">
        <label v-for="cat in settings.errorCategories" :key="cat" class="flex items-center gap-2 text-sm text-gray-700 dark:text-gray-200">
          <input v-model="r.ignored_error_categories" type="checkbox" :value="cat" class="rounded border-gray-300" />
          {{ ERROR_CATEGORY_LABELS[cat] ?? cat }}
        </label>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed, type WritableComputedRef } from 'vue'
import { ERROR_CATEGORY_LABELS } from '../status'
import type { Rules } from '../api'
import { settings } from './state'
import NumField from './NumField.vue'
import Toggle from '@/components/common/Toggle.vue'

const r = computed(() => settings.draft?.rules)

// 比例字段（0~1）在界面上按百分比编辑
type RatioKey = 'error_weight' | 'ttft_weight' | 'warning_error_rate' | 'critical_error_rate'
// complement：两项权重互补，改一项时另一项 = 100% - 这一项
function pct(key: RatioKey, complement?: RatioKey): WritableComputedRef<number> {
  return computed({
    get: () => Math.round((r.value?.[key] ?? 0) * 1000) / 10,
    set: (v: number) => {
      if (!r.value) return
      const ratio = Math.round(Math.min(Math.max(v, 0), 100) * 10) / 1000
      ;(r.value as Rules)[key] = ratio
      if (complement) (r.value as Rules)[complement] = Math.round((1 - ratio) * 1000) / 1000
    }
  })
}
const errorWeight = pct('error_weight', 'ttft_weight')
const ttftWeight = pct('ttft_weight', 'error_weight')
const warnErr = pct('warning_error_rate')
const critErr = pct('critical_error_rate')
</script>
