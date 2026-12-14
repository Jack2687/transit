import assert from 'node:assert/strict'
import test from 'node:test'
import {readFile} from 'node:fs/promises'
import ts from 'typescript'
const source=await readFile(new URL('../src/modules/admin/utils/summaryTable.ts',import.meta.url),'utf8')
const {outputText}=ts.transpileModule(source,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext}})
const api=await import(`data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`)
test('excluding a failed channel restores visible profit without changing the saved snapshot',()=>{
 const accounts=[{id:'1'},{id:'2',summaryExcluded:true},{id:'3',excludedBy:'2'}]
 const saved=[row('1','8','3'),row('2','99',null,{status:'partial'}),row('3','12','1')]
 const excluded=api.excludedAccountIds(accounts)
 const visible=api.includedSummaryRows(saved,excluded)
 assert.deepEqual(visible.map(r=>r.id),['1'])
 assert.equal(api.summaryVisibleTotals(visible).profit,'5.000000000000')
 assert.equal(api.summaryVisibleTotals(saved).profit,null)
 assert.equal(api.includedSummaryRows(saved,new Set()).length,3)
 assert.equal(api.includedSummaryRows([{...saved[0],accounts:[{id:'1'},{id:'2'}]}],excluded).length,0)
 assert.equal(api.summaryVisibleTotals(api.includedSummaryRows(saved,new Set(['1','2','3']))).revenue,null)
})
const row=(id,amount,cost,options={})=>({id,accounts:[{id,name:`渠道${id}`,groups:'Pro',multiplier:'1'}],siteId:'a',siteName:'上游A',keyName:'Key',client:{amount,requests:Number(id),fetchedAt:'2026-12-10T10:00:00Z'},upstream:{amount:cost,fetchedAt:'2026-12-10T10:01:00Z',basis:'actual_cost'},profit:amount==null||cost==null?null:String(Number(amount)-Number(cost)),margin:'50',status:'success',...options})
test('numeric sorting is numeric and always places missing values last',()=>{
 const data=[row('1','2','1'),row('2','100','1'),row('3',null,null)]
 assert.deepEqual(api.sortSummaryRows(data,'revenue','desc').map(r=>r.id),['2','1','3'])
 assert.deepEqual(api.sortSummaryRows(data,'revenue','asc').map(r=>r.id),['1','2','3'])
 assert.deepEqual(data.map(r=>r.id),['1','2','3'])
})
test('negative, zero, same-value and precise amounts sort stably',()=>{
 const data=[row('1','0','0',{profit:'-1'}),row('2','0','0',{profit:'0'}),row('3','0','0',{profit:'-1'}),row('4','0','0',{profit:'0.000000000001'})]
 assert.deepEqual(api.sortSummaryRows(data,'profit','asc').map(r=>r.id),['1','3','2','4'])
 assert.deepEqual(api.sortSummaryRows(data,'profit','desc').map(r=>r.id),['4','2','1','3'])
})
test('names sort naturally and last-read is the later valid source timestamp',()=>{
 const data=[row('10','1','1'),row('2','1','1')]
 assert.deepEqual(api.sortSummaryRows(data,'account','asc').map(r=>r.id),['2','10'])
 assert.equal(api.summaryReadTime(data[0]),'2026-12-10T10:01:00Z')
 assert.equal(api.summaryReadTime({...data[0],client:null,upstream:null}),null)
})
test('upstream and text filtering compose without changing source snapshots',()=>{
 const data=[row('1','1','0.5'),row('2','2','1',{siteId:'b',siteName:'上游B'}),row('3','3','1',{siteId:'',siteName:''})]
 assert.deepEqual(api.filterSummaryRows(data,'b','渠道2').map(r=>r.id),['2'])
 assert.equal(api.filterSummaryRows(data,'a','渠道2').length,0)
 assert.deepEqual(api.filterSummaryRows(data,'__unbound__','').map(r=>r.id),['3'])
 assert.equal(data.length,3)
})
test('filtered totals use exact decimal arithmetic and recalculate margin',()=>{
 const data=[row('1','0.1','0.03'),row('2','0.2','0.07',{siteId:'b'})]
 let totals=api.summaryVisibleTotals(data)
 assert.equal(totals.revenue,'0.300000000000');assert.equal(totals.cost,'0.100000000000');assert.equal(totals.profit,'0.200000000000');assert.equal(totals.margin,'66.666667')
 totals=api.summaryVisibleTotals(api.filterSummaryRows(data,'b',''))
 assert.equal(totals.profit,'0.130000000000');assert.equal(totals.margin,'65.000000')
})
test('partial or missing costs never become zero and other sources can be filtered safely',()=>{
 const data=[row('1','1','0.5'),row('2','2',null,{siteId:'b',status:'partial'})]
 const totals=api.summaryVisibleTotals(data)
 assert.equal(totals.revenue,'3.000000000000');assert.equal(totals.cost,null);assert.equal(totals.profit,null);assert.equal(totals.complete,1)
 assert.equal(api.summaryVisibleTotals(api.filterSummaryRows(data,'a','')).profit,'0.500000000000')
 assert.equal(api.summaryVisibleTotals([]).profit,null)
})
test('zero revenue, loss and New API reporting basis remain explicit',()=>{
 let totals=api.summaryVisibleTotals([row('1','0','1')]);assert.equal(totals.profit,'-1.000000000000');assert.equal(totals.margin,null)
 totals=api.summaryVisibleTotals([row('1','1','2',{upstream:{amount:'2',basis:'consumption_excludes_refunds'}})])
 assert.equal(totals.margin,'-100.000000');assert.equal(totals.estimate,true)
 assert.equal(api.summaryDecimal('NaN'),null);assert.equal(api.summaryDecimal(null),null)
})

