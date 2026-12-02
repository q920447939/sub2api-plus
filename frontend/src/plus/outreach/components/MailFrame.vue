<!-- [plus] 邮件预览：后端渲染的 HTML 放进无脚本 iframe。可切换电脑 / 手机宽度；
     markable 时提供「标出系统自动填的部分」开关（v-model:mark），由调用方带进渲染请求。 -->
<template>
  <section class="card">
    <div class="flex flex-wrap items-center gap-3 border-b border-gray-100 px-6 py-3 dark:border-dark-700">
      <div class="min-w-0 flex-1">
        <p class="text-xs text-gray-500">{{ caption }}</p>
        <p class="truncate text-sm font-medium text-gray-900 dark:text-white">{{ subject || '（主题为空）' }}</p>
      </div>
      <label v-if="markable" class="inline-flex cursor-pointer items-center gap-1.5 text-xs text-gray-600 dark:text-dark-300">
        <input type="checkbox" :checked="mark" @change="$emit('update:mark', ($event.target as HTMLInputElement).checked)" /> 标出系统自动填的部分
      </label>
      <div class="inline-flex overflow-hidden rounded-md border border-gray-200 text-xs dark:border-dark-600" role="group" aria-label="预览宽度">
        <button type="button" class="px-2.5 py-1" :class="!phone ? 'bg-primary-50 font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300' : 'text-gray-600 dark:text-dark-300'" @click="phone = false">电脑</button>
        <button type="button" class="border-l border-gray-200 px-2.5 py-1 dark:border-dark-600" :class="phone ? 'bg-primary-50 font-medium text-primary-700 dark:bg-primary-900/30 dark:text-primary-300' : 'text-gray-600 dark:text-dark-300'" @click="phone = true">手机</button>
      </div>
    </div>
    <div class="flex justify-center overflow-x-auto rounded-b-xl" :class="phone ? 'bg-slate-200 py-4 dark:bg-dark-900' : ''">
      <iframe
        :srcdoc="html"
        sandbox=""
        class="bg-white"
        :class="phone ? 'flex-none rounded-2xl' : 'w-full rounded-b-xl'"
        :style="{ height: `${height}px`, width: phone ? '375px' : undefined }"
        title="邮件预览"
      />
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref } from 'vue'

withDefaults(defineProps<{ subject: string; html: string; caption?: string; height?: number; markable?: boolean; mark?: boolean }>(), {
  caption: '邮件预览（示例数据）',
  height: 680,
  markable: false,
  mark: false
})
defineEmits<{ (e: 'update:mark', v: boolean): void }>()
const phone = ref(false)
</script>
