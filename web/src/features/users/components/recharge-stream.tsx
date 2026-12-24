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
import { PAYMENT_TYPES } from '@/features/wallet/constants'
import {
  formatRechargeAmount,
  getPaymentMethodName,
  formatTimestamp,
  STATUS_CONFIG as statuses,
  getStatusConfig,
} from '@/features/wallet/lib/billing'
import type { TopupRecord } from '@/features/wallet/types'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { RechargeOverview } from './recharge-overview'

type Order = TopupRecord & {
  display_name: string
  payment_provider: string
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

/** 按服务端顺序展示支付订单和积分入账，点击用户查看对应的只读充值历史。 */
function RechargeStream() {
  const { t } = useTranslation()
  const actor = useAuthStore((s) => s.auth.user?.id)
  const [draft, setDraft] = useState(initial),
    [filters, setFilters] = useState(initial),
    [page, setPage] = useState(1),
    [owner, setOwner] = useState<{ id: number; display_name: string } | null>(
      null
    )
  const query = useQuery({
    queryKey: ['admin-recharge-stream', actor, filters, page],
    enabled: !!actor,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<{
        success: boolean
        data: { items: Order[]; total: number }
      }>('/api/user/recharge-stream', { params: { ...filters, page }, signal })
      if (!data.success) throw new Error('Recharge ledger')
      return data.data
    },
  })
  const data = query.data
  const cols = [
    'Created At',
    'User',
    'Order number',
    'Payment method',
    'Amount',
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
            {t(i ? 'Order number' : 'Nickname')}
            <Input
              value={draft[k]}
              maxLength={100}
              placeholder={t(i ? 'Search by order number...' : 'Nickname')}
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
              if (value) {
                setDraft({ ...draft, status: value === 'all' ? '' : value })
              }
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
                      className={k === 'Amount' ? 'text-right' : undefined}
                    >
                      {t(k)}
                    </TableHead>
                  ))}
                </TableRow>
              </TableHeader>
              <TableBody className='[&>tr]:h-11'>
                {data.items.map((r) => {
                  const state = getStatusConfig(r.status)
                  // 核销记录只能展示钱包入账。旧渠道没有统一币种，只有官方支付宝订单单独标人民币。
                  let amount: string
                  if (r.payment_method === PAYMENT_TYPES.VIBE) {
                    amount = `${t('Amount credited')} ${formatRechargeAmount(r.credit_quota)}`
                  } else if (r.payment_provider === 'alipay_official') {
                    amount = `¥${r.money.toFixed(2)}`
                  } else {
                    amount = r.money.toLocaleString(undefined, {
                      maximumFractionDigits: 8,
                    })
                  }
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
                            setOwner({
                              id: r.user_id,
                              display_name: r.display_name,
                            })
                          }
                        >
                          {r.display_name?.trim() || t('No nickname')}
                        </button>
                      </TableCell>
                      <TableCell className='max-w-72 whitespace-normal'>
                        <span className='break-all'>{r.trade_no}</span>
                      </TableCell>
                      <TableCell>
                        {getPaymentMethodName(r.payment_method, t) || '—'}
                      </TableCell>
                      <TableCell className='text-right tabular-nums'>
                        {amount}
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
