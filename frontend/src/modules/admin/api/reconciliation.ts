import { getAccessToken, handleAuthExpired } from '@/modules/auth/api/auth'

export interface ReconciliationSettings {
  enabled: boolean
  accountScope: 'schedulable_api_keys'
  dailyTime: string
  historyDays: number
  syncMinutes: number
  lookbackHours: number
  retentionDays: number
  concurrency: number
  batchSize: number
  queryTimeout: number
  roundSeconds: number
  maxPages: number
  tolerance: string
}
export interface ReconciliationAccount {
  id: string
  name: string
  endpoint: string
  eligible: boolean
  summaryExcluded: boolean
  excludedBy?: string
  groups: string
  multiplier: string
  siteId: string
  keyId: string
  keyName: string
  bindingState: string
  note: string
}
export interface BillingSite {
  balance?: string | null
  balanceUpdatedAt?: string | null
  balanceStale?: boolean
  id: string
  name: string
  url: string
  platform: string
  status: string
}
export interface BillingKey {
  id: string
  name: string
  group: string
}
export type ReportRow = Record<string, string | number | null>
export interface ReconciliationState {
  settings: ReconciliationSettings
  accounts: ReconciliationAccount[]
  sites: BillingSite[]
  runtime: { lastRun?: string; nextRun?: string; lastError?: string; requested?: boolean }
  progress: Array<{
    sourceId: string
    side: string
    accountId: string
    siteId: string
    keyName: string
    day: string
    nextPage: number
    complete: boolean
    completedUntil?: string
    rowsRead: number
    error: string
    lastAttempt?: string
  }>
  runs: Array<{
    id: number
    startedAt: string
    finishedAt?: string
    pages: number
    rowsRead: number
    status: string
    error: string
  }>
  dailyReports: Array<{ day: string; updatedAt: string; report: BillingReport }>
}
export interface BillingReport {
  summary: {
    requests: number
    revenue: string | null
    cost: string | null
    profit: string | null
    margin: string | null
    matched: number
    different: number
    unmatched: number
    incomplete: number
  }
  coverage: {
    tasks: number
    completed: number
    errors: number
    unboundAccounts: number
    accounts: number
    lastSync: string | null
  }
  trend: Array<{
    day: string
    revenue: string | null
    cost: string | null
    profit: string | null
    requests: number
  }>
  items: ReportRow[]
  total: number
  page: number
  pageSize: number
  start: string
  end: string
}
const base = (import.meta.env.VITE_API_BASE_URL ?? '/api').replace(/\/$/, '') + '/reconciliation'
export async function billingRequest<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await fetch(base + path, {
    ...options,
    headers: {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${getAccessToken() ?? ''}`,
      ...options.headers,
    },
  })
  if (response.status === 401) {
    handleAuthExpired()
    throw new Error('登录已过期')
  }
  const payload = await response.json()
  if (!response.ok) throw new Error(payload.message ?? '对账请求失败')
  return payload as T
}
export async function exportBilling(query: URLSearchParams) {
  const response = await fetch(base + '/export?' + query, {
    headers: { Authorization: `Bearer ${getAccessToken() ?? ''}` },
  })
  if (response.status === 401) {
    handleAuthExpired()
    throw new Error('登录已过期')
  }
  if (!response.ok) {
    const data = await response.json()
    throw new Error(data.message ?? '导出失败')
  }
  const url = URL.createObjectURL(await response.blob())
  const anchor = document.createElement('a')
  anchor.href = url
  anchor.download = `reconciliation-${query.get('start')}-${query.get('end')}.csv`
  anchor.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}


export interface AggregateAmount { amount: string | null; requests: number | null; accountCost: string | null; fetchedAt: string; basis: string }
export interface ChannelSummaryRow {
 upstreamBalance?: { amount: string | null; updatedAt: string | null; stale: boolean }
 id: string; accounts: Array<{id: string; name: string; groups: string; multiplier: string}>
 siteId: string; siteName: string; platform: string; keyId: string; keyName: string
 client: AggregateAmount | null; upstream: AggregateAmount | null
 profit: string | null; margin: string | null; status: string; error: string; note: string
}
export interface SavedSummary {
 id: number; start: string; end: string; accountId: string; status: string
 requestedAt: string; startedAt: string | null; finishedAt: string | null; completed: number; total: number; error: string
 result: { baseQueryId?: number; refreshAccountId?: string; rows: ChannelSummaryRow[]; totals: {revenue: string | null; cost: string | null; profit: string | null; margin: string | null; complete: number; rows: number; estimate: boolean} }
}
