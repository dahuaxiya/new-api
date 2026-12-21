import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { refreshRetailCatalogs } from '@/features/channels/retail-catalog-cache'
import {
  saveModelListing,
  testGroupTextModel,
  type RetailPriceBook,
} from '@/features/channels/retail-pricing-api'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import type { QuoteCoverage } from './quote-coverage'

type Props = {
  product: RetailPriceBook['products'][number]
  prices: RetailPriceBook['models']
  version: number
  coverage?: QuoteCoverage
}
type Action = 'withdraw' | 'relist' | 'test'
type Result = {
  status: 'running' | 'success' | 'empty' | 'failed'
  error?: string
}

/** 按需加载当前组的模型清单，避免在分组表中为所有商品创建复选框和测试状态。 */
export function GroupModelDialog(props: Props) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const label = `${t('Model management')} · ${props.product.name}`
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        render={<Button variant='ghost' size='sm' aria-label={label} />}
      >
        {t('Model management')}
      </DialogTrigger>
      {open && (
        <DialogContent className='sm:max-w-3xl'>
          <DialogHeader>
            <DialogTitle className='pr-6 wrap-anywhere'>{label}</DialogTitle>
            <DialogDescription>
              {t(
                'Withdrawals only affect this group. Model sync cannot relist withdrawn models.'
              )}
            </DialogDescription>
          </DialogHeader>
          {/* 换版后清除旧的选择、待确认操作和测试队列，避免按新线路执行旧指令。 */}
          <ModelList key={props.version} {...props} />
        </DialogContent>
      )}
    </Dialog>
  )
}

