import { mount,flushPromises } from '@vue/test-utils'
import { describe,it,expect,vi,beforeEach } from 'vitest'
import View from '../CodexTokensView.vue'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import { accessOnly } from '@/api/codexHub'
const mocks=vi.hoisted(()=>({replace:vi.fn(),me:vi.fn(),action:vi.fn(),export:vi.fn(),success:vi.fn(),error:vi.fn()}))
vi.mock('@/api/codexHub',async original=>({...await original<typeof import('@/api/codexHub')>(),codexHub:{me:mocks.me,action:mocks.action,export:mocks.export}}))
vi.mock('vue-router',()=>({useRouter:()=>({replace:mocks.replace})}))
vi.mock('@/stores/auth',()=>({useAuthStore:()=>({user:{id:34}})}))
vi.mock('@/stores/app',()=>({useAppStore:()=>({showSuccess:mocks.success,showError:mocks.error})}))
vi.mock('vue-i18n',async original=>({...await original<typeof import('vue-i18n')>(),useI18n:()=>({t:(key:string)=>key})}))
const account={id:37,email:'abc***@example.test',plan:'pro',status:'error',schedulable:true,iat:100,exp:9999999999,remaining_hours:100,quota:{codex_5h_used_percent:20,codex_7d_used_percent:60},assigned_users:[{id:34,name:'魏钰坤'}]}
let admin=false
const fixture=()=>({accounts:[account],is_admin:admin,guide_url:'',pull_key_exists:false,pull_key_mask:null,available_accounts:[account],active_users:[{id:34,username:'魏钰坤',role:'user'}],swap_requests:[]})
const create=async()=>{const w=mount(View,{global:{stubs:{AppLayout:{template:'<div><slot/></div>'}}}});await flushPromises();return w}
beforeEach(()=>{vi.clearAllMocks();admin=false;mocks.me.mockImplementation(async()=>fixture());mocks.action.mockResolvedValue({message:'saved'})})
describe('native Codex token workspace',()=>{
 it('renders owned error account, quota and diagnosis through native dialog',async()=>{const w=await create();expect(w.text()).toContain(account.email);expect(w.text()).toContain('60%');await w.findAll('button').find(b=>b.text().includes('codexHub.diagnose'))!.trigger('click');await flushPromises();expect(document.body.textContent).toContain('codexHub.diagnoseTitle');const option=Array.from(document.body.querySelectorAll('button')).find(b=>b.textContent?.includes('codexHub.reason.expired'))!;option.click();await flushPromises();expect(mocks.action).toHaveBeenCalledWith('troubleshoot',{account_id:37,reason:'expired'});w.unmount()})
 it('shows native admin assignments and pool toggle actions',async()=>{admin=true;const w=await create();await w.findAll('button').find(b=>b.text().includes('codexHub.pool'))!.trigger('click');await flushPromises();expect(w.text()).toContain('魏钰坤');expect(w.find('textarea').exists()).toBe(false);expect(w.find('select').exists()).toBe(false);w.findComponent(Select).vm.$emit('update:modelValue',34);await flushPromises();await w.findAll('button').find(b=>b.text()==='codexHub.assign')!.trigger('click');await flushPromises();expect(mocks.action).toHaveBeenCalledWith('admin/assign',{account_id:37,user_id:34});w.findAllComponents(Toggle).at(-1)!.vm.$emit('update:modelValue',false);await flushPromises();expect(mocks.action).toHaveBeenCalledWith('admin/pool-mode',{account_id:37,pool_shared:false});w.unmount()})
 it('shows API error messages in native toast',async()=>{mocks.me.mockRejectedValueOnce({message:'session expired'});const w=await create();expect(mocks.error).toHaveBeenCalledWith('session expired');w.unmount()})
 it('redirects an unassigned user away from the workspace',async()=>{mocks.me.mockResolvedValueOnce({...fixture(),accounts:[]});const w=await create();expect(mocks.replace).toHaveBeenCalledWith('/dashboard');w.unmount()})
 it('never accepts refresh credentials and returns only three token fields',()=>{const good={id_token:'synthetic',access_token:'synthetic',account_id:'synthetic'};expect(accessOnly(good)).toEqual(good);expect(()=>accessOnly({...good,refresh_token:'synthetic'} as typeof good)).toThrow();expect(accessOnly({...good,extra:'discard'} as typeof good)).toEqual(good)})
})
