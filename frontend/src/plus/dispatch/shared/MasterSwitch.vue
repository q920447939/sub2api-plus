<!-- [plus] 调度总览顶部的两个总开关：「权重设置生效」（人工设定和故障保护是否真的影响线上分流）和「故障保护」（系统自动压低份额、暂停分配）。自己读配置，保存后通知父页面刷新 -->
<template>
  <div class="flex flex-wrap items-center gap-x-6 gap-y-2 text-sm text-gray-500" data-testid="dispatch-master">
    <div class="flex items-center gap-2" title="关闭后所有权重设置都留着，线上按原来的规则分流量。但 401/402/403 也会交回上游处置：一次失败就可能把账号停用，需要在上游账号页手动恢复" data-testid="dispatch-master-apply">
      <span>权重设置生效</span>
      <Toggle :model-value="apply" @update:model-value="save('apply', $event)" />
    </div>
    <div class="flex items-center gap-2" title="按真实请求的结果，自动压低账号的份额或暂停向它分配；仅在「权重设置生效」开启时起作用" data-testid="dispatch-master-guard">
      <span>故障保护</span>
      <Toggle :model-value="guard" @update:model-value="save('guard', $event)" />
    </div>
    <router-link :to="`${DISPATCH_BASE}/config`" class="text-primary-600 hover:underline">处置规则设置</router-link>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import Toggle from '@/components/common/Toggle.vue'
import { useAppStore } from '@/stores/app'
import { extractApiErrorMessage } from '@/utils/apiError'
import { dispatchApi } from '../api'
import { DISPATCH_BASE } from '../routes'

const emit = defineEmits<{ changed: [] }>()
const appStore = useAppStore()
const apply = ref(true)
const guard = ref(true)
const busy = ref(false)

async function load() {
  try {
    const v = await dispatchApi.config()
    apply.value = v.config.apply
    guard.value = v.config.runtime.enabled
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  }
}
onMounted(load)

// 开关只改调度配置里的这两项，其余配置原样带回去；不管成败，最后都按服务端的值回显
async function save(which: 'apply' | 'guard', on: boolean) {
  if (busy.value) return
  busy.value = true
  try {
    const v = await dispatchApi.config()
    const next = which === 'apply' ? { ...v.config, apply: on } : { ...v.config, runtime: { ...v.config.runtime, enabled: on } }
    await dispatchApi.saveConfig(next, v.version)
    appStore.showSuccess(which === 'apply' ? (on ? '权重设置已生效' : '权重设置已暂停生效，设置都留着；401/402/403 交回上游处置') : on ? '故障保护已开启，立即生效' : '故障保护已关闭')
    emit('changed')
  } catch (e) {
    appStore.showError(extractApiErrorMessage(e))
  } finally {
    busy.value = false
    await load()
  }
}
</script>
