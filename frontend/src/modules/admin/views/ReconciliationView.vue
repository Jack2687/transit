<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowDownToLine, ArrowUpDown, ArrowUp, ArrowDown, Clock3, Link2, LoaderCircle, RefreshCw, Search, ShieldCheck, X } from 'lucide-vue-next'
import { useAdminAccounts } from '../composables/useAdminAccounts'
import { excludedAccountIds, includedSummaryRows } from '../utils/summaryTable'
import { billingRequest, type BillingKey, type ChannelSummaryRow, type ReconciliationAccount, type ReconciliationState, type SavedSummary } from '../api/reconciliation'
import { reconciliationDateRange, shanghaiDay, validReconciliationRange, type DatePreset } from '../utils/reconciliation'
import { filterSummaryRows, sortSummaryRows, summaryVisibleTotals, summaryReadTime, attachCachedBalances, parseSummarySort, summarySortStorageKey, type SummarySortKey, type SummarySortDirection } from '../utils/summaryTable'

const { locale } = useI18n()
const tr = (zh: string, en: string) => locale.value.startsWith('zh') ? zh : en
const { currentAccount } = useAdminAccounts()
const tab = ref<'summary' | 'history' | 'settings'>('summary')
const range = reactive(reconciliationDateRange('yesterday'))
const preset = ref<DatePreset>('yesterday')
const accountId = ref('')
const state = ref<ReconciliationState | null>(null)
const history = ref<SavedSummary[]>([])
const selected = ref<SavedSummary | null>(null)
const active = ref<SavedSummary | null>(null)
const loading = ref(false), submitting = ref(false), saving = ref(false)
const error = ref(''), notice = ref(''), filter = ref(''), upstreamFilter = ref('')
const sortKey = ref<SummarySortKey>('account'), sortDirection = ref<SummarySortDirection>('asc')
const timeout = ref(30)
const binding = ref<ReconciliationAccount | null>(null)
const siteId = ref(''), keyId = ref(''), confirmed = ref(false), keys = ref<BillingKey[]>([]), keyLoading = ref(false), keyError = ref('')
let epoch = 0, keyEpoch = 0, timer: ReturnType<typeof setTimeout> | undefined, controller = new AbortController(), disposed = false
const excluded = computed(() => excludedAccountIds(state.value?.accounts ?? []))
const eligible = computed(() => state.value?.accounts.filter(a => a.eligible && !excluded.value.has(a.id)) ?? [])
const excludedCount = computed(() => state.value?.accounts.filter(a => a.eligible && excluded.value.has(a.id)).length ?? 0)
const original = ref(false)
const selectedExcluded = computed(() => excluded.value.has(accountId.value))
const busy = computed(() => submitting.value || !!active.value)
const queryKey = computed(() => `${range.start}|${range.end}|${accountId.value}`)
const matches = (q: SavedSummary) => `${q.start}|${q.end}|${q.accountId}` === queryKey.value
const valid = computed(() => validReconciliationRange(range.start, range.end, shanghaiDay()) && (Date.parse(range.end) - Date.parse(range.start)) / 86400000 < 31)
const savedRows = computed(() => selected.value?.result.rows ?? [])
const includedRows = computed(() => includedSummaryRows(savedRows.value, excluded.value))
const omitted = computed(() => savedRows.value.length - includedRows.value.length)
const allRows = computed(() => attachCachedBalances(original.value ? savedRows.value : includedRows.value, state.value?.sites ?? []))
const visibleError = computed(() => {
 const q = selected.value
 if (q?.status === 'partial' && omitted.value && !original.value && q.completed === q.total && includedRows.value.every(row => row.status === 'success')) return ''
 return q?.error
})
const isExcludedRow = (row: ChannelSummaryRow) => row.accounts.some(a => excluded.value.has(a.id))
const filteredRows = computed(() => filterSummaryRows(allRows.value,upstreamFilter.value,filter.value))
const rows = computed(() => sortSummaryRows(filteredRows.value,sortKey.value,sortDirection.value,locale.value))
const totals = computed(() => selected.value ? summaryVisibleTotals(filteredRows.value) : undefined)
const upstreamOptions = computed(() => {
 const values=new Map<string,string>()
 for(const row of allRows.value){const id=row.siteId||'__unbound__';values.set(id,row.siteName||state.value?.sites.find(s=>s.id===row.siteId)?.name||(row.siteId||tr('未绑定','Unbound')))}
 return [...values].map(([id,name])=>({id,name})).sort((a,b)=>a.name.localeCompare(b.name,locale.value))
})
const sortColumns = computed(() => [
 {key:'account',label:tr('账号 / 渠道','Account / channel')},{key:'upstream',label:tr('上游 / Key','Upstream / key')},
 {key:'requests',label:tr('请求数','Requests')},{key:'revenue',label:tr('客户端实扣','Client charged')},{key:'cost',label:tr('上游消费','Upstream charged')},{key:'balance',label:tr('上游余额','Upstream balance')},
 {key:'profit',label:tr('毛利','Gross profit')},{key:'margin',label:tr('毛利率','Margin')},{key:'readTime',label:tr('最近读取','Last read')},
] as Array<{key:SummarySortKey;label:string}>)
function restoreSort(){
 try{const preference=parseSummarySort(currentAccount.value?.id?localStorage.getItem(summarySortStorageKey(currentAccount.value.id)):null);sortKey.value=preference.key;sortDirection.value=preference.direction}catch{sortKey.value='account';sortDirection.value='asc'}
}
function changeSort(key:SummarySortKey){
 if(sortKey.value===key)sortDirection.value=sortDirection.value==='asc'?'desc':'asc';else{sortKey.value=key;sortDirection.value=['account','upstream'].includes(key)?'asc':'desc'}
 if(currentAccount.value?.id){try{localStorage.setItem(summarySortStorageKey(currentAccount.value.id),JSON.stringify({version:1,key:sortKey.value,direction:sortDirection.value}))}catch{notice.value=tr('排序已应用，但浏览器无法保存排序偏好','Sorting applied, but this browser cannot save your preference')}}
}
const format = (value: unknown, digits = 6) => value == null || value === '' ? '—' : Number(value).toLocaleString(locale.value, { maximumFractionDigits: digits })
const time = (value?: string | null) => value ? new Date(value).toLocaleString(locale.value, {timeZone:'Asia/Shanghai', hour12:false}) : '—'
const label = (status: string) => ({queued:tr('等待查询','Queued'),running:tr('查询中','Querying'),success:tr('已保存','Saved'),partial:tr('部分结果','Partial'),failed:tr('查询失败','Failed'),interrupted:tr('已中断','Interrupted')}[status] ?? status)
const terminal = (q: SavedSummary) => !['queued','running'].includes(q.status)
function pick(p: Exclude<DatePreset,'custom'>) { preset.value = p; Object.assign(range, reconciliationDateRange(p)) }
function display(q: SavedSummary) { Object.assign(range,{start:q.start,end:q.end}); accountId.value=q.accountId; preset.value='custom'; selected.value=q; original.value=terminal(q); upstreamFilter.value=''; filter.value=''; tab.value='summary' }
function updateResult(q: SavedSummary) {
 history.value = [q,...history.value.filter(v=>v.id!==q.id)].sort((a,b)=>b.id-a.id).slice(0,50)
 if (matches(q)) selected.value=q
 active.value=terminal(q)?null:q
}
async function loadLocal() {
 const version=++epoch;controller.abort();controller=new AbortController();loading.value=true;error.value=''
 try {
  const [s,h]=await Promise.all([billingRequest<ReconciliationState>('/state',{signal:controller.signal}),billingRequest<SavedSummary[]>('/queries',{signal:controller.signal})])
  if (version!==epoch||disposed)return
  state.value=s;timeout.value=s.settings.queryTimeout;history.value=h
  selected.value=h.find(matches)??null;active.value=h.find(q=>!terminal(q))??null;pollActive()
 }catch(e){if(version===epoch&&!controller.signal.aborted)error.value=(e as Error).message}
 finally{if(version===epoch)loading.value=false}
}
function pollActive() {
 clearTimeout(timer)
 if(!active.value||disposed)return
 const id=active.value.id,version=epoch
 timer=setTimeout(async()=>{
  try {
   const q=await billingRequest<SavedSummary>(`/queries/${id}`,{signal:controller.signal})
   if(version!==epoch||disposed)return
   updateResult(q)
   if(terminal(q)){const nextState=await billingRequest<ReconciliationState>('/state',{signal:controller.signal});if(version===epoch&&!disposed)state.value=nextState}
  }catch(e){if(version===epoch&&!controller.signal.aborted)error.value=(e as Error).message}
  finally{if(version===epoch)pollActive()}
 },2000)
}
async function query() {
 if(!valid.value||busy.value||saving.value||selectedExcluded.value||!currentAccount.value)return
 const version=epoch;submitting.value=true;error.value='';notice.value=''
 try {
  const {id}=await billingRequest<{id:number}>('/queries',{method:'POST',body:JSON.stringify({start:range.start,end:range.end,accountId:accountId.value}),signal:controller.signal})
  const q=await billingRequest<SavedSummary>(`/queries/${id}`,{signal:controller.signal})
  if(version!==epoch)return
  original.value=false;updateResult(q);tab.value='summary';pollActive()
 }catch(e){if(version===epoch)error.value=(e as Error).message}
 finally{if(version===epoch)submitting.value=false}
}
async function refreshRow(row: ChannelSummaryRow) {
 const base=selected.value
 if(!base||!terminal(base)||busy.value||saving.value||!row.accounts.length||isExcludedRow(row))return
 const version=epoch;submitting.value=true;error.value='';notice.value=''
 try {
  const {id}=await billingRequest<{id:number}>('/queries',{method:'POST',body:JSON.stringify({start:base.start,end:base.end,accountId:row.accounts[0]!.id,baseQueryId:base.id}),signal:controller.signal})
  const q=await billingRequest<SavedSummary>(`/queries/${id}`,{signal:controller.signal})
  if(version!==epoch)return
  original.value=false;updateResult(q);pollActive()
 }catch(e){if(version===epoch)error.value=(e as Error).message}
 finally{if(version===epoch)submitting.value=false}
}
async function setExcluded(account: ReconciliationAccount) {
 const workspaceId = currentAccount.value?.id
 if (!workspaceId || !state.value || saving.value || busy.value || account.excludedBy) return
 const version = epoch
 saving.value = true
 error.value = notice.value = ''
 try {
  const accounts = await billingRequest<ReconciliationAccount[]>('/exclusion', {
   method: 'PUT',
   body: JSON.stringify({workspaceId, accountId: account.id, excluded: !account.summaryExcluded}),
   signal: controller.signal,
  })
  if (version !== epoch || !state.value) return
  state.value.accounts = accounts
  original.value = false
  if (selectedExcluded.value) accountId.value = ''
  notice.value = account.name + ' · ' + (account.summaryExcluded
   ? tr('已恢复对账。缺少的数据可重新查询获取。','Restored. Run a new query to fetch missing results.')
   : tr('已排除对账，原始查询记录已保留。','Excluded from totals. Saved queries are preserved.'))
 } catch(e) {
  if (version === epoch) error.value = (e as Error).message
 } finally {
  if (version === epoch) saving.value = false
 }
}
async function saveTimeout() {
 if(!state.value||!Number.isInteger(timeout.value)||timeout.value<1||timeout.value>120)return
 const version=epoch;saving.value=true;error.value=''
 try{const result=await billingRequest<ReconciliationState['settings']>('/settings',{method:'PUT',body:JSON.stringify({...state.value.settings,enabled:false,queryTimeout:timeout.value}),signal:controller.signal});if(version===epoch&&state.value){state.value.settings=result;notice.value=tr('查询设置已保存','Query settings saved')}}
 catch(e){if(version===epoch)error.value=(e as Error).message}finally{if(version===epoch)saving.value=false}
}
async function discover() {
 if(saving.value||busy.value)return;const version=epoch;saving.value=true;error.value=''
 try{await billingRequest('/discover',{method:'POST',signal:controller.signal});if(version!==epoch)return;const result=await billingRequest<ReconciliationState>('/state',{signal:controller.signal});if(version===epoch){state.value=result;notice.value=tr('已更新账号列表，未查询账单','Account list updated; no bills queried')}}
 catch(e){if(version===epoch)error.value=(e as Error).message}finally{if(version===epoch)saving.value=false}
}
function openBinding(a:ReconciliationAccount){binding.value=a;siteId.value=a.siteId;keyId.value='';confirmed.value=false;keys.value=[];keyError.value='';void loadKeys()}
async function loadKeys(){
 const version=++keyEpoch,workspace=epoch;keys.value=[];keyId.value='';confirmed.value=false;keyError.value=''
 keyLoading.value=false;if(!siteId.value)return;keyLoading.value=true
 try{const result=await billingRequest<BillingKey[]>('/keys?siteId='+encodeURIComponent(siteId.value),{signal:controller.signal});if(version===keyEpoch&&workspace===epoch){keys.value=result;if(binding.value?.siteId===siteId.value)keyId.value=binding.value.keyId}}
 catch(e){if(version===keyEpoch&&workspace===epoch)keyError.value=(e as Error).message}finally{if(version===keyEpoch&&workspace===epoch)keyLoading.value=false}
}
async function saveBinding(){
 if(!binding.value||!confirmed.value||!keyId.value||busy.value)return
 const version=epoch;saving.value=true;keyError.value=''
 try{await billingRequest('/binding',{method:'PUT',body:JSON.stringify({accountId:binding.value.id,siteId:siteId.value,keyId:keyId.value,confirmed:true}),signal:controller.signal});if(version!==epoch)return;binding.value=null;const result=await billingRequest<ReconciliationState>('/state',{signal:controller.signal});if(version===epoch)state.value=result}
 catch(e){if(version===epoch)keyError.value=(e as Error).message}finally{if(version===epoch)saving.value=false}
}
function exportSaved(){
 if(!selected.value)return
 const cell=(v:unknown)=>'"'+String(v??'').replace(/^[=+@-]/,"'$&").replaceAll('"','""')+'"'
 const lines=[['账号/渠道','上游','Key','开始日期','结束日期','客户端实扣','上游消费','上游余额（账号共享）','余额更新时间','毛利','查询状态','说明'],...rows.value.map(r=>[r.accounts.map(a=>a.name).join(' / '),r.siteName,r.keyName,selected.value!.start,selected.value!.end,r.client?.amount,r.upstream?.amount,r.upstreamBalance?.amount,time(r.upstreamBalance?.updatedAt),r.profit,label(r.status),[r.note,r.error].filter(Boolean).join(' ')])]
 const url=URL.createObjectURL(new Blob(['\uFEFF'+lines.map(row=>row.map(cell).join(',')).join('\r\n')],{type:'text/csv;charset=utf-8'}))
 const a=document.createElement('a');a.href=url;a.download=`channel-summary-${selected.value.id}.csv`;a.click();setTimeout(()=>URL.revokeObjectURL(url),1000)
}
watch(upstreamOptions,options=>{if(upstreamFilter.value&&!options.some(v=>v.id===upstreamFilter.value))upstreamFilter.value=''})
watch(queryKey,()=>{ if(!selected.value||!matches(selected.value)){original.value=false;selected.value=history.value.find(matches)??null} })
watch(()=>currentAccount.value?.id,()=>{original.value=false;notice.value=''})
watch(()=>currentAccount.value?.id,()=>{clearTimeout(timer);binding.value=null;keyEpoch++;state.value=null;history.value=[];selected.value=null;active.value=null;submitting.value=false;saving.value=false;accountId.value='';upstreamFilter.value='';filter.value='';restoreSort();void loadLocal()})
onMounted(()=>{restoreSort();void loadLocal()})
onBeforeUnmount(()=>{disposed=true;epoch++;keyEpoch++;controller.abort();clearTimeout(timer)})
</script>

