<script setup lang="ts">
import { computed, ref, onMounted, h } from 'vue'
import { useRouter } from 'vue-router'
import { hasCodexTokenAccess } from '@/composables/useCodexTokenAccess'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import StatCard from '@/components/common/StatCard.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import CodexQuota from '@/components/codex/CodexQuota.vue'
import { codexHub, type HubState, type HubAccount } from '@/api/codexHub'
import { useAuthStore } from '@/stores/auth'
import { useAppStore } from '@/stores/app'
const router=useRouter()
const {t}=useI18n(),app=useAppStore(),auth=useAuthStore()
const state=ref<HubState>(),loading=ref(true),busy=ref(false),tab=ref('mine'),selected=ref<number|null>(null),showDiagnoseModal=ref(false),searchQuery=ref(''),archives=ref(false),filter=ref('all'),os=ref('mac'),newKey=ref('')
const assignees=ref<Record<number,number|null>>({}),targets=ref<Record<string,number|null>>({})
const account=computed(()=>state.value?.accounts.find(a=>a.id===selected.value)||state.value?.accounts[0])
const pending=computed(()=>state.value?.swap_requests.filter(r=>r.status==='pending')||[])
const myPending=computed(()=>pending.value.filter(r=>!state.value?.is_admin||r.user_id===auth.user?.id))
const all=computed(()=>state.value?.available_accounts||[])
const managed=computed(()=>all.value.filter(a=>!a.archived))
const users=computed(()=>(state.value?.active_users||[]).map(u=>({value:u.id,label:'#'+u.id+' '+(u.username||t('codexHub.admin'))})))
const reasonIcons=['key','lightbulb','chart'] as const
const filters=['all','assigned','spare','public','error']
function spare(a:HubAccount){return ![38,39,43].includes(a.id)&&!a.locked&&!a.owner_uid&&!a.assigned_users?.length&&a.status==='active'&&a.exp>Date.now()/1000&&a.quota.codex_7d_used_percent!=null&&Number(a.quota.codex_7d_used_percent)<90}
function match(a:HubAccount,f:string){return f==='all'||f==='assigned'&&!!a.assigned_users?.length||f==='spare'&&spare(a)||f==='public'&&a.schedulable||f==='error'&&(a.status!=='active'||a.exp<Date.now()/1000||(a.degraded_until||0)>Date.now()/1000)}
const visible=computed(()=>all.value.filter(a=>(archives.value||!a.archived)&&match(a,filter.value)&&[a.id,a.email,...(a.assigned_users||[]).map(u=>u.name)].join(' ').toLowerCase().includes(searchQuery.value.toLowerCase().replace(/^#/,''))))
const stats=computed(()=>[{key:'total',value:managed.value.length,variant:'primary' as const,icon:'grid' as const},{key:'assigned',value:managed.value.filter(a=>a.assigned_users?.length).length,variant:'success' as const,icon:'users' as const},{key:'spare',value:managed.value.filter(spare).length,variant:'primary' as const,icon:'key' as const},{key:'attention',value:managed.value.filter(a=>match(a,'error')).length+' / '+pending.value.length,variant:'warning' as const,icon:'bell' as const}])
const plan=(a:HubAccount)=>a.plan.toLowerCase()==='pro'?'Pro':a.plan.toLowerCase().includes('lite')?'Pro Lite':a.plan
const hours=(a:HubAccount)=>a.exp>0&&Number.isFinite(a.remaining_hours)?Math.max(0,a.remaining_hours)+'h':'—'
const date=(v:number|string|null|undefined)=>!v?'—':new Date(typeof v==='number'?v*1000:v).toLocaleString()
function error(e:unknown){app.showError(e&&typeof e==='object'&&'message' in e?String(e.message):t('codexHub.failed'))}
async function load(){loading.value=true;try{state.value=await codexHub.me();if(!hasCodexTokenAccess(state.value)){await router.replace('/dashboard');return;}if(!state.value.accounts.some(a=>a.id===selected.value))selected.value=state.value.accounts[0]?.id??null;for(const r of pending.value)targets.value[r.id]=r.recommended_account_id??r.candidates?.[0]??null}catch(e){error(e)}finally{loading.value=false}}
async function run(fn:()=>Promise<void>){if(busy.value)return;busy.value=true;try{await fn()}catch(e){error(e)}finally{busy.value=false}}
async function act(path:string,body:Record<string,unknown>){await run(async()=>{const r=await codexHub.action(path,body);await load();app.showSuccess(r.message||t('codexHub.saved'))})}
async function exportToken(mode:string){if(!account.value)return;await run(async()=>{const d=await codexHub.export(account.value!.id);if(mode==='launch'){if(!d.cockpit_deeplink.startsWith('cockpit-tools://import?'))throw Error(t('codexHub.failed'));window.location.href=d.cockpit_deeplink}else if(mode==='copy'){await navigator.clipboard.writeText(JSON.stringify(d.tokens,null,2));app.showSuccess(t('codexHub.copied'))}else{const url=URL.createObjectURL(new Blob([JSON.stringify(d.tokens,null,2)],{type:'application/json'}));const a=document.createElement('a');a.href=url;a.download='codex-token.json';a.click();URL.revokeObjectURL(url)}})}
async function generate(){await run(async()=>{const r=await codexHub.action('pull-key');newKey.value=r.pull_key||'';await load();app.showSuccess(t('codexHub.keyCreated'))})}
const command=computed(()=>{const base=window.location.origin;const u=`${base}/glm-status/scripts/codex-token-sync.ps1`;const intra=base==='https://api.qingtianji.com'?` if($LASTEXITCODE){& $c --noproxy '*' --resolve api.qingtianji.com:443:10.10.20.52 -fsSL --connect-timeout 5 '${u}' -o $p};`:'';return os.value==='mac'?`curl -fsS '${base}/glm-status/scripts/codex-token-sync.py' -o "$HOME/.codex-token-sync-install.py" && python3 "$HOME/.codex-token-sync-install.py" --install --server '${base}' --key '${newKey.value}' && rm "$HOME/.codex-token-sync-install.py"`:`$p=Join-Path $env:TEMP 'codex-token-sync.ps1'; $c="$env:SystemRoot\\System32\\curl.exe"; & $c --noproxy '*' -fsL --connect-timeout 5 '${u}' -o $p; if($LASTEXITCODE){& $c -fsL --connect-timeout 5 '${u}' -o $p};${intra} powershell -NoProfile -ExecutionPolicy Bypass -File $p -Install -Server '${base}' -Key '${newKey.value}'; Remove-Item $p -ErrorAction SilentlyContinue`})
async function copyCommand(){await run(async()=>{await navigator.clipboard.writeText(command.value);app.showSuccess(t('codexHub.copied'))})}
function diagnose(reason:string){showDiagnoseModal.value=false;void act('troubleshoot',{account_id:account.value?.id,reason})}
function badge(a:HubAccount){return a.locked?t('codexHub.locked'):a.owner_uid?t('codexHub.owner'):a.pool_shared===false?t('codexHub.exclusive'):t('codexHub.shared')}
onMounted(load)
</script>
<template>
<AppLayout>
<div class="mx-auto max-w-7xl space-y-6">
 <div class="flex flex-wrap items-center justify-between gap-4">
<div v-if="state?.is_admin" class="inline-flex rounded-xl bg-gray-100 p-1 dark:bg-dark-800">
<button v-for="item in ['mine','pool']" :key="item" class="flex items-center gap-2 rounded-lg px-4 py-2.5 text-sm font-medium transition-colors" :class="tab===item?'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white':'text-gray-600 hover:text-gray-900 dark:text-dark-300 dark:hover:text-white'" @click="tab=item">
<Icon :name="item==='mine'?'key':'grid'" size="sm"/>{{t('codexHub.'+item)}}<span v-if="item==='pool'&&pending.length" class="rounded-full bg-red-500 px-2 py-0.5 text-xs text-white">{{pending.length}}</span>
</button>
</div>
<h2 v-else class="text-lg font-semibold text-gray-900 dark:text-white">{{t('codexHub.mine')}}</h2>
<div class="flex items-center gap-2.5">
<a v-if="state?.guide_url" :href="state.guide_url" target="_blank" rel="noreferrer" class="btn btn-secondary btn-sm">
<Icon name="document" size="sm"/>{{t('codexHub.guide')}}<Icon name="externalLink" size="xs"/>
</a>
<button class="btn btn-secondary btn-sm" :disabled="loading||busy" @click="load">
<Icon name="refresh" size="sm" :class="loading&&'animate-spin'"/>{{t('codexHub.refresh')}}</button>
</div>
</div>
 <div v-if="loading" class="flex justify-center py-16">
<Icon name="refresh" size="lg" class="animate-spin text-primary-500"/>
</div>
 <template v-else-if="tab==='mine'||!state?.is_admin">
 <EmptyState v-if="!account" :title="t('codexHub.noAccount')" :description="t('codexHub.contact')">
<template #icon>
<Icon name="key" size="xl"/>
</template>
</EmptyState>
 <div v-else class="card overflow-hidden">
<div class="card-header flex flex-wrap items-center justify-between gap-4">
<div class="flex min-w-0 items-center gap-3.5">
<PlatformIcon platform="openai" size="lg"/>
<div class="min-w-0">
<Select v-if="state!.accounts.length>1" v-model="selected" :options="state!.accounts.map(a=>({value:a.id,label:'#'+a.id+' · '+a.email}))"/>
<h2 v-else class="truncate text-lg font-semibold text-gray-900 dark:text-white">#{{account.id}} · {{account.email}}</h2>
<div class="mt-2 flex gap-2">
<span class="badge badge-primary">{{plan(account)}}</span>
<span class="badge" :class="account.status==='active'?'badge-success':'badge-danger'">{{account.status}}</span>
</div>
</div>
</div>
<div class="flex flex-wrap items-center gap-2.5">
<button class="btn btn-primary" :disabled="busy||account.status!=='active'" @click="exportToken('launch')">
<Icon name="bolt" size="sm"/>{{t('codexHub.launch')}}</button>
<button class="btn btn-secondary" :disabled="busy" @click="exportToken('copy')">
<Icon name="copy" size="sm"/>{{t('codexHub.copyJson')}}</button>
<button class="btn btn-secondary" :disabled="busy" @click="exportToken('download')">
<Icon name="download" size="sm"/>{{t('codexHub.download')}}</button>
</div>
</div>
 <div class="card-body space-y-5">
<div class="grid gap-4 sm:grid-cols-2">
<CodexQuota :label="t('codexHub.five')" :value="account.quota.codex_5h_used_percent"/>
<CodexQuota :label="t('codexHub.week')" :value="account.quota.codex_7d_used_percent" :hint="t('codexHub.reset')+' '+date(account.quota.codex_7d_reset_at)"/>
</div>
<div class="grid gap-4 text-sm sm:grid-cols-3">
<div v-for="m in [{key:'issued',value:date(account.iat)},{key:'expires',value:date(account.exp)},{key:'remaining',value:hours(account)}]" :key="m.key">
<p class="text-gray-500 dark:text-dark-400">{{t('codexHub.'+m.key)}}</p>
<p class="mt-1 font-medium text-gray-900 dark:text-white">{{m.value}}</p>
</div>
</div>
<div v-for="r in myPending" :key="r.id" class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-200 bg-amber-50 p-4 text-sm text-amber-800 dark:border-amber-700/50 dark:bg-amber-900/20 dark:text-amber-300">
<span>{{t('codexHub.pending')}} · {{t('codexHub.reason.'+r.reason)}} · {{date(r.created_at)}}</span>
<button class="btn btn-ghost btn-sm" :disabled="busy" @click="act('swap-request/cancel',{})">{{t('codexHub.cancel')}}</button>
</div>
</div>
 <div class="card-footer flex flex-wrap items-center justify-between gap-3 bg-gray-50/50 dark:bg-dark-800/40">
<p class="max-w-xl text-sm text-gray-500 dark:text-dark-300">{{t('codexHub.help')}}</p>
<button class="btn btn-secondary btn-sm" @click="showDiagnoseModal=true">
<Icon name="sync" size="sm"/>{{t('codexHub.diagnose')}}</button>
</div>
</div>
 <div class="card">
<div class="card-header flex flex-wrap items-center justify-between gap-4">
<div>
<h2 class="text-lg font-semibold text-gray-900 dark:text-white">{{t('codexHub.automatic')}}</h2>
<span class="mt-2 inline-block text-sm text-gray-500">{{state?.pull_key_mask||t('codexHub.noKey')}}</span>
</div>
<button class="btn btn-secondary btn-sm" :disabled="busy||!account" @click="generate">
<Icon name="key" size="sm"/>{{t('codexHub.generate')}}</button>
</div>
<div class="card-body">
<template v-if="newKey">
<div class="mb-3 flex flex-wrap items-center justify-between gap-3">
<div class="inline-flex rounded-lg bg-gray-100 p-1 dark:bg-dark-800">
<button v-for="platform in ['mac','windows']" :key="platform" class="btn btn-ghost btn-sm" :class="os===platform&&'bg-white shadow-sm dark:bg-dark-700'" @click="os=platform">{{platform==='mac'?'macOS (LaunchAgent)':'Windows (PowerShell)'}}</button>
</div>
<button class="btn btn-secondary btn-sm" @click="copyCommand">
<Icon name="copy" size="sm"/>{{t('codexHub.copyCommand')}}</button>
</div>
<pre class="overflow-x-auto whitespace-pre-wrap break-all rounded-xl bg-gray-950 p-5 text-xs leading-6 text-emerald-300">
<code>{{command}}</code>
</pre>
<p class="mt-3 text-xs text-amber-600 dark:text-amber-400">{{t('codexHub.keyPrivate')}}</p>
</template>
<ol v-else class="grid gap-4 text-sm text-gray-500 dark:text-dark-300 sm:grid-cols-3">
<li v-for="n in 3" :key="n">
<span class="mb-2 flex h-7 w-7 items-center justify-center rounded-full bg-primary-50 font-semibold text-primary-600 dark:bg-primary-900/30">{{n}}</span>{{t(['codexHub.step1','codexHub.step2','codexHub.step3'][n-1])}}</li>
</ol>
</div>
</div>
 </template>
 <template v-else-if="state?.is_admin">
<div class="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
<StatCard v-for="s in stats" :key="s.key" :title="t('codexHub.stat.'+s.key)" :value="s.value" :icon-variant="s.variant" :icon="()=>h(Icon,{name:s.icon})"/>
</div>
 <div v-if="pending.length" class="card border-amber-200/80 dark:border-amber-700/50">
<div class="card-header flex items-center gap-2">
<Icon name="bell" class="text-amber-500"/>
<h2 class="font-semibold">{{t('codexHub.approvals')}}</h2>
</div>
<div class="divide-y divide-gray-100 dark:divide-dark-700">
<div v-for="r in pending" :key="r.id" class="flex flex-wrap items-center justify-between gap-4 p-5">
<div>
<p class="font-semibold text-gray-900 dark:text-white">{{r.username}} · #{{r.from_account_id}}</p>
<p class="mt-1 text-sm text-gray-500">{{t('codexHub.reason.'+r.reason)}} · {{date(r.created_at)}}</p>
<p v-if="r.detail" class="mt-1 max-w-lg break-words text-sm text-gray-500">{{r.detail}}</p>
</div>
<div class="flex flex-wrap items-center gap-2">
<div class="w-48">
<Select v-model="targets[r.id]" :options="(r.candidates||[]).map(id=>({value:id,label:'#'+id}))"/>
</div>
<button class="btn btn-success btn-sm" :disabled="busy||!targets[r.id]" @click="act('admin/swap-requests/'+r.id+'/decide',{decision:'approve',account_id:targets[r.id]})">{{t('codexHub.approve')}}</button>
<button class="btn btn-danger btn-sm" :disabled="busy" @click="act('admin/swap-requests/'+r.id+'/decide',{decision:'reject'})">{{t('codexHub.reject')}}</button>
</div>
</div>
</div>
</div>
 <div class="flex flex-wrap items-center justify-between gap-4">
<div class="inline-flex flex-wrap rounded-xl bg-gray-100 p-1 dark:bg-dark-800">
<button v-for="f in filters" :key="f" class="rounded-lg px-3 py-2 text-sm font-medium" :class="filter===f?'bg-white text-gray-900 shadow-sm dark:bg-dark-700 dark:text-white':'text-gray-500 dark:text-dark-300'" @click="filter=f">{{t('codexHub.filter.'+f)}} ({{managed.filter(a=>match(a,f)).length}})</button>
</div>
<div class="flex flex-wrap items-center gap-3">
<SearchInput v-model="searchQuery" :placeholder="t('codexHub.search')"/>
<label class="flex items-center gap-2 text-xs text-gray-500">
<Toggle v-model="archives"/>{{t('codexHub.archives')}}</label>
</div>
</div>
 <div class="grid gap-5 md:grid-cols-2 xl:grid-cols-3">
<article v-for="acc in visible" :key="acc.id" class="card card-hover flex flex-col overflow-hidden">
<div class="flex items-start justify-between gap-3 border-b border-gray-100 px-5 py-4 dark:border-dark-700">
<div class="flex min-w-0 gap-2.5">
<PlatformIcon platform="openai" size="md"/>
<div class="min-w-0">
<p class="font-semibold text-gray-900 dark:text-white">#{{acc.id}} <span class="badge badge-primary ml-1">{{plan(acc)}}</span>
</p>
<p class="mt-1 truncate text-xs text-gray-500" :title="acc.email">{{acc.email}}</p>
</div>
</div>
<div class="flex shrink-0 flex-col items-end gap-1.5"><span class="badge" :class="acc.locked||acc.pool_shared===false?'badge-primary':acc.owner_uid?'badge-warning':'badge-success'">{{badge(acc)}}</span><span v-if="acc.status!=='active'" class="badge badge-danger">{{t('codexHub.unhealthy')}}</span></div>
</div>
 <div class="flex-1 space-y-4 p-5">
<div class="space-y-3 rounded-xl border border-gray-100 bg-gray-50/80 p-3.5 dark:border-dark-700/60 dark:bg-dark-900/50">
<p class="text-xs font-medium text-gray-500 dark:text-dark-300">{{t('codexHub.assignees')}}</p>
<div class="flex min-h-7 flex-wrap gap-2">
<span v-for="u in acc.assigned_users" :key="u.id" class="inline-flex items-center gap-1.5 rounded-lg bg-white px-2.5 py-1 text-sm font-medium text-gray-800 shadow-sm dark:bg-dark-700 dark:text-white">
<Icon name="user" size="xs"/>{{u.name}}<button v-if="!acc.owner_uid&&!acc.locked" class="ml-1 text-gray-400 hover:text-red-500" :disabled="busy" :aria-label="t('codexHub.revoke')+' '+u.name" @click="act('admin/assign',{account_id:acc.id,user_id:u.id,remove:true})">×</button>
</span>
<span v-if="!acc.assigned_users?.length" class="flex items-center gap-2 text-sm text-emerald-600 dark:text-emerald-400">
<span class="h-1.5 w-1.5 rounded-full bg-emerald-500"/>{{t('codexHub.unassigned')}}</span>
</div>
<div v-if="!acc.locked&&!acc.owner_uid" class="flex items-center gap-2">
<div class="min-w-0 flex-1">
<Select v-model="assignees[acc.id]" :options="users" searchable :placeholder="t('codexHub.chooseUser')" :aria-label="t('codexHub.chooseUser')+' #'+acc.id"/>
</div>
<button class="btn btn-primary btn-sm shrink-0" :disabled="busy||!assignees[acc.id]" @click="act('admin/assign',{account_id:acc.id,user_id:assignees[acc.id]})">{{t('codexHub.assign')}}</button>
</div>
</div>
<div class="space-y-2.5">
<CodexQuota compact :label="t('codexHub.fiveShort')" :value="acc.quota.codex_5h_used_percent"/>
<CodexQuota compact :label="t('codexHub.weekShort')" :value="acc.quota.codex_7d_used_percent"/>
</div>
</div>
 <div class="flex items-center justify-between gap-3 border-t border-gray-100 bg-gray-50/50 px-5 py-3 dark:border-dark-700 dark:bg-dark-800/60">
<label v-if="!acc.locked" class="flex items-center gap-2">
<Toggle :model-value="acc.schedulable" :disabled="busy" @update:model-value="v=>act('admin/pool-mode',{account_id:acc.id,pool_shared:v})"/>
<span class="text-xs font-medium text-gray-600 dark:text-dark-300">{{t('codexHub.shared')}}</span>
</label>
<span v-else class="text-xs text-gray-400">{{t('codexHub.locked')}}</span>
<div class="flex shrink-0 items-center gap-2">
<span class="text-xs text-gray-400">{{hours(acc)}}</span>
<button class="btn btn-ghost btn-sm !px-2.5 !py-1 text-xs" :title="t('codexHub.refresh')" :disabled="busy" @click="act('admin/refresh',{account_id:acc.id})">
<Icon name="refresh" size="xs"/>{{t('codexHub.testRefresh')}}</button>
</div>
</div>
</article>
</div>
<EmptyState v-if="!visible.length" :title="t('codexHub.noMatches')"/>
 </template>
 <BaseDialog :show="showDiagnoseModal" :title="t('codexHub.diagnoseTitle')" width="normal" @close="showDiagnoseModal=false">
<div class="space-y-3">
<button v-for="(reason,i) in ['expired','degraded','quota']" :key="reason" class="group flex w-full items-start gap-4 rounded-xl border border-gray-200 p-4 text-left transition-colors hover:border-primary-400 hover:bg-primary-50/50 dark:border-dark-600 dark:hover:border-primary-500 dark:hover:bg-primary-900/10" :disabled="busy" @click="diagnose(reason)">
<span class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-primary-50 text-primary-600 dark:bg-primary-900/30">
<Icon :name="reasonIcons[i]" size="md"/>
</span>
<span>
<span class="block text-sm font-semibold text-gray-900 dark:text-white">{{t('codexHub.reason.'+reason)}}</span>
<span class="mt-1 block text-xs leading-6 text-gray-500 dark:text-dark-300">{{t('codexHub.reasonHelp.'+reason)}}</span>
</span>
</button>
</div>
</BaseDialog>
</div>
</AppLayout>
</template>
