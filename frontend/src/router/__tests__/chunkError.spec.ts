import { beforeEach, describe, expect, it, vi } from 'vitest'
import {
  CHUNK_RELOAD_ATTEMPTED_KEY,
  CHUNK_RELOAD_DEBOUNCE_MS,
  handleChunkLoadError,
  isChunkLoadError,
  registerChunkPreloadErrorListener
} from '../chunkError'

function createMemoryStorage(): Storage {
  const store = new Map<string, string>()
  return {
    get length() {
      return store.size
    },
    clear() {
      store.clear()
    },
    getItem(key: string) {
      return store.has(key) ? store.get(key)! : null
    },
    key(index: number) {
      return Array.from(store.keys())[index] ?? null
    },
    removeItem(key: string) {
      store.delete(key)
    },
    setItem(key: string, value: string) {
      store.set(key, String(value))
    }
  }
}

describe('isChunkLoadError', () => {
  it('matches ChunkLoadError by error name', () => {
    const err = new Error('Something went wrong')
    err.name = 'ChunkLoadError'
    expect(isChunkLoadError(err)).toBe(true)
  })

  it.each([
    ['Chrome/Edge dynamic import', 'Failed to fetch dynamically imported module: https://example.com/assets/OverviewView-abc.js'],
    ['Safari dynamic import', 'Importing a module script failed.'],
    ['Firefox dynamic import', 'error loading dynamically imported module: https://example.com/assets/OverviewView-abc.js'],
    ['Firefox dynamic import mixed case', 'TypeError: Error Loading Dynamically Imported Module'],
    ['Vite CSS preload', 'Unable to preload CSS for /assets/OverviewView-abc.css'],
    ['Webpack JS chunk', 'Loading chunk 12 failed.'],
    ['Webpack CSS chunk', 'Loading CSS chunk 12 failed.']
  ])('matches %s errors', (_label, message) => {
    expect(isChunkLoadError(new Error(message))).toBe(true)
    expect(isChunkLoadError(message)).toBe(true)
  })

  it('does not match ordinary non-chunk errors or empty values', () => {
    expect(isChunkLoadError(new Error('Network Error'))).toBe(false)
    expect(isChunkLoadError(new TypeError('Cannot read properties of null'))).toBe(false)
    expect(isChunkLoadError(null)).toBe(false)
    expect(isChunkLoadError(undefined)).toBe(false)
    expect(isChunkLoadError({})).toBe(false)
  })
})

describe('handleChunkLoadError', () => {
  let storage: Storage
  let endNavigation: ReturnType<typeof vi.fn>
  let reload: ReturnType<typeof vi.fn>

  beforeEach(() => {
    storage = createMemoryStorage()
    endNavigation = vi.fn()
    reload = vi.fn()
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  it('always calls endNavigation() even for non-chunk errors and does not reload', () => {
    const result = handleChunkLoadError(new Error('Validation failed'), {
      endNavigation,
      reload,
      storage,
      now: () => 50000
    })

    expect(result).toBe(false)
    expect(endNavigation).toHaveBeenCalledTimes(1)
    expect(reload).not.toHaveBeenCalled()
    expect(storage.getItem(CHUNK_RELOAD_ATTEMPTED_KEY)).toBeNull()
  })

  it('reloads and records timestamp on first chunk-load error', () => {
    const result = handleChunkLoadError(new Error('Importing a module script failed'), {
      endNavigation,
      reload,
      storage,
      now: () => 100000
    })

    expect(result).toBe(true)
    expect(endNavigation).toHaveBeenCalledTimes(1)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(storage.getItem(CHUNK_RELOAD_ATTEMPTED_KEY)).toBe('100000')
  })

  it('enforces the 10-second reload debounce window', () => {
    storage.setItem(CHUNK_RELOAD_ATTEMPTED_KEY, '100000')

    // Within 10s cooldown -> should NOT reload, but MUST still endNavigation
    const blocked = handleChunkLoadError(new Error('error loading dynamically imported module'), {
      endNavigation,
      reload,
      storage,
      now: () => 100000 + CHUNK_RELOAD_DEBOUNCE_MS
    })

    expect(blocked).toBe(false)
    expect(endNavigation).toHaveBeenCalledTimes(1)
    expect(reload).not.toHaveBeenCalled()
    expect(storage.getItem(CHUNK_RELOAD_ATTEMPTED_KEY)).toBe('100000')

    // After > 10s -> reloads again and updates timestamp
    const allowed = handleChunkLoadError(new Error('Unable to preload CSS for /assets/foo.css'), {
      endNavigation,
      reload,
      storage,
      now: () => 100000 + CHUNK_RELOAD_DEBOUNCE_MS + 1
    })

    expect(allowed).toBe(true)
    expect(endNavigation).toHaveBeenCalledTimes(2)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(storage.getItem(CHUNK_RELOAD_ATTEMPTED_KEY)).toBe(
      String(100000 + CHUNK_RELOAD_DEBOUNCE_MS + 1)
    )
  })

  it('recovers cleanly when stored timestamp is corrupt', () => {
    storage.setItem(CHUNK_RELOAD_ATTEMPTED_KEY, 'not-a-number')

    const result = handleChunkLoadError(new Error('Failed to fetch dynamically imported module'), {
      endNavigation,
      reload,
      storage,
      now: () => 250000
    })

    expect(result).toBe(true)
    expect(endNavigation).toHaveBeenCalledTimes(1)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(storage.getItem(CHUNK_RELOAD_ATTEMPTED_KEY)).toBe('250000')
  })
})

describe('registerChunkPreloadErrorListener', () => {
  beforeEach(() => {
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  it('prevents default and triggers chunk error recovery on vite:preloadError', () => {
    const storage = createMemoryStorage()
    const endNavigation = vi.fn()
    const reload = vi.fn()

    const cleanup = registerChunkPreloadErrorListener(window, {
      endNavigation,
      reload,
      storage,
      now: () => 42000
    })

    const event = new CustomEvent('vite:preloadError', {
      cancelable: true,
      detail: new Error('Unable to preload CSS for /assets/chunk.css')
    })

    window.dispatchEvent(event)

    expect(event.defaultPrevented).toBe(true)
    expect(endNavigation).toHaveBeenCalledTimes(1)
    expect(reload).toHaveBeenCalledTimes(1)
    expect(storage.getItem(CHUNK_RELOAD_ATTEMPTED_KEY)).toBe('42000')

    cleanup()

    // After cleanup, dispatching again should not trigger handlers
    const event2 = new CustomEvent('vite:preloadError', {
      cancelable: true,
      detail: new Error('Unable to preload CSS for /assets/chunk2.css')
    })
    window.dispatchEvent(event2)
    expect(event2.defaultPrevented).toBe(false)
    expect(endNavigation).toHaveBeenCalledTimes(1)
    expect(reload).toHaveBeenCalledTimes(1)
  })

  it('falls back to Unable to preload CSS when event.detail is missing', () => {
    const storage = createMemoryStorage()
    const endNavigation = vi.fn()
    const reload = vi.fn()

    const cleanup = registerChunkPreloadErrorListener(window, {
      endNavigation,
      reload,
      storage,
      now: () => 64000
    })

    const event = new Event('vite:preloadError', { cancelable: true })
    window.dispatchEvent(event)

    expect(event.defaultPrevented).toBe(true)
    expect(endNavigation).toHaveBeenCalledTimes(1)
    expect(reload).toHaveBeenCalledTimes(1)

    cleanup()
  })
})
