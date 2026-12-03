import './recharge-overview.css'
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { BillingHistoryDialog } from '@/features/wallet/components/dialogs/billing-history-dialog'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

type Figures = {
  paid: number
  pending: number
  credit: number
  cents: number
  missing: number
}
type Account = Figures & { id: number; username: string }
type Overview = Figures & {
  payers: number
  users: number
  unit: number
  items: Account[]
}

/** Shows lifetime totals across manageable users. Updating the search resets pagination and scopes every card to that search. */
export function RechargeOverview() {
  const { t } = useTranslation()
  const actor = useAuthStore((s) => s.auth.user?.id)
  const [draft, setDraft] = useState('')
  const [keyword, setKeyword] = useState('')
  const [page, setPage] = useState(1)
  const [owner, setOwner] = useState<Account | null>(null)
  const query = useQuery({
    queryKey: ['admin-recharge-overview', actor, keyword, page],
    enabled: !!actor,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<{ success: boolean; data: Overview }>(
        '/api/user/recharge-overview',
        { params: { keyword, page }, signal }
      )
      if (!data.success) throw Error('Recharge overview')
      return data.data
    },
  })
  const data = query.data
  // Wallet credit and cash use different units. Never apply the current payment exchange rate to a historical receipt.
  const money = (amount: number) =>
    '¥' +
    amount.toLocaleString('zh-CN', {
      minimumFractionDigits: 2,
      maximumFractionDigits: 6,
    })
  return (
    <section
      className='recharge-overview space-y-4'
      aria-label={t('Recharge overview')}
    >
      <div className='recharge-toolbar'>
        <div>
          <h2 className='text-xl font-semibold'>{t('Recharge overview')}</h2>
          <p className='text-muted-foreground mt-1 text-sm'>
            {t(
              'Lifetime wallet top-ups. Subscription purchases and redemptions are excluded.'
            )}
          </p>
        </div>
        <form
          className='recharge-search'
          onSubmit={(e) => {
            e.preventDefault()
            setKeyword(draft.trim())
            setPage(1)
          }}
        >
          <Input
            aria-label={t('Username or user ID')}
            placeholder={t('Username or user ID')}
            maxLength={80}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
          />
          <Button type='submit' variant='outline'>
            {t('Search')}
          </Button>
          {keyword && (
            <Button
              variant='ghost'
              type='button'
              onClick={() => {
                setDraft('')
                setKeyword('')
                setPage(1)
              }}
            >
              {t('Reset')}
            </Button>
          )}
        </form>
      </div>
      {data && (
        <>
          <div className='recharge-metrics'>
            {[
              [t('Verified wallet credits'), money(data.credit / data.unit)],
              [t('Verified Alipay payments'), money(data.cents / 100)],
              [t('Paying users'), `${data.payers} / ${data.users}`],
              [t('Successful orders'), data.paid],
            ].map(([label, value]) => (
              <Card key={label} size='sm'>
                <CardContent>
                  <div className='text-muted-foreground text-xs'>{label}</div>
                  <strong className='mt-2 block text-xl tabular-nums'>
                    {value}
                  </strong>
                </CardContent>
              </Card>
            ))}
          </div>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Amounts use recorded receipts only. Pending orders are not included.'
            )}{' '}
            {data.missing > 0 && (
              <span>
                {t('Orders without credit receipts')}: {data.missing}
              </span>
            )}
          </p>
          <div className='recharge-wide overflow-hidden rounded-xl border'>
            <Table>
              <TableHeader>
                <TableRow>
                  {[
                    'User',
                    'Verified wallet credits',
                    'Verified Alipay payments',
                    'Successful orders',
                    'Pending orders',
                    ...(data.missing ? ['Orders without credit receipts'] : []),
                    'Top-up history',
                  ].map((k) => (
                    <TableHead key={k}>{t(k)}</TableHead>
                  ))}
                </TableRow>
              </TableHeader>
              <TableBody>
                {data.items.map((r) => (
                  <TableRow key={r.id}>
                    <TableCell>
                      <strong>{r.username}</strong>{' '}
                      <span className='text-muted-foreground'>#{r.id}</span>
                    </TableCell>
                    <TableCell className='font-semibold tabular-nums'>
                      {money(r.credit / data.unit)}
                    </TableCell>
                    <TableCell>{money(r.cents / 100)}</TableCell>
                    <TableCell>{r.paid}</TableCell>
                    <TableCell>{r.pending}</TableCell>
                    {data.missing > 0 && <TableCell>{r.missing}</TableCell>}
                    <TableCell>
                      <Button
                        variant='link'
                        size='sm'
                        onClick={() => setOwner(r)}
                      >
                        {t('Top-up history')}
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
          {/* The overview also opens in narrow side panels on desktop; use available panel width, not the device width. */}
          <ul className='recharge-compact' aria-label={t('Users')}>
            {data.items.map((r) => (
              <li key={r.id} className='bg-card rounded-xl border p-4'>
                <div className='flex items-center justify-between gap-2'>
                  <div className='min-w-0'>
                    <strong className='break-all'>{r.username}</strong>{' '}
                    <small className='text-muted-foreground'>#{r.id}</small>
                  </div>
                  <Button
                    variant='outline'
                    size='sm'
                    onClick={() => setOwner(r)}
                  >
                    {t('Top-up history')}
                  </Button>
                </div>
                <dl className='mt-3 grid grid-cols-2 gap-x-3 gap-y-2 border-t pt-3'>
                  {[
                    [t('Verified wallet credits'), money(r.credit / data.unit)],
                    [t('Verified Alipay payments'), money(r.cents / 100)],
                    [t('Successful orders'), r.paid],
                    [t('Pending orders'), r.pending],
                    ...(r.missing
                      ? [[t('Orders without credit receipts'), r.missing]]
                      : []),
                  ].map(([label, value]) => (
                    <div key={label}>
                      <dt className='text-muted-foreground text-xs'>{label}</dt>
                      <dd className='font-medium tabular-nums'>{value}</dd>
                    </div>
                  ))}
                </dl>
              </li>
            ))}
          </ul>
          {!data.items.length && (
            <p role='status' className='text-muted-foreground p-3 text-center'>
              {t('No matching users')}
            </p>
          )}
          <div className='flex items-center justify-end gap-3'>
            <Button
              variant='outline'
              size='sm'
              disabled={page <= 1}
              onClick={() => setPage(page - 1)}
            >
              {t('Previous page')}
            </Button>
            <span>
              {page} / {Math.max(1, Math.ceil(data.users / 20))}
            </span>
            <Button
              variant='outline'
              size='sm'
              disabled={page * 20 >= data.users}
              onClick={() => setPage(page + 1)}
            >
              {t('Next page')}
            </Button>
          </div>
        </>
      )}
      {query.isLoading && <p role='status'>{t('Loading…')}</p>}
      {query.isError && (
        <p role='alert'>
          {t('Wallet records could not be loaded')}{' '}
          <Button variant='link' onClick={() => query.refetch()}>
            {t('Retry')}
          </Button>
        </p>
      )}
      {owner && (
        <BillingHistoryDialog
          key={owner.id}
          owner={owner}
          open
          onOpenChange={(v) => {
            if (!v) setOwner(null)
          }}
        />
      )}
    </section>
  )
}
