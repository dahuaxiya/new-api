import './recharge-overview.css'
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectGroup,
  SelectItem,
} from '@/components/ui/select'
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
  onBack,
}: {
  view: RechargeView
  onChange: (v: RechargeView) => void
  onBack: () => void
}) {
  const { t } = useTranslation()
  return (
    <SectionPageLayout
      className='luobo-workspace'
      description={t(
        view === 'recharges'
          ? 'Lifetime wallet top-ups. Subscription purchases and redemptions are excluded.'
          : 'Wallet orders across users, newest first.'
      )}
    >
      <SectionPageLayout.Breadcrumb>
        <button
          type='button'
          className='text-muted-foreground hover:text-foreground text-xs'
          onClick={onBack}
        >
          ← {t('Users')}
        </button>
      </SectionPageLayout.Breadcrumb>
      <SectionPageLayout.Title>{t('Top-up history')}</SectionPageLayout.Title>
      <SectionPageLayout.Actions>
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
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        {view === 'recharges' ? <RechargeOverview /> : <RechargeStream />}
      </SectionPageLayout.Content>
    </SectionPageLayout>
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
  const statusItems = [
    { value: 'all', label: t('All statuses') },
    ...Object.entries(statuses).map(([value, config]) => ({
      value,
      label: t(config.label),
    })),
  ]
  return (
    <section className='min-w-0 space-y-3' aria-label={t('Recharge ledger')}>
      <form
        className='flex flex-wrap items-end gap-2'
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
        <div className='grid gap-1 text-xs'>
          <span>{t('Status')}</span>
          <Select
            items={statusItems}
            value={draft.status || 'all'}
            onValueChange={(value) => {
              if (value)
                setDraft({ ...draft, status: value === 'all' ? '' : value })
            }}
          >
            <SelectTrigger aria-label={t('Status')} className='min-w-28'>
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {statusItems.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </div>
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
          {/* Keep one chronological table at every width. The table container scrolls locally in narrow panels. */}
          <div className='bg-card overflow-hidden rounded-lg border'>
            <Table
              aria-label={t('Recharge ledger')}
              className='min-w-[41rem] [&_td]:text-[13px] [&_th]:text-[13px]'
            >
              <TableHeader className='bg-muted/60'>
                <TableRow>
                  {cols.map((k) => (
                    <TableHead
                      key={k}
                      className={
                        k === 'Order amount' ? 'text-right' : undefined
                      }
                    >
                      {t(k)}
                    </TableHead>
                  ))}
                </TableRow>
              </TableHeader>
              <TableBody className='[&>tr]:h-11'>
                {data.items.map((r) => {
                  const state = getStatusConfig(r.status)
                  return (
                    <TableRow key={r.id}>
                      <TableCell>
                        {r.create_time ? formatTimestamp(r.create_time) : '—'}
                      </TableCell>
                      <TableCell>
                        <button
                          type='button'
                          className='text-primary underline-offset-4 hover:underline'
                          onClick={() =>
                            setOwner({ id: r.user_id, username: r.username })
                          }
                        >
                          {r.username}{' '}
                          <span
                            data-table-text='secondary'
                            className='text-muted-foreground'
                          >
                            #{r.user_id}
                          </span>
                        </button>
                      </TableCell>
                      <TableCell className='max-w-72 whitespace-normal'>
                        <span className='break-all'>{r.trade_no}</span>
                      </TableCell>
                      <TableCell>
                        {getPaymentMethodName(r.payment_method, t) || '—'}
                      </TableCell>
                      {/* Only official Alipay freezes the order price in CNY. Do not label legacy channels with a guessed currency. */}
                      <TableCell className='text-right tabular-nums'>
                        {r.payment_provider === 'alipay_official'
                          ? `¥${r.money.toFixed(2)}`
                          : r.money.toLocaleString(undefined, {
                              maximumFractionDigits: 8,
                            })}
                      </TableCell>
                      <TableCell>
                        <StatusBadge
                          variant={state.variant}
                          label={t(state.label)}
                          copyable={false}
                        />
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </div>
          {!data.total && (
            <p role='status' className='text-muted-foreground p-4 text-center'>
              {t('No matching orders')}
            </p>
          )}
          <div className='flex flex-wrap items-center justify-end gap-3'>
            <span className='text-muted-foreground mr-auto text-sm'>
              {t('Total')}: {data.total}
            </span>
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
