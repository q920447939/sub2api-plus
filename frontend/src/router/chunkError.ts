export const CHUNK_RELOAD_ATTEMPTED_KEY = 'chunk_reload_attempted'
export const CHUNK_RELOAD_DEBOUNCE_MS = 10000

export interface HandleChunkLoadErrorOptions {
  endNavigation?: () => void
  reload?: () => void
  now?: () => number
  storage?: Storage
}

const CHUNK_ERROR_MESSAGE_PATTERNS = [
  'Failed to fetch dynamically imported module',
  'Importing a module script failed',
  'Unable to preload CSS',
  'Loading chunk',
  'Loading CSS chunk',
] as const

const FIREFOX_CHUNK_ERROR_PATTERN = 'error loading dynamically imported module'

function extractErrorDetails(error: unknown): { name: string; message: string } {
  if (typeof error === 'string') {
    return { name: '', message: error }
  }
  if (error && typeof error === 'object') {
    const record = error as Record<string, unknown>
    return {
      name: typeof record.name === 'string' ? record.name : '',
      message: typeof record.message === 'string' ? record.message : ''
    }
  }
  return { name: '', message: '' }
}

/**
 * Detect dynamic import / CSS chunk preload failures across Chrome/Edge, Safari,
 * Firefox, and Vite/Webpack bundles.
 */
export function isChunkLoadError(error: unknown): boolean {
  const { name, message } = extractErrorDetails(error)
  if (name === 'ChunkLoadError') {
    return true
  }
  if (!message) {
    return false
  }
  if (CHUNK_ERROR_MESSAGE_PATTERNS.some((pattern) => message.includes(pattern))) {
    return true
  }
  return message.toLowerCase().includes(FIREFOX_CHUNK_ERROR_PATTERN)
}

/**
 * Always clears navigation loading state so stale spinners cannot get stuck,
 * and triggers a debounced page reload (10s cooldown via sessionStorage) when a
 * chunk-load error is detected.
 */
export function handleChunkLoadError(error: unknown, opts: HandleChunkLoadErrorOptions = {}): boolean {
  opts.endNavigation?.()

  if (!isChunkLoadError(error)) {
    return false
  }

  const storage =
    opts.storage ?? (typeof sessionStorage !== 'undefined' ? sessionStorage : undefined)
  const now = (opts.now ?? Date.now)()

  let lastReload: string | null = null
  try {
    lastReload = storage?.getItem(CHUNK_RELOAD_ATTEMPTED_KEY) ?? null
  } catch {
    lastReload = null
  }

  const lastReloadTs = lastReload !== null ? Number.parseInt(lastReload, 10) : Number.NaN
  if (!lastReload || !Number.isFinite(lastReloadTs) || now - lastReloadTs > CHUNK_RELOAD_DEBOUNCE_MS) {
    try {
      storage?.setItem(CHUNK_RELOAD_ATTEMPTED_KEY, now.toString())
    } catch {
      // Ignore storage write errors (e.g. private browsing / quota exceeded)
    }
    console.warn('Chunk load error detected, reloading page to fetch latest version...')
    const reload =
      opts.reload ??
      (() => {
        if (typeof window !== 'undefined') {
          window.location.reload()
        }
      })
    reload()
    return true
  }

  console.error('Chunk load error persists after reload. Please clear browser cache.')
  return false
}

type EventTargetLike = {
  addEventListener: (type: string, listener: EventListener) => void
  removeEventListener: (type: string, listener: EventListener) => void
}

/**
 * Register a listener for Vite's `vite:preloadError` event so CSS/JS preload
 * failures on stale tabs trigger `handleChunkLoadError` recovery.
 */
export function registerChunkPreloadErrorListener(
  target: EventTargetLike | undefined = typeof window !== 'undefined' ? window : undefined,
  opts: HandleChunkLoadErrorOptions = {}
): () => void {
  if (!target) {
    return () => {}
  }

  const listener: EventListener = (event) => {
    event.preventDefault()
    const detail = (event as CustomEvent).detail
    handleChunkLoadError(detail ?? new Error('Unable to preload CSS'), opts)
  }

  target.addEventListener('vite:preloadError', listener)
  return () => {
    target.removeEventListener('vite:preloadError', listener)
  }
}
