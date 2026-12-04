import { computed, ref, watch } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { codexHub, type HubState } from '@/api/codexHub'

export function hasCodexTokenAccess(me: HubState): boolean {
  return me.is_admin || me.accounts.length > 0 || Boolean(me.pending_request) ||
    me.swap_requests?.some(r => r.status === 'pending') === true
}
const allowed = ref(false)
let userId: number | undefined
let loaded = false
let pending: Promise<boolean> | null = null
let generation = 0

export function useCodexTokenAccess() {
  const auth = useAuthStore()
  function reset() {
    userId = auth.user?.id
    allowed.value = false
    loaded = false
    pending = null
    generation++
  }
  watch(() => auth.user?.id, () => { if (userId !== auth.user?.id) reset() }, { immediate: true, flush: 'sync' })
  async function ensureCodexTokenAccessLoaded(): Promise<boolean> {
    if (auth.isAdmin) return true
    if (!auth.user?.id) return false
    if (userId !== auth.user.id) reset()
    if (loaded) return allowed.value
    if (pending) return pending
    const current = generation
    pending = codexHub.me().then(me => {
      if (current !== generation) return false
      allowed.value = hasCodexTokenAccess(me)
      loaded = true
      return allowed.value
    }).catch(() => false).finally(() => {
      if (current === generation) pending = null
    })
    return pending
  }
  return {
    canAccessCodexTokens: computed(() => auth.isAdmin || Boolean(auth.user?.id && userId === auth.user.id && allowed.value)),
    ensureCodexTokenAccessLoaded
  }
}
