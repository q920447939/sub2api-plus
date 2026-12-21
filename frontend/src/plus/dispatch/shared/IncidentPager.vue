<template>
  <div class="flex flex-wrap items-center justify-between gap-2 border-t border-gray-100 pt-3 text-xs dark:border-dark-700">
    <span class="text-gray-500 dark:text-dark-300" role="status">
      {{ label(timeline ? 'events' : 'loaded', { n: count }) }} · {{ label('size') }}
      <template v-if="failed"> · {{ label('readError') }}</template>
      <template v-else-if="!more && !busy"> · {{ label('end') }}</template>
    </span>
    <button v-if="busy || more || failed" type="button" class="btn btn-secondary btn-sm" :disabled="busy"
            :data-testid="timeline ? 'older-events' : 'older-incidents'" @click="$emit('next')">
      {{ label(busy ? 'loading' : failed ? 'retry' : timeline ? 'earlierEvents' : 'earlier') }}
    </button>
  </div>
</template>

<script setup lang="ts">
import { useIncidentText } from './incidents'
defineProps<{ timeline?: boolean; count: number; more: boolean; failed: boolean; busy: boolean }>()
defineEmits<{ next: [] }>()
const { label } = useIncidentText()
</script>
