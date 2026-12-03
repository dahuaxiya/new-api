import './recharge-overview.css'
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { BillingHistoryDialog } from '@/features/wallet/components/dialogs/billing-history-dialog'
import {
  getPaymentMethodName,
  formatTimestamp,
  STATUS_CONFIG as statuses,
  getStatusConfig,
} from '@/features/wallet/lib/billing'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { RechargeOverview } from './recharge-overview'

type Order = {
  id: number
  user_id: number
  username: string
  trade_no: string
  create_time: number
  status: keyof typeof statuses
  money: number
  payment_provider: string
  payment_method: string
}
const initial = { user: '', trade: '', status: '' }
export type RechargeView = 'recharges' | 'recharge-stream'

/** Keeps the familiar account summary addressable alongside the chronological ledger. Navigation is owned by the page router. */
export function RechargeWorkspace({
  view,
  onChange,
}: {
  view: RechargeView
  onChange: (v: RechargeView) => void
}) {
  const { t } = useTranslation()
  return (
    <div className='min-w-0 space-y-4'>
      <Tabs
        value={view}
        onValueChange={(v) => {
          if (v === 'recharges' || v === 'recharge-stream') onChange(v)
        }}
      >
        <TabsList aria-label={t('Top-up history')}>
          <TabsTrigger value='recharge-stream'>
            {t('Recharge ledger')}
          </TabsTrigger>
          <TabsTrigger value='recharges'>{t('By user')}</TabsTrigger>
        </TabsList>
      </Tabs>
      {view === 'recharges' ? <RechargeOverview /> : <RechargeStream />}
    </div>
  )
}

