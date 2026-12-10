import { onBeforeUnmount, ref, shallowRef, type Ref } from 'vue'

// useResource loads data with loading/error state, optional polling, and stale-response protection.
export function useResource<T>(loader: () => Promise<T>, opts: { pollMs?: number; immediate?: boolean } = {}) {
  const data = shallowRef<T | null>(null) as Ref<T | null>
  const error = ref<unknown>(null)
  const loading = ref(false)
  let seq = 0
  let timer: ReturnType<typeof setInterval> | null = null

  async function reload(silent = false): Promise<void> {
    const mine = ++seq
    if (!silent) loading.value = data.value === null
    try {
      const v = await loader()
      if (mine === seq) {
        data.value = v
        error.value = null
      }
    } catch (e) {
      if (mine === seq) error.value = e
    } finally {
      if (mine === seq) loading.value = false
    }
  }

  if (opts.immediate !== false) void reload()
  if (opts.pollMs) timer = setInterval(() => void reload(true), opts.pollMs)
  onBeforeUnmount(() => {
    if (timer) clearInterval(timer)
  })
  return { data, error, loading, reload }
}

// useAction wraps a mutation with busy + error state.
export function useAction<A extends unknown[], R>(fn: (...args: A) => Promise<R>) {
  const busy = ref(false)
  const error = ref<unknown>(null)
  async function run(...args: A): Promise<R | undefined> {
    busy.value = true
    error.value = null
    try {
      return await fn(...args)
    } catch (e) {
      error.value = e
      return undefined
    } finally {
      busy.value = false
    }
  }
  return { busy, error, run }
}