<template>
 <main class="reconciliation-page">
  <header class="page-heading"><div><p class="eyebrow">{{ tr('业务账目','BUSINESS ACCOUNTS') }}</p><h1>{{ tr('渠道对账','Channel reconciliation') }}</h1><p>{{ tr('按账号与上游 Key 查询汇总，保存每一次查询结果。','Query totals by account and upstream key, and save each result.') }}</p></div><span class="mode-badge"><ShieldCheck :size="15"/>{{ tr('只读 · 手动查询','Read only · On demand') }}</span></header>
  <nav class="tabs" :aria-label="tr('对账页面','Reconciliation views')"><button v-for="item in (['summary','history','settings'] as const)" :key="item" :class="{chosen:tab===item}" @click="tab=item">{{ item==='summary'?tr('渠道汇总','Channel totals'):item==='history'?tr('已保存查询','Saved queries'):tr('绑定与查询设置','Bindings & settings') }}</button></nav>
  <p v-if="error" class="banner error" role="alert">{{error}}</p><p v-if="notice" class="banner" role="status">{{notice}}</p>
  <div v-if="active" class="progress-bar" role="status"><LoaderCircle :size="16" class="spin"/><span>{{tr('正在读取汇总，返回后自动保存','Reading aggregates; results save automatically')}} · {{active.completed}} / {{active.total||'—'}}</span><button @click="display(active)">{{tr('查看进度','View progress')}}</button></div>
  <template v-if="tab==='summary'">
   <form class="query-panel" @submit.prevent="query">
    <div class="presets"><button v-for="p in (['today','yesterday','week','month'] as const)" :key="p" type="button" :class="{chosen:preset===p}" @click="pick(p)">{{({today:tr('今天','Today'),yesterday:tr('昨天','Yesterday'),week:tr('最近7天','Last 7 days'),month:tr('最近30天','Last 30 days')})[p]}}</button></div>
    <div class="query-fields"><label>{{tr('开始日期','Start date')}}<input v-model="range.start" type="date" :max="shanghaiDay()" required @input="preset='custom'"></label><span class="range-to">—</span><label>{{tr('结束日期','End date')}}<input v-model="range.end" type="date" :max="shanghaiDay()" required @input="preset='custom'"></label><label class="account-select">{{tr('账号 / 渠道','Account / channel')}}<select v-model="accountId"><option value="">{{tr('全部参与对账的 API Key 账号','All included API key accounts')}}</option><option v-if="selectedExcluded" disabled :value="accountId">#{{accountId}} · {{tr('已排除','Excluded')}}</option><option v-for="a in eligible" :key="a.id" :value="a.id">{{a.name}}</option></select></label><button type="submit" class="primary" :disabled="busy||saving||loading||!valid||selectedExcluded"><LoaderCircle v-if="busy" :size="16" class="spin"/><Search v-else :size="16"/>{{tr('查询并保存','Query & save')}}</button></div>
    <p class="hint">{{tr('北京时间，最多31天。修改日期或打开页面不会请求上游；只有点击查询才读取汇总。','Beijing time, up to 31 days. Opening this page or changing dates does not query upstreams.')}}</p><p v-if="!valid" class="error-text">{{tr('请选择不超过31天的有效日期范围','Choose a valid range of up to 31 days')}}</p>
    <div v-if="excludedCount || omitted" class="scope-info">
     <span v-if="excludedCount">{{tr('已排除','Excluded')}} {{excludedCount}} {{tr('个启用账号','active accounts')}}</span>
     <button type="button" class="inline-action" @click="tab='settings'">{{tr('管理对账范围','Manage scope')}}</button>
    </div>
   </form>
   <div v-if="selected" class="result-meta"><span><Clock3 :size="14"/>{{tr('账单日期','Billing dates')}} {{selected.start}} — {{selected.end}} · {{tr('读取时间','Read at')}} {{time(selected.requestedAt)}} · #{{selected.id}} · {{omitted&&!original?tr('按当前范围汇总','Current scope'):label(selected.status)}}</span><button :disabled="!rows.length" @click="exportSaved"><ArrowDownToLine :size="14"/>{{upstreamFilter||filter||(omitted&&!original)?tr('导出筛选结果','Export filtered rows'):tr('导出已保存汇总','Export saved totals')}}</button></div>
   <div v-if="omitted" class="scope-info scope-note">
    <span v-if="original">{{tr('正在查看原始记录，含当前已排除的渠道。','Original snapshot includes currently excluded channels.')}}</span>
    <span v-else>{{tr('已从合计和导出中排除','Excluded from totals and export')}} {{omitted}} {{tr('行，已保存查询仍保留原始数据。','rows. Original snapshots are preserved.')}}</span>
    <button type="button" class="inline-action" @click="original=!original">{{original?tr('按当前范围汇总','Use current scope'):tr('查看原始结果','View original')}}</button>
   </div>
   <p v-if="selected?.result.baseQueryId" class="hint refresh-note">{{tr('本次为单独刷新，其他行保留原查询结果；各行下方显示实际读取时间。','This refresh updates one channel; other rows retain their saved values. Read times appear on each row.')}}</p>
   <p v-if="upstreamFilter||filter" class="hint refresh-note">{{tr('顶部金额为当前筛选结果的合计；筛选和排序不会查询上游。','Totals reflect the current filter. Filtering and sorting do not query upstreams.')}}</p>
   <div class="metrics"><article><span>{{tr('客户端实扣','Client charged')}}</span><strong>{{format(totals?.revenue)}}</strong><small>{{tr('所选渠道用户实际余额扣费','Actual customer balance charges')}}</small></article><article><span>{{tr('上游消费','Upstream charged')}}</span><strong>{{format(totals?.cost)}}</strong><small>{{tr('对应 API Key 的汇总金额','Aggregate for the corresponding API keys')}}</small></article><article><span>{{tr('毛利','Gross profit')}}</span><strong :class="{negative:totals?.profit!=null&&Number(totals.profit)<0}">{{format(totals?.profit)}}</strong><small>{{tr('客户端实扣 − 上游消费','Client charged − upstream charged')}}</small></article><article><span>{{tr('毛利率','Gross margin')}}</span><strong>{{format(totals?.margin,2)}}<small v-if="totals?.margin!=null">%</small></strong><small>{{totals?.complete??0}} / {{totals?.rows??0}} {{tr('渠道汇总完整','complete channels')}}</small></article></div>
   <p v-if="visibleError" class="banner error">{{visibleError}}</p>
   <section class="panel"><div class="panel-heading"><h2>{{tr('账号 / 渠道','Accounts / channels')}} <small class="hint">{{rows.length}} / {{allRows.length}}</small></h2><div class="table-filters"><select v-model="upstreamFilter" :aria-label="tr('筛选上游','Filter upstream')"><option value="">{{tr('全部上游','All upstreams')}}</option><option v-for="site in upstreamOptions" :key="site.id" :value="site.id">{{site.name}}</option></select><input v-model="filter" :placeholder="tr('筛选当前结果','Filter these results')" :aria-label="tr('筛选当前结果','Filter these results')"></div></div>
    <div v-if="!selected" class="empty"><Search :size="30"/><h3>{{tr('选择日期，查询两边汇总','Select dates to query both sides')}}</h3><p>{{tr('已有查询可在“已保存查询”中查看，不会再次访问上游。','View previous results in Saved queries without accessing upstreams.')}}</p></div>
    <div v-else-if="!allRows.length && omitted" class="empty"><p>{{tr('这份记录中的渠道均已排除。','All channels in this snapshot are excluded.')}}</p></div>
    <div v-else-if="!selected.result.rows.length" class="empty"><p>{{selected.error|| (terminal(selected)?tr('没有符合条件的账号/渠道','No matching channels'):tr('正在准备账号与 Key 绑定','Preparing accounts and key bindings'))}}</p></div>
    <div v-else class="table-scroll"><table class="channel-summary-table"><thead><tr><th v-for="column in sortColumns" :key="column.key" :aria-sort="sortKey===column.key?(sortDirection==='asc'?'ascending':'descending'):'none'"><button type="button" class="sort-button" @click="changeSort(column.key)">{{column.label}}<component :is="sortKey===column.key?(sortDirection==='asc'?ArrowUp:ArrowDown):ArrowUpDown" :size="12" aria-hidden="true"/></button></th><th>{{tr('状态 / 说明','Status / notes')}}</th><th>{{tr('操作','Actions')}}</th></tr></thead><tbody><tr v-for="row in rows" :key="row.id" :data-account-id="row.id"><td><div v-for="a in row.accounts" :key="a.id" class="account-name"><strong>{{a.name}}</strong><small>{{a.groups||'—'}} · #{{a.id}}</small></div></td><td><strong>{{row.siteName||'—'}}</strong><small>{{row.keyName||tr('未绑定','Unbound')}}<span v-if="row.keyId"> · #{{row.keyId}}</span></small></td><td class="number">{{format(row.client?.requests,0)}}</td><td class="number">{{format(row.client?.amount)}}<small :title="tr('本次接口读取时间，并非账单日期','Time the API was read, not the billing date')">{{tr('读取','Read')}} {{time(row.client?.fetchedAt)}}</small></td><td class="number">{{format(row.upstream?.amount)}}<small :title="tr('本次接口读取时间，并非账单日期','Time the API was read, not the billing date')">{{tr('读取','Read')}} {{time(row.upstream?.fetchedAt)}}</small></td><td class="number" :title="tr('上游管理最近保存的账号总余额；同一上游共享，不是API Key剩余额度或账单日余额，不参与利润计算。','The account balance last saved by Upstream management. Shared by channels on this upstream, not the key limit or balance on the billing date. Excluded from profit.')"><span :class="{negative:row.upstreamBalance?.amount!=null&&Number(row.upstreamBalance.amount)<0}">{{format(row.upstreamBalance?.amount)}}</span><small>{{tr('更新','Updated')}} {{time(row.upstreamBalance?.updatedAt)}}</small><small v-if="row.upstreamBalance?.stale" class="error-text">{{tr('上次记录 · 上游当前读取异常','Last saved · upstream currently unavailable')}}</small></td><td class="number" :class="{negative:row.profit!=null&&Number(row.profit)<0}">{{format(row.profit)}}</td><td class="number">{{format(row.margin,2)}}<span v-if="row.margin!=null">%</span></td><td class="number"><small>{{time(summaryReadTime(row))}}</small></td><td class="notes"><span class="state-tag" :class="row.status">{{label(row.status)}}</span><small v-if="row.error" class="error-text">{{row.error}}</small><small v-if="row.note">{{row.note}}</small></td><td class="row-actions"><span v-if="isExcludedRow(row)" class="state-tag partial">{{tr('已排除对账','Excluded')}}</span><button v-else type="button" :disabled="busy||saving||!selected||!terminal(selected)||!row.accounts.length" :aria-label="tr('单独刷新','Refresh channel')+' '+row.accounts.map(a=>a.name).join(' / ')" :title="busy?tr('等待当前查询结束后可单独刷新','Available after the current query finishes'):tr('仅刷新这一行，沿用当前结果的账单日期','Refresh this row using its saved billing dates')" @click="refreshRow(row)"><RefreshCw :size="13" :class="{spin:active?.result.refreshAccountId&&row.accounts.some(a=>a.id===active?.result.refreshAccountId)}"/>{{tr('单独刷新','Refresh')}}</button></td></tr></tbody></table></div>
   </section>
   <p class="footnote">{{tr('金额按两端账单口径比较，未换算人民币，也不重复乘账号倍率。缺失或失败金额显示 —，不当作0计算利润。New API消费统计不含单列退款。上游余额取上游管理最近保存的账号余额，同站点共享，与账单日期无关。','Amounts follow each bill’s units, without RMB conversion or reapplying account multipliers. Missing values are not zero. New API consumption totals exclude separate refunds. Upstream balance is the latest saved account balance, shared across channels at that site and independent of billing dates.')}}</p>
  </template>
  <section v-else-if="tab==='history'" class="panel"><div class="panel-heading"><h2>{{tr('最近50次查询','Last 50 queries')}}</h2><span class="hint">{{tr('只读取本地已保存结果','Only reads locally saved results')}}</span></div><div v-if="!history.length" class="empty"><Clock3 :size="30"/><p>{{tr('还没有已保存查询','No saved queries yet')}}</p></div><div v-else class="table-scroll"><table><thead><tr><th>{{tr('查询时间','Requested at')}}</th><th>{{tr('日期范围','Date range')}}</th><th>{{tr('状态','Status')}}</th><th>{{tr('客户端实扣','Client charged')}}</th><th>{{tr('上游消费','Upstream charged')}}</th><th>{{tr('毛利','Gross profit')}}</th><th></th></tr></thead><tbody><tr v-for="q in history" :key="q.id"><td>#{{q.id}}<small>{{time(q.requestedAt)}}</small></td><td>{{q.start}} — {{q.end}}<small>{{q.accountId?`#${q.accountId}`:tr('全部参与对账账号','All included accounts')}}</small><small v-if="q.result.refreshAccountId">{{tr('单独刷新账号','Refreshed account')}} #{{q.result.refreshAccountId}}</small></td><td>{{label(q.status)}}<small>{{q.completed}} / {{q.total}}</small></td><td class="number">{{format(q.result.totals.revenue)}}</td><td class="number">{{format(q.result.totals.cost)}}</td><td class="number">{{format(q.result.totals.profit)}}</td><td><button @click="display(q)">{{tr('查看','View')}}</button></td></tr></tbody></table></div></section>
  <template v-else>
   <section class="panel settings-panel"><div class="panel-heading"><h2>{{tr('查询设置','Query settings')}}</h2></div><form @submit.prevent="saveTimeout"><label>{{tr('单次接口查询超时（秒）','Per-request timeout (seconds)')}}<input v-model.number="timeout" type="number" min="1" max="120" required></label><button class="primary" :disabled="saving||busy">{{tr('保存设置','Save settings')}}</button></form><p class="hint">{{tr('汇总查询按渠道顺序执行。同一工作区重复点击会复用正在进行的查询；New API统计按小时串行查询，超时自动缩小范围；其他接口失败不自动重试。后台明细同步和定时账单查询均已停用。','Queries run sequentially. Repeated clicks reuse the active query. New API totals are queried hourly and split into smaller windows on timeout; other failures are not retried automatically. Log sync and scheduled billing queries are disabled.')}}</p></section>
   <section class="panel">
    <div class="panel-heading">
     <div>
      <h2>{{tr('账号与上游 Key 绑定','Account and upstream key bindings')}}</h2>
      <p class="hint">{{tr('排除后跳过该渠道的两端账单查询和汇总，不影响调度或绑定。共用同一上游 Key 的账号会一起排除。','Excluded channels are skipped on both sides. Scheduling and bindings are unchanged. Accounts sharing the same upstream key are excluded together.')}}</p>
      <p class="hint">{{tr('启用调度的账号中','Schedulable accounts')}} · {{tr('参与对账','Included')}} {{eligible.length}} · {{tr('已排除','Excluded')}} {{excludedCount}}</p>
     </div>
     <button :disabled="saving||busy" @click="discover"><Link2 :size="14"/>{{tr('更新账号列表','Refresh account list')}}</button>
    </div>
    <div class="table-scroll"><table class="bindings">
     <thead><tr>
      <th>{{tr('账号','Account')}}</th><th>{{tr('所属分组','Groups')}}</th><th>{{tr('上游','Upstream')}}</th><th>Key</th>
      <th>{{tr('状态','Status')}}</th><th>{{tr('渠道对账','Reconciliation')}}</th><th>{{tr('操作','Actions')}}</th>
     </tr></thead>
     <tbody><tr v-for="a in state?.accounts||[]" :key="a.id" :data-account-id="a.id" :class="{excluded:excluded.has(a.id)}">
      <td>{{a.name}}<small>#{{a.id}}</small></td>
      <td>{{a.groups||'—'}}</td>
      <td>{{state?.sites.find(s=>s.id===a.siteId)?.name||'—'}}</td>
      <td>{{a.keyName||'—'}}</td>
      <td>{{a.eligible?tr('启用调度','Schedulable'):tr('已停用','Disabled')}}<small>{{a.bindingState==='bound'?tr('已绑定','Bound'):tr('待绑定','Unbound')}}</small></td>
      <td class="scope-cell">
       <template v-if="a.excludedBy">
        <span class="state-tag partial">{{tr('共用 Key 已排除','Shared key excluded')}}</span>
        <small>{{tr('随账号','Linked to')}} #{{a.excludedBy}}</small>
       </template>
       <button v-else type="button" role="switch" :aria-checked="!a.summaryExcluded"
        :aria-label="tr('参与对账','Include in reconciliation')+' '+a.name+' #'+a.id"
        class="scope-switch" :disabled="busy||saving||loading||!currentAccount"
        :title="a.summaryExcluded?tr('恢复对账','Restore'):tr('排除对账','Exclude')" @click="setExcluded(a)">
        <span class="track" aria-hidden="true"></span>{{a.summaryExcluded?tr('已排除','Excluded'):tr('参与对账','Included')}}
       </button>
      </td>
      <td><button :disabled="!a.eligible||busy||saving" @click="openBinding(a)">{{tr('设置绑定','Set binding')}}</button></td>
     </tr></tbody>
    </table></div>
   </section>
  </template>
  <div v-if="binding" class="dialog-backdrop" @click.self="!saving&&(binding=null)"><section class="dialog-panel" role="dialog" aria-modal="true" aria-labelledby="binding-title"><header><h2 id="binding-title">{{tr('绑定上游 Key','Bind upstream key')}} · {{binding.name}}</h2><button :aria-label="tr('关闭','Close')" :disabled="saving" @click="binding=null"><X :size="18"/></button></header><form @submit.prevent="saveBinding"><p v-if="keyError" class="error-text" role="alert">{{keyError}}</p><label>{{tr('上游站点','Upstream site')}}<select v-model="siteId" required :disabled="saving" @change="loadKeys"><option value="">{{tr('请选择','Select')}}</option><option v-for="s in state?.sites||[]" :key="s.id" :value="s.id">{{s.name}}</option></select></label><label>{{tr('上游 Key','Upstream key')}}<select v-model="keyId" required :disabled="keyLoading||saving"><option value="">{{keyLoading?tr('读取中','Loading'):tr('请选择','Select')}}</option><option v-for="k in keys" :key="k.id" :value="k.id">{{k.name}} · #{{k.id}}</option></select></label><label class="check"><input v-model="confirmed" type="checkbox" :disabled="saving">{{tr('我已确认该账号调用的 Key 与所选 Key 相同','I confirmed that this account uses the selected key')}}</label><button class="primary" :disabled="!confirmed||!keyId||keyLoading||saving||busy">{{tr('保存绑定','Save binding')}}</button></form></section></div>
 </main>