/** 以公开名聚合多条线路；上游别名只用于检索和核对，不能作为保存或测试的目标。 */
function ModelList({ product, prices, version, coverage }: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const cache = useQueryClient()
  const [search, setSearch] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [review, setReview] = useState<{ action: Action; ids: string[] }>()
  const [results, setResults] = useState(new Map<string, Result>())
  const [testing, setTesting] = useState(false)
  const stopped = useRef(false)
  useEffect(
    () => () => {
      stopped.current = true
    },
    []
  )
  const save = useMutation({
    mutationFn: saveModelListing,
    retry: false,
    onSuccess: async () => {
      await Promise.all([
        refreshRetailCatalogs(cache),
        cache.invalidateQueries({ queryKey: ['retail-pricing'] }),
        cache.invalidateQueries({ queryKey: ['retail-model-availability'] }),
      ])
      toast.success(t('Update successful'))
    },
    onError: () => cache.invalidateQueries({ queryKey: ['retail-pricing'] }),
  })
  const busy = testing || save.isPending
  const off = new Set(product.withdrawn_models)
  const missing = new Map(
    coverage?.missing.map((item) => [item.id, item.reason])
  )
  const limits = new Map(
    prices
      .filter((m) => !m.kind || m.kind === 'text')
      .map((m) => [m.id, m.max_output])
  )
  const routes = new Map<string, string[]>()
  for (const route of product.routes) {
    for (const [id, target] of Object.entries(route.models ?? {})) {
      const labels = routes.get(id) ?? []
      labels.push(`#${route.channel_id} · ${target}`)
      routes.set(id, labels)
    }
  }
  const query = search.trim().toLowerCase()
  const rows = [...routes.keys()]
    .sort()
    .filter((id) =>
      [id, ...(routes.get(id) ?? [])].some((text) =>
        text.toLowerCase().includes(query)
      )
    )
  const listed = selected.filter((id) => !off.has(id))
  const hidden = selected.filter((id) => off.has(id))
  const testable = listed.filter((id) => limits.get(id))
  const labels = {
    withdraw: t('Withdraw models'),
    relist: t('Relist models'),
    test: t('Test selected models'),
  }
  const status = {
    running: t('Testing...'),
    success: t('Success'),
    empty: t('Empty reply'),
    failed: t('Test failed'),
  }

  /** 逐个发出一次付费请求。停止或关闭时只取消尚未提交的项目，不重放结果未知的请求。 */
  async function test(ids: string[]) {
    stopped.current = false
    setTesting(true)
    for (const id of ids) {
      const limit = limits.get(id)
      if (stopped.current || !limit) break
      setResults((last) => new Map(last).set(id, { status: 'running' }))
      let result: Result
      try {
        const ok = await testGroupTextModel(product.id, id, limit)
        result = { status: ok ? 'success' : 'empty' }
      } catch (error) {
        result = { status: 'failed', error: getServerErrorMessage(error) }
      }
      setResults((last) => new Map(last).set(id, result))
    }
    setTesting(false)
  }

  /** 确认框仅提交列出的型号，混合选择不反转已有状态。 */
  function confirm() {
    if (!review || busy) return
    setReview(undefined)
    if (review.action === 'test') {
      void test(review.ids)
      return
    }
    save.mutate({
      expected_version: version,
      product_id: product.id,
      models: review.ids,
      withdrawn: review.action === 'withdraw',
    })
  }
  return (
    <>
      <div className='flex flex-wrap items-center gap-2'>
        <Input
          type='search'
          className='min-w-36 flex-1'
          aria-label={t('Search models')}
          placeholder={t('Search models')}
          value={search}
          onChange={(event) => {
            // 不让筛选掉的型号留在下一次批量操作里。
            setSearch(event.target.value)
            setSelected([])
          }}
        />
        <span aria-live='polite'>
          {t('selected')} {formatNumber(selected.length, locale)} /{' '}
          {formatNumber(rows.length, locale)}
        </span>
      </div>
      <div className='flex flex-wrap items-center gap-2'>
        <Button
          size='sm'
          variant='outline'
          disabled={busy || !listed.length}
          onClick={() => setReview({ action: 'withdraw', ids: listed })}
        >
          {labels.withdraw}
        </Button>
        <Button
          size='sm'
          variant='outline'
          disabled={busy || !hidden.length}
          onClick={() => setReview({ action: 'relist', ids: hidden })}
        >
          {labels.relist}
        </Button>
        {testing ? (
          <Button
            size='sm'
            variant='outline'
            onClick={() => {
              stopped.current = true
            }}
          >
            {t('Stop testing')}
          </Button>
        ) : (
          <Button
            size='sm'
            disabled={busy || !testable.length}
            onClick={() => setReview({ action: 'test', ids: testable })}
          >
            {labels.test}
          </Button>
        )}
        <span className='text-muted-foreground text-xs'>
          {t('Tests use listed text models only.')}
        </span>
      </div>
      <StaticDataTable
        className='max-h-[50dvh] min-w-0 overflow-auto'
        tableProps={{ 'aria-label': t('Model management') }}
      >
        <TableHeader className='bg-popover sticky top-0 z-10'>
          <TableRow>
            <TableHead>
              <Checkbox
                aria-label={t('Select all (filtered)')}
                disabled={!rows.length || busy}
                checked={!!rows.length && selected.length === rows.length}
                indeterminate={
                  selected.length > 0 && selected.length < rows.length
                }
                onCheckedChange={(next) => setSelected(next ? rows : [])}
              />
            </TableHead>
            <TableHead>{t('Model name')}</TableHead>
            <TableHead>{t('Status')}</TableHead>
            <TableHead>{t('Model test')}</TableHead>
            <TableHead>{t('Actions')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {!rows.length && (
            <TableRow>
              <TableCell
                colSpan={5}
                className='text-muted-foreground py-8 text-center'
              >
                {t('No results found')}
              </TableCell>
            </TableRow>
          )}
          {rows.map((id) => {
            const withdrawn = off.has(id)
            const action = withdrawn ? 'relist' : 'withdraw'
            const result = results.get(id)
            const reason = missing.get(id)
            let quote = t('No public quotes')
            if (reason === 'paused') quote = t('Paused by model sync')
            if (reason === 'expired') quote = t('Base price expired')
            return (
              <TableRow
                key={id}
                data-state={selected.includes(id) ? 'selected' : undefined}
              >
                <TableCell>
                  <Checkbox
                    aria-label={id}
                    disabled={busy}
                    checked={selected.includes(id)}
                    onCheckedChange={(next) =>
                      setSelected((ids) =>
                        next ? [...ids, id] : ids.filter((item) => item !== id)
                      )
                    }
                  />
                </TableCell>
                <TableCell className='min-w-36 wrap-anywhere whitespace-normal'>
                  <strong>{id}</strong>
                  {routes.get(id)?.map((target) => (
                    <div key={target} className='text-muted-foreground text-xs'>
                      {target}
                    </div>
                  ))}
                </TableCell>
                <TableCell>
                  <span
                    className={
                      withdrawn ? 'text-muted-foreground' : 'font-medium'
                    }
                  >
                    {withdrawn ? t('Withdrawn') : t('Listed for sale')}
                  </span>
                  {!withdrawn && reason && (
                    <div className='text-destructive max-w-32 text-xs whitespace-normal'>
                      {quote}
                    </div>
                  )}
                </TableCell>
                <TableCell
                  aria-live='polite'
                  className='max-w-48 min-w-20 wrap-anywhere whitespace-normal'
                >
                  {result ? status[result.status] : t('Not tested')}
                  {result?.error && (
                    <div className='text-destructive text-xs'>
                      {result.error}
                    </div>
                  )}
                </TableCell>
                <TableCell>
                  <Button
                    size='sm'
                    variant='ghost'
                    disabled={busy}
                    aria-label={`${labels[action]} · ${id}`}
                    onClick={() => setReview({ action, ids: [id] })}
                  >
                    {labels[action]}
                  </Button>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </StaticDataTable>
      {review && (
        <ConfirmDialog
          open
          onOpenChange={(next) => {
            if (!next) setReview(undefined)
          }}
          title={`${labels[review.action]} · ${product.name}`}
          destructive={review.action === 'withdraw'}
          handleConfirm={confirm}
          confirmText={t('Confirm')}
          desc={
            <>
              {review.action === 'test'
                ? t(
                    'Studio will send up to {{total}} requests, billed to your current account. No automatic retries.',
                    { total: formatNumber(review.ids.length, locale) }
                  )
                : t(
                    'Withdrawals only affect this group. Model sync cannot relist withdrawn models.'
                  )}
              <ul className='mt-2 max-h-[40dvh] overflow-auto wrap-anywhere'>
                {review.ids.map((id) => (
                  <li key={id}>{id}</li>
                ))}
              </ul>
            </>
          }
        />
      )}
    </>
  )
}
