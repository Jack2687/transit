import type { BillingSite, ChannelSummaryRow, ReconciliationAccount, SavedSummary } from '../api/reconciliation'

export function excludedAccountIds(accounts: ReconciliationAccount[]): Set<string> {
 return new Set(accounts.filter(a => a.summaryExcluded || a.excludedBy).map(a => a.id))
}

export function includedSummaryRows(rows: ChannelSummaryRow[], excluded: Set<string>): ChannelSummaryRow[] {
 return rows.filter(row => !row.accounts.some(a => excluded.has(a.id)))
}

export type SummarySortKey = 'account' | 'upstream' | 'requests' | 'revenue' | 'cost' | 'balance' | 'profit' | 'margin' | 'readTime'
export type SummarySortDirection = 'asc' | 'desc'
const unit = 10n ** 12n
export function summaryDecimal(value: unknown): bigint | null {
 if (typeof value !== 'string' && typeof value !== 'number') return null
 const match = /^(-?)(\d+)(?:\.(\d{0,12}))?$/.exec(String(value))
 if (!match) return null
 const n = BigInt(match[2]!) * unit + BigInt((match[3] ?? '').padEnd(12,'0'))
 return match[1] ? -n : n
}
function decimalText(n: bigint, precision = 12): string {
 const base=10n**BigInt(precision),a=n<0n?-n:n
 return `${n<0n?'-':''}${a/base}.${(a%base).toString().padStart(precision,'0')}`
}
export function summaryReadTime(row: ChannelSummaryRow): string | null {
 const values=[row.client?.fetchedAt,row.upstream?.fetchedAt].filter((v):v is string=>!!v&&Number.isFinite(Date.parse(v)))
 return values.sort((a,b)=>Date.parse(b)-Date.parse(a))[0]??null
}
function sortValue(row:ChannelSummaryRow,key:SummarySortKey): string|number|bigint|null {
 switch(key){
  case 'account':return row.accounts.map(a=>a.name).join(' / ')||null
  case 'upstream':return row.siteName||null
  case 'requests':return row.client?.requests??null
  case 'revenue':return summaryDecimal(row.client?.amount)
  case 'cost':return summaryDecimal(row.upstream?.amount)
  case 'balance':return summaryDecimal(row.upstreamBalance?.amount)
  case 'profit':return summaryDecimal(row.profit)
  case 'margin':return summaryDecimal(row.margin)
  case 'readTime':{const value=summaryReadTime(row);return value?Date.parse(value):null}
 }
}
export function filterSummaryRows(rows: ChannelSummaryRow[], upstream: string, search: string): ChannelSummaryRow[] {
 const query=search.trim().toLocaleLowerCase()
 return rows.filter(row=>(!upstream || (upstream==='__unbound__'?!row.siteId:row.siteId===upstream)) && (!query || `${row.accounts.map(a=>a.name).join(' ')} ${row.siteName} ${row.keyName}`.toLocaleLowerCase().includes(query)))
}
export function sortSummaryRows(rows: ChannelSummaryRow[], key: SummarySortKey, direction: SummarySortDirection, locale='zh-CN'): ChannelSummaryRow[] {
 const collator=new Intl.Collator(locale,{numeric:true,sensitivity:'base'})
 return rows.map((row,index)=>({row,index})).sort((a,b)=>{
  const x=sortValue(a.row,key),y=sortValue(b.row,key)
  if(x==null&&y==null)return a.index-b.index
  if(x==null)return 1
  if(y==null)return -1
  const compare=typeof x==='string'&&typeof y==='string'?collator.compare(x,y):x<y?-1:x>y?1:0
  return (direction==='desc'?-compare:compare)||a.index-b.index
 }).map(item=>item.row)
}
export function summaryVisibleTotals(rows: ChannelSummaryRow[]): SavedSummary['result']['totals'] {
 const result:SavedSummary['result']['totals']={revenue:null,cost:null,profit:null,margin:null,complete:0,rows:rows.length,estimate:false}
 if(!rows.length)return result
 let revenue=0n,cost=0n,hasRevenue=true,hasCost=true
 for(const row of rows){
  const a=summaryDecimal(row.client?.amount),b=summaryDecimal(row.upstream?.amount)
  if(a==null)hasRevenue=false;else revenue+=a
  if(b==null||row.status!=='success')hasCost=false;else cost+=b
  if(row.status==='success')result.complete++
  if(row.upstream?.basis==='consumption_excludes_refunds')result.estimate=true
 }
 if(hasRevenue)result.revenue=decimalText(revenue)
 if(hasCost)result.cost=decimalText(cost)
 if(hasRevenue&&hasCost){
  const profit=revenue-cost;result.profit=decimalText(profit)
  if(revenue>0n){
   const n=profit*100n*1000000n,abs=n<0n?-n:n
   let rounded=abs/revenue;if((abs%revenue)*2n>=revenue)rounded++
   result.margin=decimalText(n<0n?-rounded:rounded,6)
  }
 }
 return result
}


export interface SummarySortPreference {key: SummarySortKey; direction: SummarySortDirection}
export function summarySortStorageKey(workspace: string): string {
 return `transithub.reconciliation.sort.v1.${encodeURIComponent(workspace)}`
}
export function parseSummarySort(raw: string | null): SummarySortPreference {
 const fallback:SummarySortPreference={key:'account',direction:'asc'}
 if(!raw)return fallback
 try{
  const value=JSON.parse(raw)
  if(value?.version!==1 || !['account','upstream','requests','revenue','cost','balance','profit','margin','readTime'].includes(value.key) || !['asc','desc'].includes(value.direction))return fallback
  return {key:value.key,direction:value.direction}
 }catch{return fallback}
}


export function attachCachedBalances(rows: ChannelSummaryRow[], sites: BillingSite[]): ChannelSummaryRow[] {
 const byID = new Map(sites.map(site => [site.id, site]))
 return rows.map(row => {
  const site = byID.get(row.siteId)
  return { ...row, upstreamBalance: { amount: site?.balance ?? null, updatedAt: site?.balanceUpdatedAt ?? null, stale: site?.balanceStale ?? false } }
 })
}
