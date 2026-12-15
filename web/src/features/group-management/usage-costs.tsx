import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import dayjs from 'dayjs'
import { RefreshCw, Search } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { UsageCostTable, type UsageCostRow } from './usage-cost-table'

const schema = z.object({
  range: z.enum(['1h', '6h', '24h', '7d', 'all', 'custom']),
  model: z.string().max(128).trim(),
  group: z.string().max(128).trim(),
  user: z.string().max(128).trim(),
  start: z.string(),
  end: z.string(),
})
type Filters = z.infer<typeof schema>
const refreshMs = 30000
const defaults: Filters = {
  range: '24h',
  model: '',
  group: '',
  user: '',
  start: '',
  end: '',
}

/** 查询已提交的筛选快照，不把正在编辑的输入框内容带进自动刷新。
 * @param filters 已校验的时间窗口和检索条件，自定义起止时间为浏览器本地时间。
 * @param signal 切换查询或卸载时由 React Query 取消。
 * @return 汇总行和服务端查询时间；业务错误不当成空表。
 */
async function getUsageCosts(filters: Filters, signal: AbortSignal) {
  const { start, end, ...params } = filters
  const custom = filters.range === 'custom'
  const response = await api.get<{
    success: boolean
    data: { as_of: number; rows: UsageCostRow[] }
  }>('/api/retail/admin/usage-costs', {
    signal,
    timeout: 50000,
    params: {
      ...params,
      start: custom ? dayjs(start).unix() : undefined,
      end: custom ? dayjs(end).unix() : undefined,
    },
  })
  return requireServerSuccess(response.data).data
}

/** 两个视角共享同一份已结算数据。完整汇总在一个刷新周期内支持本地筛选，不保存用户明细。
 * @param props 当前管理员会话及页签可见性。
 * @return 成本查询条件、统计口径和可排序的结果表。
 */
