<!-- [plus] 「+ 变量」下拉：点一个变量插到光标处。按下时不抢焦点，编辑器的光标位置保持不变。 -->
<template>
  <div ref="root" class="relative inline-block">
    <button type="button" class="mail-tool" title="在光标处插入变量" @mousedown.prevent="$emit('open')" @click="open = !open">+ 变量</button>
    <div
      v-if="open"
      class="absolute right-0 z-30 mt-1 w-64 rounded-lg border border-gray-200 bg-white p-1 shadow-lg dark:border-dark-600 dark:bg-dark-800"
      role="menu"
    >
      <p v-if="!variables.length" class="px-3 py-2 text-xs text-gray-500">这个目的没有可用的变量</p>
      <button
        v-for="v in variables"
        :key="v.name"
        type="button"
        role="menuitem"
        class="flex w-full items-baseline gap-2 rounded-md px-3 py-1.5 text-left text-sm text-gray-800 hover:bg-primary-50 dark:text-dark-100 dark:hover:bg-dark-700"
        @mousedown.prevent
        @click="pick(v.name)"
      >
        <span class="font-medium">{{ varLabel(variables, v.name) }}</span>
        <span class="truncate text-xs text-gray-400">{{ v.desc }}</span>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { VariableDoc } from '../api'
import { varLabel } from '../editor'

defineProps<{ variables: VariableDoc[] }>()
const emit = defineEmits<{ (e: 'pick', name: string): void; (e: 'open'): void }>()
const open = ref(false)
const root = ref<HTMLElement | null>(null)

function pick(name: string) {
  open.value = false
  emit('pick', name)
}
const onDoc = (e: MouseEvent) => {
  if (open.value && root.value && !root.value.contains(e.target as Node)) open.value = false
}
onMounted(() => document.addEventListener('mousedown', onDoc))
onBeforeUnmount(() => document.removeEventListener('mousedown', onDoc))
</script>
