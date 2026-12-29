import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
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
  saveProbeConcurrency,
  type RetailPriceBook,
} from '@/features/channels/retail-pricing-api'
import { useModelProbes } from '@/features/model-availability/use-model-probes'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { QuoteCoverage } from './quote-coverage'

type Props = {
  product: RetailPriceBook['products'][number]
  prices: RetailPriceBook['models']
  version: number
  coverage?: QuoteCoverage
}
type Action = 'withdraw' | 'relist' | 'test' | 'testAll' | 'withdrawUnavailable'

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

/** 以公开名聚合多条线路；上游别名只用于检索和核对，不能作为保存或测试的目标。
 * @param props 同版商品、模型报价和缺价信息，版号变化后需要重新挂载。
 * @return 分组的模型选择、探测调度设置和上下架操作。
 */
function ModelList({ product, prices, version, coverage }: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const cache = useQueryClient()
  const [search, setSearch] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [review, setReview] = useState<{ action: Action; ids: string[] }>()
  const limit = product.probe_concurrency ?? 1
  const [draft, setDraft] = useState(String(limit))
  const valid = /^[1-9]\d*$/.test(draft) && Number(draft) <= 102
  const { results, testing, completed, status, run, stop } = useModelProbes(
    product.id,
    limit
  )
  const concurrency = useMutation({
    mutationFn: saveProbeConcurrency,
    retry: false,
    onSuccess: async () => {
      await Promise.all([
        refreshRetailCatalogs(cache),
        cache.invalidateQueries({ queryKey: ['retail-pricing'] }),
      ])
      toast.success(t('Update successful'))
    },
    onError: () => cache.invalidateQueries({ queryKey: ['retail-pricing'] }),
  })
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
  const busy = testing || save.isPending || concurrency.isPending
  const off = new Set(product.withdrawn_models)
  const missing = new Map(coverage?.missing.map((item) => [item.id, item]))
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
  const modelIds = [...routes.keys()].sort()
  const rows = modelIds.filter((id) =>
    [id, ...(routes.get(id) ?? [])].some((text) =>
      text.toLowerCase().includes(query)
    )
  )
  const listed = selected.filter((id) => !off.has(id))
  const hidden = selected.filter((id) => off.has(id))
  const testable = listed.filter((id) => limits.get(id))
  // “全部”始终指当前分组，不随搜索框或勾选变化；同一公开名只调用一次。
  const allTestable = modelIds.filter((id) => !off.has(id) && limits.get(id))
  // 空回复可能来自截断或输出限制，只提供给管理员判断，不纳入失效下架。
  const unavailable = allTestable.filter(
    (id) => results.get(id)?.status === 'unavailable'
  )
  const testTotal = results.size
  const labels = {
    withdraw: t('Withdraw models'),
    relist: t('Relist models'),
    test: t('Test selected models'),
    testAll: t('Test all listed text models'),
    withdrawUnavailable: t('Withdraw unavailable models'),
  }

  /** 确认框仅提交列出的型号，混合选择不反转已有状态。 */
  function confirm() {
    if (!review || busy) return
    setReview(undefined)
    if (review.action === 'test' || review.action === 'testAll') {
      void run(review.ids)
      return
    }
    save.mutate({
      expected_version: version,
      product_id: product.id,
      models: review.ids,
      withdrawn:
        review.action === 'withdraw' || review.action === 'withdrawUnavailable',
    })
  }
  return (
    <>
      <div className='flex flex-wrap items-center gap-2 text-sm'>
        <label className='flex items-center gap-2'>
          {t('Concurrent tests per user')}
          <Input
            className='w-20'
            type='number'
            min={1}
            max={102}
            step={1}
            value={draft}
            aria-invalid={!valid}
            disabled={busy}
            onChange={(event) => setDraft(event.target.value)}
          />
        </label>
        <Button
          size='sm'
          variant='outline'
          disabled={busy || !valid || Number(draft) === limit}
          onClick={() =>
            concurrency.mutate({
              expected_version: version,
              product_id: product.id,
              probe_concurrency: Number(draft),
            })
          }
        >
          {t('Save')}
        </Button>
        <span className='text-muted-foreground text-xs'>
          {t('Active concurrency: {{limit}}', {
            limit: formatNumber(limit, locale),
          })}
        </span>
      </div>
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
          disabled={busy || !allTestable.length}
          onClick={() => setReview({ action: 'testAll', ids: allTestable })}
        >
          {labels.testAll}
        </Button>
        <Button
          size='sm'
          variant='destructive'
          disabled={busy || !unavailable.length}
          onClick={() =>
            setReview({ action: 'withdrawUnavailable', ids: unavailable })
          }
        >
          {labels.withdrawUnavailable}
          {unavailable.length > 0 &&
            ` (${formatNumber(unavailable.length, locale)})`}
        </Button>
        {testTotal > 0 && (
          <span className='text-muted-foreground text-xs' role='status'>
            {t('Tests completed: {{done}} / {{total}}', {
              done: formatNumber(completed, locale),
              total: formatNumber(testTotal, locale),
            })}
          </span>
        )}
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Bulk withdrawal only includes models reported missing or unsupported. Empty replies and other failures require review.'
        )}
      </p>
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
          <Button size='sm' variant='outline' onClick={stop}>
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
            const problem = missing.get(id)
            const reason = problem?.reason
            let quote = t('No public quotes')
            if (reason === 'paused') quote = t('Missing from upstream catalog')
            if (reason === 'tariff') quote = t('Upstream price unavailable')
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
                      {problem?.alsoPaused && (
                        <div>{t('Missing from upstream catalog')}</div>
                      )}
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
          destructive={
            review.action === 'withdraw' ||
            review.action === 'withdrawUnavailable'
          }
          handleConfirm={confirm}
          confirmText={t('Confirm')}
          desc={
            <>
              {review.action === 'test' || review.action === 'testAll'
                ? t(
                    'Studio will send up to {{total}} requests, billed to your current account. No automatic retries.',
                    { total: formatNumber(review.ids.length, locale) }
                  )
                : t(
                    'Withdrawals only affect this group. Model sync cannot relist withdrawn models.'
                  )}
              <ul className='mt-2 max-h-[40dvh] overflow-auto wrap-anywhere'>
                {review.ids.map((id) => (
                  <li key={id}>
                    {id}
                    {review.action === 'withdrawUnavailable' && (
                      <span className='text-muted-foreground'>
                        {' · '}
                        {results.get(id)?.error || status.unavailable}
                      </span>
                    )}
                  </li>
                ))}
              </ul>
            </>
          }
        />
      )}
    </>
  )
}