export default function UsageCosts(props: {
  identity: string
  active: boolean
}) {
  const { t } = useTranslation()
  const [filters, setFilters] = useState(defaults)
  const [source, setSource] = useState(defaults)
  const [business, setBusiness] = useState(false)
  const form = useForm<Filters>({
    resolver: zodResolver(schema),
    defaultValues: defaults,
  })
  const custom = form.watch('range') === 'custom'
  // 长区间按需查询，避免管理员停留在全历史页时反复扫描日志。
  const live = ['1h', '6h', '24h'].includes(filters.range)
  const query = useQuery({
    queryKey: ['retail-usage-costs', props.identity, source],
    queryFn: ({ signal }) => getUsageCosts(source, signal),
    enabled: props.active,
    refetchInterval: live && props.active ? refreshMs : false,
    refetchOnWindowFocus: live,
    retry: false,
    gcTime: 0,
  })
  const rows = useMemo(() => {
    const data = query.data?.rows
    // 只在服务端返回了完整的模型及产品集合时筛选，刷新后仍应用已提交的条件。
    if (source.model || source.group || (!filters.model && !filters.group)) {
      return data
    }
    const model = filters.model.toLowerCase()
    const group = filters.group.toLowerCase()
    return data?.filter(
      (row) =>
        row.model.toLowerCase().includes(model) &&
        (row.group.toLowerCase().includes(group) ||
          row.product.toLowerCase().includes(group))
    )
  }, [query.data, filters, source])

  /** 自定义区间按左闭右开查询。无效时间不提交，也不清空当前结果。
   * @param next 表单提交的检索条件。
   */
  function search(next: Filters) {
    if (
      next.range === 'custom' &&
      !(dayjs(next.end).unix() > dayjs(next.start).unix())
    ) {
      form.setError('end', { message: t('End time must be after start time') })
      return
    }
    const applied =
      next.range === 'custom' ? next : { ...next, start: '', end: '' }
    setFilters(applied)
    // 聚合后无法再区分用户和时间。两者任一变化、原结果不完整或过期时必须交给服务端。
    const reuse =
      query.isSuccess &&
      Date.now() - query.dataUpdatedAt < refreshMs &&
      !source.model &&
      !source.group &&
      source.range === applied.range &&
      source.start === applied.start &&
      source.end === applied.end &&
      source.user === applied.user
    if (JSON.stringify(applied) === JSON.stringify(filters)) {
      void query.refetch()
    } else if (!reuse) {
      if (JSON.stringify(applied) === JSON.stringify(source)) {
        void query.refetch()
      } else {
        setSource(applied)
      }
    }
  }

  return (
    <section className='min-w-0 space-y-4 py-3'>
      <form
        className='flex flex-wrap items-end gap-3'
        onSubmit={form.handleSubmit(search)}
      >
        <label className='grid gap-1 text-sm'>
          {t('Time range')}
          <NativeSelect {...form.register('range')}>
            <NativeSelectOption value='1h'>{t('Last hour')}</NativeSelectOption>
            <NativeSelectOption value='6h'>
              {t('Last 6 hours')}
            </NativeSelectOption>
            <NativeSelectOption value='24h'>
              {t('Last 24 hours')}
            </NativeSelectOption>
            <NativeSelectOption value='7d'>
              {t('Last 7 days')}
            </NativeSelectOption>
            <NativeSelectOption value='all'>
              {t('All history')}
            </NativeSelectOption>
            <NativeSelectOption value='custom'>
              {t('Custom')}
            </NativeSelectOption>
          </NativeSelect>
        </label>
        {custom && (
          <>
            <label className='grid gap-1 text-sm'>
              {t('Start Time')}
              <Input
                type='datetime-local'
                required
                {...form.register('start')}
              />
            </label>
            <label className='grid gap-1 text-sm'>
              {t('End Time')}
              <Input type='datetime-local' required {...form.register('end')} />
            </label>
          </>
        )}
        {(
          [
            ['model', t('Model name')],
            ['group', t('Group name')],
            ['user', t('Username or user ID')],
          ] as const
        ).map(([name, label]) => (
          <label className='grid min-w-36 flex-1 gap-1 text-sm' key={name}>
            {label}
            <Input
              type='search'
              maxLength={128}
              autoComplete='off'
              {...form.register(name)}
            />
          </label>
        ))}
        <Button type='submit' size='sm'>
          <Search aria-hidden />
          {t('Search')}
        </Button>
        <Button
          type='button'
          size='sm'
          variant='outline'
          onClick={() => {
            form.reset(defaults)
            setFilters(defaults)
            setSource(defaults)
          }}
        >
          {t('Reset')}
        </Button>
        {custom && form.formState.errors.end && (
          <p role='alert' className='text-destructive w-full text-sm'>
            {form.formState.errors.end.message}
          </p>
        )}
      </form>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <Tabs
          value={business ? 'business' : 'customer'}
          onValueChange={(value) => setBusiness(value === 'business')}
        >
          <TabsList aria-label={t('Usage costs')}>
            <TabsTrigger value='customer'>{t('Customer charges')}</TabsTrigger>
            <TabsTrigger value='business'>{t('Business metrics')}</TabsTrigger>
          </TabsList>
        </Tabs>
        <div className='text-muted-foreground flex items-center gap-2 text-xs'>
          {query.data && (
            <span>
              {t('Last updated')}:{' '}
              {dayjs.unix(query.data.as_of).format('YYYY-MM-DD HH:mm:ss')}
            </span>
          )}
          <Button
            type='button'
            size='sm'
            variant='ghost'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw
              aria-hidden
              className={query.isFetching ? 'animate-spin' : ''}
            />
            {t('Refresh')}
          </Button>
        </div>
      </div>
      <p className='text-muted-foreground text-sm'>
        {business
          ? t(
              'Only settled text requests. Profit requires confirmed CNY costs for every attempt, including retries. Subscription costs are not allocated.'
            )
          : t(
              'Settled text requests only. Cost per 1M input includes output and tools. Cache hits are weighted by input tokens.'
            )}
      </p>
      {query.isError ? (
        <ErrorState onRetry={() => void query.refetch()} />
      ) : (
        <UsageCostTable
          key={JSON.stringify([filters, business])}
          rows={rows}
          business={business}
        />
      )}
    </section>
  )
}
