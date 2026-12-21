import { ref, shallowRef } from 'vue'

type Page<T> = { items: T[]; has_more: boolean }

// History and timeline both use exclusive, descending IDs. Poll the head without
// replacing earlier pages. If a whole page arrived, resume from the gap first.
export function incidentCursor<T extends { id: number }>(fetchPage: (before?: number) => Promise<Page<T>>) {
  const rows = shallowRef<T[]>([])
  const busy = ref(false)
  const failed = ref(false)
  const more = ref(false)
  let generation = 0
  let refreshQueued = false
  let cursor: number | undefined
  let retryBefore: number | undefined
  function reset() {
    generation++
    rows.value = []
    cursor = retryBefore = undefined
    busy.value = failed.value = more.value = refreshQueued = false
  }
  async function load(before?: number) {
    if (busy.value) {
      if (before === undefined) refreshQueued = true
      return
    }
    const token = generation
    busy.value = true
    try {
      const page = await fetchPage(before)
      if (token !== generation) return
      const merged = new Map(rows.value.map(row => [row.id, row]))
      const tail = page.items.at(-1)?.id
      const gap = page.has_more && tail !== undefined && !page.items.some(row => merged.has(row.id))
      if (before !== undefined || !merged.size || gap) {
        cursor = tail
        more.value = !!page.has_more && tail !== undefined
      }
      for (const row of page.items) merged.set(row.id, row)
      rows.value = [...merged.values()].sort((a, b) => b.id - a.id)
      failed.value = false
    } catch {
      if (token === generation) {
        retryBefore = before
        failed.value = true
      }
    } finally {
      if (token === generation) {
        busy.value = false
        if (refreshQueued) {
          refreshQueued = false
          void load()
        }
      }
    }
  }
  return { rows, busy, failed, more, reset, refresh: () => load(), next: () => load(failed.value ? retryBefore : cursor) }
}
