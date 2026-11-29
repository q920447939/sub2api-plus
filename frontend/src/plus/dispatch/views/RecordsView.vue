<!-- [plus] 上游调度台 · 调度记录：系统和人对调度做过什么。「权重调整」是人工调整的历史（可恢复原样），「故障处置」是故障保护压低份额、暂停分配的现状和记录。旧的「流量分配」「自动处置」已并入这里、调度总览和分组页 -->
<template>
  <AppLayout>
    <div class="space-y-4" data-testid="dispatch-records-page">
      <div class="inline-flex rounded-lg bg-gray-100 p-0.5 dark:bg-dark-700">
        <button v-for="t in TABS" :key="t.k" type="button" class="rounded-md px-4 py-1.5 text-sm" :class="tab === t.k ? 'bg-white font-medium shadow-sm dark:bg-dark-900' : 'text-gray-500'" data-testid="dispatch-records-tab" @click="pick(t.k)">{{ t.n }}</button>
      </div>
      <RecordsPanel v-if="tab === 'adjust'" />
      <RuntimePanel v-else />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import AppLayout from '@/components/layout/AppLayout.vue'
import RecordsPanel from '../shared/RecordsPanel.vue'
import RuntimePanel from '../shared/RuntimePanel.vue'

type Tab = 'adjust' | 'runtime'
const TABS: { k: Tab; n: string }[] = [{ k: 'adjust', n: '权重调整' }, { k: 'runtime', n: '故障处置' }]

const route = useRoute()
const router = useRouter()
const tab = computed<Tab>(() => (route.query.tab === 'runtime' ? 'runtime' : 'adjust'))
const pick = (k: Tab) => router.replace({ path: route.path, query: k === 'adjust' ? {} : { tab: k } })
</script>