</template>

<style scoped>
.reconciliation-page{padding:26px;max-width:1600px;margin:auto;color:hsl(var(--foreground))}.page-heading{display:flex;align-items:center;justify-content:space-between;gap:20px;margin-bottom:24px}.eyebrow{font-size:11px;color:hsl(var(--muted-foreground));margin-bottom:7px}h1{font-size:26px;font-weight:650;letter-spacing:-.5px}.page-heading p:not(.eyebrow){font-size:13px;color:hsl(var(--muted-foreground));margin-top:8px}.mode-badge{display:inline-flex;gap:7px;align-items:center;border:1px solid #0d948830;background:#0d948808;color:#0f766e;border-radius:20px;padding:8px 12px;font-size:12px;white-space:nowrap}.tabs{display:flex;gap:5px;border-bottom:1px solid hsl(var(--border));margin-bottom:20px}.tabs button{border:0;border-radius:0;padding:12px 18px;color:hsl(var(--muted-foreground));border-bottom:2px solid transparent}.tabs button.chosen{color:#0f766e;border-bottom-color:#0d9488;background:transparent}button{display:inline-flex;align-items:center;justify-content:center;gap:7px;padding:8px 12px;border:1px solid hsl(var(--border));border-radius:8px;background:hsl(var(--background));font-size:12px;cursor:pointer;transition:background .15s}button:hover{background:hsl(var(--muted))}button:disabled{opacity:.5;cursor:not-allowed}button.primary{background:#0f766e;border-color:#0f766e;color:#fff;min-height:38px}button:focus-visible,input:focus-visible,select:focus-visible{outline:2px solid #0d9488;outline-offset:2px}input,select{border:1px solid hsl(var(--border));background:hsl(var(--background));border-radius:7px;padding:9px 10px;min-width:0;font-size:12px;color:inherit}label{display:flex;flex-direction:column;gap:6px;font-size:12px}.query-panel{background:hsl(var(--card));border:1px solid hsl(var(--border));border-radius:12px;padding:18px;margin-bottom:18px}.presets{display:flex;gap:5px;margin-bottom:15px}.presets button{border-color:transparent;color:hsl(var(--muted-foreground))}.presets button.chosen{background:#0d94880d;color:#0f766e;border-color:#0d948830}.query-fields{display:flex;align-items:flex-end;gap:12px;flex-wrap:wrap}.account-select{flex:1;min-width:200px}.range-to{align-self:center;padding-top:17px;color:hsl(var(--muted-foreground))}.hint,.footnote{font-size:12px;color:hsl(var(--muted-foreground));line-height:1.65}.query-panel>.hint{margin-top:12px}.metrics{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:14px;margin-bottom:20px}.metrics article{padding:18px;border:1px solid hsl(var(--border));border-radius:10px;background:hsl(var(--card));min-width:0}.metrics article>span{display:block;font-size:12px;color:hsl(var(--muted-foreground))}.metrics strong{display:block;font-size:27px;font-weight:620;letter-spacing:-.5px;font-variant-numeric:tabular-nums;overflow-wrap:anywhere;margin:12px 0 8px}.metrics article>small{display:block;font-size:11px;line-height:1.5;color:hsl(var(--muted-foreground))}.metrics strong small{font-size:16px;margin-left:3px}.panel{border:1px solid hsl(var(--border));border-radius:12px;background:hsl(var(--card));overflow:hidden;margin-bottom:18px}.panel-heading{display:flex;gap:15px;align-items:center;justify-content:space-between;padding:17px 18px;border-bottom:1px solid hsl(var(--border))}.panel-heading h2{font-size:15px;font-weight:600}.panel-heading .hint{margin-top:5px}.panel-heading input{max-width:220px}.table-scroll{overflow-x:auto}table{width:100%;border-collapse:collapse;text-align:left;font-size:12px}th{font-weight:500;color:hsl(var(--muted-foreground));background:hsl(var(--muted)/.35);white-space:nowrap;padding:12px 16px}td{padding:15px 16px;vertical-align:top;min-width:90px}tbody tr:not(:last-child){border-bottom:1px solid hsl(var(--border)/.5)}td strong{font-weight:550}td small{display:block;font-size:10px;line-height:1.6;margin-top:5px;color:hsl(var(--muted-foreground))}.account-name{min-width:160px;max-width:260px;overflow-wrap:anywhere}.account-name+.account-name{margin-top:8px}.table-filters{display:flex;align-items:center;gap:10px;flex-wrap:wrap}.table-filters select{min-width:150px;max-width:240px}.sort-button{border:0;padding:0;border-radius:3px;font:inherit;white-space:nowrap;color:inherit}.sort-button:hover{background:transparent;color:#0f766e}.row-actions{white-space:nowrap;position:sticky;right:0;z-index:1;background:hsl(var(--card));box-shadow:-1px 0 0 hsl(var(--border))}.channel-summary-table thead th:last-child{position:sticky;right:0;z-index:2;background:hsl(var(--card));box-shadow:-1px 0 0 hsl(var(--border))}.refresh-note{margin:-6px 0 16px}.number{font-variant-numeric:tabular-nums;white-space:nowrap}.negative,.error-text{color:#be4555!important}.notes{min-width:180px;max-width:320px;overflow-wrap:anywhere}.state-tag{font-size:10px;border-radius:5px;background:hsl(var(--muted));padding:4px 6px;display:inline-block}.state-tag.success{color:#0f766e;background:#0d948811}.state-tag.partial{color:#b45309;background:#d9770611}.empty{min-height:220px;display:flex;flex-direction:column;gap:12px;align-items:center;justify-content:center;padding:24px;text-align:center;color:hsl(var(--muted-foreground));font-size:13px}.empty h3{color:hsl(var(--foreground));font-weight:550;font-size:16px}.result-meta,.progress-bar{display:flex;gap:12px;align-items:center;justify-content:space-between;margin:16px 0;font-size:12px;color:hsl(var(--muted-foreground));flex-wrap:wrap}.result-meta>span{display:flex;gap:6px;align-items:center}.progress-bar{background:#0d948808;border:1px solid #0d948830;border-radius:8px;padding:10px 14px}.progress-bar>span{flex:1}.banner{padding:12px 15px;border:1px solid #0d948830;background:#0d948808;color:#0f766e;border-radius:8px;font-size:12px;margin:14px 0;overflow-wrap:anywhere}.banner.error{border-color:#e3697930;background:#e3697910;color:#be4555}.settings-panel form{display:flex;align-items:flex-end;gap:15px;padding:18px}.settings-panel>.hint{padding:0 18px 18px}.settings-panel input{width:160px}.footnote{padding:0 3px}.dialog-backdrop{position:fixed;inset:0;z-index:80;background:#0006;display:flex;align-items:center;justify-content:center;padding:16px}.dialog-panel{background:hsl(var(--card));border:1px solid hsl(var(--border));border-radius:12px;width:min(550px,100%);max-height:90vh;overflow:auto}.dialog-panel header{display:flex;justify-content:space-between;align-items:center;padding:18px;border-bottom:1px solid hsl(var(--border))}.dialog-panel h2{font-size:16px}.dialog-panel form{display:flex;flex-direction:column;gap:18px;padding:20px}.check{flex-direction:row;align-items:center}.check input{accent-color:#0d9488}.spin{animation:spin 1s linear infinite}@keyframes spin{to{transform:rotate(360deg)}}@media(prefers-reduced-motion:reduce){.spin{animation:none}}@media(max-width:900px){.metrics{grid-template-columns:repeat(2,minmax(0,1fr))}.page-heading{align-items:flex-start}.query-fields{gap:9px}}@media(max-width:540px){.reconciliation-page{padding:16px 12px}.page-heading{flex-direction:column;gap:12px}.tabs{overflow-x:auto}.tabs button{white-space:nowrap;padding:11px 10px}.query-panel{padding:13px}.table-filters{width:100%}.table-filters select{width:100%;max-width:100%}.query-fields label{width:calc(50% - 12px)}.query-fields .account-select{width:100%;min-width:100%}.query-fields button{width:100%}.range-to{display:none}.presets{gap:0}.presets button{padding:8px}.metrics{gap:8px}.metrics article{padding:13px}.metrics strong{font-size:22px}.panel-heading{align-items:flex-start;flex-wrap:wrap}.panel-heading input{max-width:100%;width:100%}.result-meta>span{flex-wrap:wrap}.settings-panel form{flex-wrap:wrap}}
.scope-info{display:flex;align-items:center;flex-wrap:wrap;gap:10px;margin-top:10px;font-size:12px;color:hsl(var(--muted-foreground))}
.scope-note{margin:0 0 16px}
.inline-action{padding:2px 0;color:#0f766e;border:none;background:none;text-decoration:underline;text-underline-offset:3px}
.bindings tr.excluded{background:hsl(var(--muted)/.35)}
.bindings td:last-child,.scope-cell{white-space:nowrap;width:1%}
.scope-switch{border:0;background:transparent;padding:6px 2px;gap:8px;white-space:nowrap;color:hsl(var(--muted-foreground))}
.scope-switch[aria-checked=true]{color:#0d9488}
.track{display:inline-flex;align-items:center;width:30px;height:17px;background:hsl(var(--muted-foreground)/.55);border-radius:20px;padding:3px}
.track:before{content:"";border-radius:50%;background:white;width:11px;height:11px}
.scope-switch[aria-checked=true] .track{background:#0f766e;justify-content:flex-end}
</style>