/** Reads one filtered server page at a time. A selected user opens the existing read-only history for that account. */
function RechargeStream() {
  const { t } = useTranslation()
  const actor = useAuthStore((s) => s.auth.user?.id)
  const [draft, setDraft] = useState(initial),
    [filters, setFilters] = useState(initial),
    [page, setPage] = useState(1),
    [owner, setOwner] = useState<{ id: number; username: string } | null>(null)
  const query = useQuery({
    queryKey: ['admin-recharge-stream', actor, filters, page],
    enabled: !!actor,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<{
        success: boolean
        data: { items: Order[]; total: number }
      }>('/api/user/recharge-stream', { params: { ...filters, page }, signal })
      if (!data.success) throw Error('Recharge ledger')
      return data.data
    },
  })
  const data = query.data
  const cols = [
    'Created At',
    'User',
    'Order number',
    'Payment method',
    'Order amount',
    'Status',
  ]
  /** Use identical fields in the table and compact cards; unknown legacy currencies and statuses must not be inferred. */
  function cells(r: Order) {
    const state = getStatusConfig(r.status)
    return [
      r.create_time ? formatTimestamp(r.create_time) : '—',
      <button
        type='button'
        className='text-primary font-medium underline-offset-4 hover:underline'
        onClick={() => setOwner({ id: r.user_id, username: r.username })}
      >
        {r.username} <small>#{r.user_id}</small>
      </button>,
      <span className='font-mono text-xs break-all whitespace-normal'>
        {r.trade_no}
      </span>,
      getPaymentMethodName(r.payment_method, t) || '—',
      <strong className='tabular-nums'>
        {r.payment_provider === 'alipay_official'
          ? `¥${r.money.toFixed(2)}`
          : r.money.toLocaleString(undefined, { maximumFractionDigits: 8 })}
      </strong>,
      <StatusBadge
        variant={state.variant}
        label={t(state.label)}
        copyable={false}
      />,
    ]
  }
  return (
    <section className='recharge-overview space-y-4'>
      <div>
        <h2 className='text-xl font-semibold'>{t('Recharge ledger')}</h2>
        <p className='text-muted-foreground mt-1 text-sm'>
          {t('Wallet orders across users, newest first.')}
        </p>
      </div>
      <form
        className='flex flex-wrap items-end gap-2 rounded-xl border p-3'
        onSubmit={(e) => {
          e.preventDefault()
          setFilters({
            ...draft,
            user: draft.user.trim(),
            trade: draft.trade.trim(),
          })
          setPage(1)
        }}
      >
        {(['user', 'trade'] as const).map((k, i) => (
          <label
            key={k}
            className='grid min-w-0 flex-[1_1_10rem] gap-1 text-xs'
          >
            {t(i ? 'Order number' : 'Username or user ID')}
            <Input
              value={draft[k]}
              maxLength={100}
              placeholder={t(
                i ? 'Search by order number...' : 'Username or user ID'
              )}
              onChange={(e) => setDraft({ ...draft, [k]: e.target.value })}
            />
          </label>
        ))}
        <label className='grid gap-1 text-xs'>
          {t('Status')}
          <select
            className='bg-background h-9 rounded-md border px-2 text-sm'
            value={draft.status}
            onChange={(e) => setDraft({ ...draft, status: e.target.value })}
          >
            <option value=''>{t('All statuses')}</option>
            {Object.entries(statuses).map(([k, v]) => (
              <option key={k} value={k}>
                {t(v.label)}
              </option>
            ))}
          </select>
        </label>
        <Button type='submit'>{t('Search')}</Button>
        <Button
          type='button'
          variant='outline'
          onClick={() => {
            setDraft(initial)
            setFilters(initial)
            setPage(1)
          }}
        >
          {t('Reset')}
        </Button>
      </form>
      {query.isLoading && <p role='status'>{t('Loading…')}</p>}
      {query.isError && (
        <p role='alert'>
          {t('Wallet records could not be loaded')}{' '}
          <Button variant='link' onClick={() => query.refetch()}>
            {t('Retry')}
          </Button>
        </p>
      )}
      {data && (
        <>
          <div className='text-muted-foreground text-sm'>
            {t('Total')}: {data.total}
          </div>
          <div className='recharge-wide overflow-hidden rounded-xl border'>
            <Table>
              <TableHeader>
                <TableRow>
                  {cols.map((k) => (
                    <TableHead key={k}>{t(k)}</TableHead>
                  ))}
                </TableRow>
              </TableHeader>
              <TableBody>
                {data.items.map((r) => (
                  <TableRow key={r.id}>
                    {cells(r).map((v, i) => (
                      <TableCell key={cols[i]}>{v}</TableCell>
                    ))}
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
          <ul className='recharge-compact'>
            {data.items.map((r) => {
              const v = cells(r)
              return (
                <li
                  key={r.id}
                  className='bg-card min-w-0 rounded-xl border p-4'
                >
                  <div className='flex items-center justify-between gap-2'>
                    {v[1]}
                    {v[5]}
                  </div>
                  <div className='mt-2 flex flex-wrap items-baseline justify-between gap-2'>
                    {v[2]}
                    {v[4]}
                  </div>
                  <div className='text-muted-foreground mt-2 flex justify-between border-t pt-2 text-xs'>
                    <span>{v[0]}</span>
                    <span>{v[3]}</span>
                  </div>
                </li>
              )
            })}
          </ul>
          {!data.total && (
            <p role='status' className='text-muted-foreground p-4 text-center'>
              {t('No matching orders')}
            </p>
          )}
          <div className='flex items-center justify-end gap-3'>
            <Button
              size='sm'
              variant='outline'
              disabled={page === 1}
              onClick={() => setPage(page - 1)}
            >
              {t('Previous page')}
            </Button>
            {page} / {Math.max(1, Math.ceil(data.total / 20))}
            <Button
              size='sm'
              variant='outline'
              disabled={page * 20 >= data.total}
              onClick={() => setPage(page + 1)}
            >
              {t('Next page')}
            </Button>
          </div>
        </>
      )}
      {owner && (
        <BillingHistoryDialog
          key={owner.id}
          open
          owner={owner}
          onOpenChange={(v) => {
            if (!v) setOwner(null)
          }}
        />
      )}
    </section>
  )
}
