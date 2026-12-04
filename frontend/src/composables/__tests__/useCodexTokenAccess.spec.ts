import { it,expect,vi } from 'vitest'
import { reactive, effectScope, nextTick } from 'vue'
const mocks=vi.hoisted(()=>({me:vi.fn()}))
vi.mock('@/api/codexHub',()=>({codexHub:{me:mocks.me}}))
let auth: {user:{id:number}|null;isAdmin:boolean}
vi.mock('@/stores/auth',()=>({useAuthStore:()=>auth}))
import { useCodexTokenAccess } from '../useCodexTokenAccess'
it('allows admins immediately; caches bound users; hides unbound users and resets on identity changes',async()=>{
 auth=reactive({user:{id:1},isAdmin:true})
 const scope=effectScope();const access=scope.run(()=>useCodexTokenAccess())!
 expect(access.canAccessCodexTokens.value).toBe(true);await access.ensureCodexTokenAccessLoaded();expect(mocks.me).not.toHaveBeenCalled()
 auth.isAdmin=false;auth.user={id:34};mocks.me.mockResolvedValue({accounts:[{id:37}],swap_requests:[]})
 expect(access.canAccessCodexTokens.value).toBe(false);await access.ensureCodexTokenAccessLoaded();await access.ensureCodexTokenAccessLoaded();expect(access.canAccessCodexTokens.value).toBe(true);expect(mocks.me).toHaveBeenCalledTimes(1)
 auth.user={id:50};mocks.me.mockResolvedValue({accounts:[],swap_requests:[]});expect(access.canAccessCodexTokens.value).toBe(false);await access.ensureCodexTokenAccessLoaded();expect(access.canAccessCodexTokens.value).toBe(false)
 auth.user={id:51};let finish!:(v:unknown)=>void;mocks.me.mockImplementation(()=>new Promise(r=>{finish=r}));const old=access.ensureCodexTokenAccessLoaded();auth.user=null;finish({accounts:[{id:37}]});await old;await nextTick();expect(access.canAccessCodexTokens.value).toBe(false);scope.stop()
})