test('last chosen sort survives a storage round trip and is scoped by workspace',()=>{
 for(const key of ['account','upstream','requests','revenue','cost','balance','profit','margin','readTime'])for(const direction of ['asc','desc']){
  assert.deepEqual(api.parseSummarySort(JSON.stringify({version:1,key,direction})),{key,direction})
 }
 assert.notEqual(api.summarySortStorageKey('workspace-a'),api.summarySortStorageKey('workspace-b'))
 for(const value of [null,'{broken',JSON.stringify({version:2,key:'cost',direction:'asc'}),JSON.stringify({version:1,key:'unknown',direction:'desc'}),JSON.stringify({version:1,key:'cost',direction:'bad'})])assert.deepEqual(api.parseSummarySort(value),{key:'account',direction:'asc'})
})

test('cached balances are shared by site, never change saved rows or profit',()=>{
 const data=[row('1','10','2'),row('2','5','3'),row('3','1','1',{siteId:'b'})]
 const before=JSON.stringify(data),totals=api.summaryVisibleTotals(data)
 const sites=[{id:'a',balance:'12.34',balanceUpdatedAt:'2026-12-11T01:00:00Z',balanceStale:false},{id:'b',balance:'0',balanceUpdatedAt:'2026-12-11T02:00:00Z',balanceStale:true}]
 const view=api.attachCachedBalances(data,sites)
 assert.equal(view[0].upstreamBalance.amount,'12.34');assert.equal(view[1].upstreamBalance.amount,'12.34');assert.equal(view[2].upstreamBalance.amount,'0')
 assert.equal(view[2].upstreamBalance.stale,true);assert.equal(JSON.stringify(data),before);assert.deepEqual(api.summaryVisibleTotals(view),totals)
 assert.deepEqual(api.sortSummaryRows(view,'balance','desc').map(r=>r.id),['1','2','3'])
 assert.deepEqual(api.sortSummaryRows(view,'balance','asc').map(r=>r.id),['3','1','2'])
 assert.equal(api.attachCachedBalances(data,[])[0].upstreamBalance.amount,null)
})
