import {describe,it,expect,vi,beforeEach} from 'vitest'
import {codexHub} from '../codexHub'
const client=vi.hoisted(()=>({get:vi.fn(),post:vi.fn()}))
vi.mock('../client',()=>({apiClient:client}))
beforeEach(()=>vi.clearAllMocks())
describe('same-origin token hub adapter',()=>{
 it('keeps raw JSON and overrides API base URL without bypassing the shared client',async()=>{const raw={accounts:[],is_admin:false};client.get.mockResolvedValue({data:raw});expect(await codexHub.me()).toEqual(raw);expect(client.get).toHaveBeenCalledWith('/glm-status/api/codex-token/me',{baseURL:''})})
 it('preserves normalized backend error message for the toast',async()=>{const error={status:403,message:'未绑定此账号'};client.post.mockRejectedValue(error);await expect(codexHub.action('admin/assign',{})).rejects.toEqual(error)})
 it('rejects unsafe credentials before import, copy or download',async()=>{client.post.mockResolvedValue({data:{tokens:{id_token:'synthetic',access_token:'synthetic',refresh_token:'synthetic'},cockpit_deeplink:'cockpit-tools://import'}});await expect(codexHub.export(37)).rejects.toThrow('Unsafe token payload')})
})
