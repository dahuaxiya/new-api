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
import { searchUsers } from '@/features/users/api'
import { useDebounce } from '@/hooks/use-debounce'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { LogsFilterCombobox } from './components/logs-filter-combobox'
import { UsageCostTable, type UsageCostRow } from './usage-cost-table'

const schema = z.object({
  range: z.enum(['1h', '6h', '24h', '7d', 'all', 'custom']),
  model: z.string().trim(),
  group: z.string().trim(),
  modelExact: z.boolean(),
  groupExact: z.boolean(),
  user: z.string().max(128).trim(),
  start: z.string(),
  end: z.string(),
})
type Filters = z.infer<typeof schema>
type Source = Pick<Filters, 'range' | 'start' | 'end' | 'user'>
const refreshMs = 30000
const defaults: Filters = {
  range: '24h',
  model: '',
  group: '',
  modelExact: false,
  groupExact: false,
  user: '',
  start: '',
  end: '',
}

/** 查询已提交的筛选快照，不把正在编辑的输入框内容带进自动刷新。
 * @param filters 已校验的时间窗口和检索条件，自定义起止时间为浏览器本地时间。
 * @param admin 仅管理员查看全部时使用经营接口，个人入口不提交账号参数。
 * @param signal 切换查询或卸载时由 React Query 取消。
 * @return 汇总行和服务端查询时间；业务错误不当成空表。
 */
async function getUsageCosts(
  filters: Source,
  admin: boolean,
  signal: AbortSignal
) {
  const { start, end, range, user } = filters
  const custom = filters.range === 'custom'
  const response = await api.get<{
    success: boolean
    data: { as_of: number; rows: UsageCostRow[] }
  }>(admin ? '/api/retail/admin/usage-costs' : '/api/retail/usage-costs', {
    signal,
    disableDuplicate: true,
    timeout: 50000,
    params: {
      range,
      ...(admin ? { user } : {}),
      start: custom ? dayjs(start).unix() : undefined,
      end: custom ? dayjs(end).unix() : undefined,
    },
  })
  return requireServerSuccess(response.data).data
}

/** 只在账号或时间窗口变化时重新聚合；模型、分组从该范围的完整汇总中选取。
 * @param props 当前会话及查看范围，切换身份时由父级重新挂载。
 * @return 成本查询条件、统计口径和可排序的结果表。
 */
export default function UsageCosts(props: {
  identity: string
  admin: boolean
}) {
  const { t } = useTranslation()
  const [filters, setFilters] = useState(defaults)
  const [business, setBusiness] = useState(false)
  const [lookup, setLookup] = useState(false)
  const form = useForm<Filters>({
    resolver: zodResolver(schema),
    defaultValues: defaults,
  })
  const custom = form.watch('range') === 'custom'
  const keyword = useDebounce(form.watch('user'), 300)
  const users = useQuery({
    queryKey: ['usage-cost-users', props.identity, keyword],
    enabled: props.admin && lookup,
    queryFn: async () => {
      const result = requireServerSuccess(
        await searchUsers({ keyword, page_size: 20 })
      )
      return result.data?.items.map((entry) => entry.username) ?? []
    },
    gcTime: 0,
    retry: false,
  })
  const { range, start, end, user } = filters
  const source: Source = { range, start, end, user }
  // 长区间按需查询，避免管理员停留在全历史页时反复扫描日志。
  const live = ['1h', '6h', '24h'].includes(filters.range)
  const query = useQuery({
    queryKey: ['retail-usage-costs', props.identity, props.admin, source],
    queryFn: ({ signal }) => getUsageCosts(source, props.admin, signal),
    refetchInterval: live ? refreshMs : false,
    refetchOnWindowFocus: live,
    retry: false,
    gcTime: 0,
  })
  // 候选只来自本次获准查看的账单，不从全站目录补入其他客户使用过的模型。
  const options = useMemo(() => {
    const data = query.data?.rows ?? []
    return {
      model: [...new Set(data.map((row) => row.model).filter(Boolean))].sort(),
      group: [...new Set(data.map((row) => row.group).filter(Boolean))].sort(),
    }
  }, [query.data])
  const rows = useMemo(() => {
    const data = query.data?.rows
    if (!filters.model && !filters.group) return data
    const model = filters.model.toLowerCase()
    const group = filters.group.toLowerCase()
    return data?.filter((row) => {
      // 点选必须区分同前缀的不同版本；手输仍支持名称片段和历史产品 ID。
      const modelMatches = filters.modelExact
        ? row.model === filters.model
        : row.model.toLowerCase().includes(model)
      const groupMatches = filters.groupExact
        ? row.group === filters.group
        : row.group.toLowerCase().includes(group) ||
          row.product.toLowerCase().includes(group)
      return modelMatches && groupMatches
    })
  }, [query.data, filters])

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
    // 用户或时间变化由 queryKey 触发，避免同时刷新旧范围。相同条件再次提交才主动更新。
    if (
      range === applied.range &&
      start === applied.start &&
      end === applied.end &&
      user === applied.user &&
      (JSON.stringify(applied) === JSON.stringify(filters) || query.isError)
    ) {
      void query.refetch()
    }
  }

  /** 选中候选或表格值后复用表单校验，不绕开自定义日期的边界检查。 */
  function selectFilter(field: 'model' | 'group' | 'user', value: string) {
    form.setValue(field, value)
    if (field !== 'user') form.setValue(`${field}Exact`, Boolean(value))
    void form.handleSubmit(search)()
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
        ).map(([name, label]) =>
          name === 'user' && !props.admin ? null : (
            <div
              className='grid min-w-36 flex-1 gap-1 text-sm'
              key={name}
              onFocus={name === 'user' ? () => setLookup(true) : undefined}
              onBlur={name === 'user' ? () => setLookup(false) : undefined}
            >
              {label}
              <LogsFilterCombobox
                label={label}
                options={name === 'user' ? (users.data ?? []) : options[name]}
                loading={name === 'user' ? users.isFetching : query.isFetching}
                emptyText={t('No results found')}
                value={form.watch(name)}
                maxLength={128}
                onChange={(value) => {
                  form.setValue(name, value)
                  if (name !== 'user') form.setValue(`${name}Exact`, false)
                }}
                onSelect={(value) => selectFilter(name, value)}
                onSearch={() => void form.handleSubmit(search)()}
              />
            </div>
          )
        )}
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
        {props.admin && (
          <Tabs
            value={business ? 'business' : 'customer'}
            onValueChange={(value) => setBusiness(value === 'business')}
          >
            <TabsList aria-label={t('Usage costs')}>
              <TabsTrigger value='customer'>
                {t('Customer charges')}
              </TabsTrigger>
              <TabsTrigger value='business'>
                {t('Business metrics')}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        )}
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
        {props.admin && business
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
          business={props.admin && business}
          onFilter={selectFilter}
        />
      )}
    </section>
  )
}
