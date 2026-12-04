import { apiClient } from './client'
export interface HubAccount { id:number; email:string; plan:string; status:string; schedulable:boolean; iat:number; exp:number; remaining_hours:number; quota:Record<string,number|string|null>; assigned_users?:{id:number;name:string}[]; pool_shared?:boolean; locked?:boolean; owner_uid?:number; archived?:boolean; degraded_until?:number }
export interface SwapRequest {id:string;user_id?:number;username?:string;status:string;reason:string;detail?:string;created_at:number;from_account_id:number;recommended_account_id?:number;candidates?:number[]}
export interface HubState {pending_request?:SwapRequest|null;accounts:HubAccount[];is_admin:boolean;guide_url:string;pull_key_exists:boolean;pull_key_mask:string|null;available_accounts?:HubAccount[];active_users?:{id:number;username:string;role:string}[];swap_requests:SwapRequest[]}
export interface Tokens {id_token:string;access_token:string;account_id:string}
export function accessOnly(value:Tokens):Tokens {if(!value.id_token||!value.access_token||Object.prototype.hasOwnProperty.call(value,'refresh_token'))throw new Error('Unsafe token payload');return {id_token:value.id_token,access_token:value.access_token,account_id:value.account_id}}
const root='/glm-status/api/codex-token/'
export const codexHub={
 async me(){return (await apiClient.get<HubState>(root+'me',{baseURL:''})).data},
 async action(path:string,body:Record<string,unknown>={}){return (await apiClient.post<{message?:string;pull_key?:string}>(root+path,body,{baseURL:'',timeout:60000})).data},
 async export(id:number){const d=(await apiClient.post<{tokens:Tokens;cockpit_deeplink:string}>(root+'export',{account_id:id},{baseURL:'',timeout:60000})).data;d.tokens=accessOnly(d.tokens);return d}
}
