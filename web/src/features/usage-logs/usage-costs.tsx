import { zodResolver } from '@hookform/resolvers/zod'
import { queryOptions, useQuery, useQueryClient } from '@tanstack/react-query'
import dayjs from 'dayjs'
import { RefreshCw, Search, X } from 'lucide-react'
import { useMemo, useRef, useState } from 'react'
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
import { cn } from '@/lib/utils'

import { LogsFilterCombobox } from './components/logs-filter-combobox'
import {
  UsageCostLabel,
  UsageCostSummary,
  UsageCostTable,
  type UsageCostRow,
} from './usage-cost-table'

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
type Source = Pick<Filters, 'range' | 'start' | 'end' | 'user'> & {
  chargesOnly: boolean
}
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

/** 下拉和直接回车共用一次用户查询，避免把昵称作为日志表中的登录名过滤。
 * @param identity 管理员身份，用于隔离缓存。
 * @param keyword 用户名或昵称片段，空串取首屏。
 * @return 以账号 ID 为键的显示信息及匹配总数，不能把第一页当作所有匹配。
 */
function costUserOptions(identity: string, keyword: string) {
  return queryOptions({
    queryKey: ['usage-cost-users', identity, keyword],
    queryFn: async () => {
      const { data } = requireServerSuccess(
        await searchUsers({ keyword, page_size: 20 })
      )
      const items = (data?.items ?? []).map((entry) => ({
        id: String(entry.id),
        name: entry.display_name?.trim() || entry.username,
        username: entry.username,
      }))
      const counts = new Map<string, number>()
      for (const account of items) {
        counts.set(account.name, (counts.get(account.name) ?? 0) + 1)
      }
      const accounts = new Map<string, { label: string; hint: string }>()
      for (const account of items) {
        const { name, username, id } = account
        // SSO 登录名是系统生成的；重名时才补充编号，避免把昵称当成唯一标识。
        const hint =
          name !== username && !username.startsWith('sso_') ? username : ''
        accounts.set(id, {
          label: counts.get(name) === 1 ? name : `${name} #${id}`,
          hint,
        })
      }
      return { accounts, total: data?.total ?? items.length }
    },
    staleTime: 15000,
    gcTime: 0,
    retry: false,
  })
}

/** 查询已提交的筛选快照，不把正在编辑的输入框内容带进自动刷新。
 * @param filters 已提交的时间、账号及账单口径，自定义起止时间为浏览器本地时间。
 * @param admin 仅管理员查看全部时使用管理接口，个人入口不提交账号参数。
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
      ...(admin && filters.chargesOnly ? { charges_only: true } : {}),
      start: custom ? dayjs(start).unix() : undefined,
      end: custom ? dayjs(end).unix() : undefined,
    },
  })
  return requireServerSuccess(response.data).data
}

/** 按账号、时间窗口和核算口径查询；模型、分组从该范围的完整汇总中选取。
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
  const [userLabel, setUserLabel] = useState('')
  const client = useQueryClient()
  const submission = useRef(0)
  const form = useForm<Filters>({
    resolver: zodResolver(schema),
    defaultValues: defaults,
  })
  const custom = form.watch('range') === 'custom'
  const draftUser = form.watch('user')
  const typed = userLabel ? '' : draftUser.trim()
  const keyword = useDebounce(typed, 300)
  const users = useQuery({
    ...costUserOptions(props.identity, keyword),
    enabled: props.admin && lookup && keyword === typed,
  })
  // 防抖期间上一次的候选不属于当前输入，不能让回车选中旧账号。
  const accounts = keyword === typed ? users.data?.accounts : undefined
  const { range, start, end, user } = filters
  // 全站小时汇总已含经营数据，切换视角可直接复用。指定账号时拆开查询键，
  // 让客户账单读取预计算实扣，只有切到经营数据才逐笔核对采购。
  const source: Source = {
    range,
    start,
    end,
    user,
    chargesOnly: props.admin && !business && Boolean(user),
  }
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
  const activeFilters = [
    filters.user
      ? { field: 'user' as const, label: userLabel || filters.user }
      : null,
    filters.group ? { field: 'group' as const, label: filters.group } : null,
    filters.model ? { field: 'model' as const, label: filters.model } : null,
  ].filter(Boolean) as Array<{
    field: 'model' | 'group' | 'user'
    label: string
  }>

  /** 自定义区间按左闭右开查询。无效时间不提交，也不清空当前结果。
   * @param next 表单提交的检索条件。
   */
  async function search(next: Filters) {
    const current = ++submission.current
    if (
      next.range === 'custom' &&
      !(dayjs(next.end).unix() > dayjs(next.start).unix())
    ) {
      form.setError('end', { message: t('End time must be after start time') })
      return
    }
    const applied = { ...next }
    if (next.range !== 'custom') {
      applied.start = ''
      applied.end = ''
    }
    if (props.admin && next.user && !/^\d+$/.test(next.user)) {
      // 直接按回车可能早于防抖查询；只有唯一结果可以自动选中，不能猜测重名用户。
      const result = await client
        .fetchQuery(costUserOptions(props.identity, next.user))
        .catch(() => null)
      // 查询期间可能已编辑、重新提交或重置，迟到的响应不能覆盖后一次选择。
      if (
        current !== submission.current ||
        form.getValues('user').trim() !== next.user
      ) {
        return
      }
      const match = result?.accounts.entries().next().value
      if (!match || result?.total !== 1) {
        let message = t('Select a user from the list')
        if (!result) message = t('Failed to search users')
        else if (!match) message = t('No users found')
        form.setError('user', { message })
        return
      }
      applied.user = match[0]
      form.setValue('user', match[0])
      setUserLabel(match[1].label)
    }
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

  /** 选中候选或表格值后复用表单校验，不绕开自定义日期的边界检查。
   * @param field 要修改的筛选项。
   * @param value 账号 ID 或模型、分组名称，空串表示清除条件。
   */
  function selectFilter(field: 'model' | 'group' | 'user', value: string) {
    if (field === 'user') {
      setUserLabel(accounts?.get(value)?.label ?? '')
      form.clearErrors('user')
    }
    form.setValue(field, value)
    if (field !== 'user') form.setValue(`${field}Exact`, Boolean(value))
    void form.handleSubmit(search)()
  }

  return (
    <section className='min-w-0 space-y-3 py-2'>
      <div className='flex flex-wrap items-start justify-between gap-3'>
        <div className='min-w-0 sm:flex-1'>
          <h2 className='luobo-display text-xl tracking-tight sm:text-2xl'>
            {t('Usage costs')}
          </h2>
          <p className='text-muted-foreground mt-1 max-w-3xl text-xs leading-relaxed'>
            {props.admin && business
              ? t(
                  'Only settled text requests. Profit requires confirmed CNY costs for every attempt, including retries. Subscription costs are not allocated.'
                )
              : t(
                  'Settled text requests only. Cost per 1M input includes output and tools. Cache hits are weighted by input tokens.'
                )}
          </p>
        </div>
        {props.admin && (
          <Tabs
            value={business ? 'business' : 'customer'}
            onValueChange={(value) => setBusiness(value === 'business')}
            className='w-full sm:w-auto'
          >
            <TabsList aria-label={t('Usage costs')} className='w-full sm:w-fit'>
              <TabsTrigger value='customer'>
                {t('Customer charges')}
              </TabsTrigger>
              <TabsTrigger value='business'>
                {t('Business metrics')}
              </TabsTrigger>
            </TabsList>
          </Tabs>
        )}
      </div>
      <form
        className='bg-card grid grid-cols-2 items-end gap-2.5 rounded-lg border p-3 lg:grid-cols-12'
        onSubmit={form.handleSubmit(search)}
      >
        <label
          className={cn(
            'text-muted-foreground grid min-w-0 gap-1 text-xs font-medium lg:col-span-2',
            custom && 'col-span-full',
            !props.admin && !custom && 'lg:col-span-3'
          )}
        >
          {t('Time range')}
          <NativeSelect
            className='text-foreground w-full max-sm:[&_select]:h-10'
            {...form.register('range')}
          >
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
            <label className='text-muted-foreground col-span-2 grid min-w-0 gap-1 text-xs font-medium sm:col-span-1 lg:col-span-5'>
              {t('Start Time')}
              <Input
                type='datetime-local'
                required
                {...form.register('start')}
              />
            </label>
            <label className='text-muted-foreground col-span-2 grid min-w-0 gap-1 text-xs font-medium sm:col-span-1 lg:col-span-5'>
              {t('End Time')}
              <Input type='datetime-local' required {...form.register('end')} />
            </label>
          </>
        )}
        {(
          [
            ['model', t('Model name')],
            ['group', t('Group name')],
          ] as const
        ).map(([name, label]) => (
          <div
            className={cn(
              'text-muted-foreground grid min-w-0 gap-1 text-xs font-medium lg:col-span-2',
              (custom || !props.admin) && 'lg:col-span-3',
              custom && !props.admin && 'lg:col-span-4'
            )}
            key={name}
          >
            {label}
            <LogsFilterCombobox
              label={label}
              options={options[name]}
              renderOption={(value) => (
                <UsageCostLabel field={name} name={value} />
              )}
              loading={query.isFetching}
              emptyText={t('No results found')}
              value={form.watch(name)}
              maxLength={128}
              onChange={(value) => {
                form.setValue(name, value)
                form.setValue(`${name}Exact`, false)
              }}
              onSelect={(value) => selectFilter(name, value)}
              onSearch={() => void form.handleSubmit(search)()}
            />
          </div>
        ))}
        {props.admin && (
          <div
            className={cn(
              'text-muted-foreground grid min-w-0 gap-1 text-xs font-medium lg:col-span-3',
              custom && 'col-span-full'
            )}
            onFocus={() => setLookup(true)}
            onBlur={() => setLookup(false)}
          >
            {t('Nickname or username')}
            <LogsFilterCombobox
              label={t('Nickname or username')}
              options={accounts ? [...accounts.keys()] : []}
              remoteSelection={userLabel ? draftUser : null}
              renderOption={(id) => {
                const account = accounts?.get(id)
                return (
                  <span className='min-w-0 [overflow-wrap:anywhere]'>
                    {account?.label}
                    {account?.hint && (
                      <span className='text-muted-foreground ml-2 text-xs'>
                        {account.hint}
                      </span>
                    )}
                  </span>
                )
              }}
              loading={keyword !== typed || users.isFetching}
              emptyText={
                users.isError
                  ? t('Failed to search users')
                  : t('No users found')
              }
              value={userLabel || draftUser}
              maxLength={128}
              onChange={(value) => {
                setUserLabel('')
                form.clearErrors('user')
                form.setValue('user', value)
              }}
              onSelect={(id) => selectFilter('user', id)}
              onSearch={() => void form.handleSubmit(search)()}
            />
          </div>
        )}
        <div
          className={cn(
            'flex items-end gap-2',
            (custom || props.admin) && 'col-span-full',
            custom && !props.admin ? 'lg:col-span-4' : 'lg:col-span-3'
          )}
        >
          <Button type='submit' className='flex-1 max-sm:h-10'>
            <Search aria-hidden />
            {t('Search')}
          </Button>
          <Button
            type='button'
            className='max-sm:h-10'
            variant='outline'
            onClick={() => {
              submission.current++
              form.reset(defaults)
              setUserLabel('')
              setFilters(defaults)
            }}
          >
            {t('Reset')}
          </Button>
        </div>
        {custom && form.formState.errors.end && (
          <p role='alert' className='text-destructive col-span-full text-sm'>
            {form.formState.errors.end.message}
          </p>
        )}
        {props.admin && form.formState.errors.user && (
          <p role='alert' className='text-destructive col-span-full text-sm'>
            {form.formState.errors.user.message}
          </p>
        )}
      </form>
      {activeFilters.length > 0 && (
        <div className='flex flex-wrap items-center gap-2 text-xs'>
          <span className='text-muted-foreground'>{t('Filters')}</span>
          {activeFilters.map((filter) => (
            <Button
              type='button'
              variant='outline'
              size='sm'
              key={filter.field}
              className='border-primary/15 bg-primary/10 text-primary hover:bg-primary/15 rounded-full'
              onClick={() => selectFilter(filter.field, '')}
            >
              <span className='max-w-52 truncate'>{filter.label}</span>
              <X className='size-3' aria-hidden />
            </Button>
          ))}
        </div>
      )}
      <div className='text-muted-foreground flex flex-wrap items-center justify-end gap-2 text-xs'>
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
      {query.isError ? (
        <ErrorState onRetry={() => void query.refetch()} />
      ) : (
        <>
          <UsageCostSummary rows={rows} business={props.admin && business} />
          <UsageCostTable
            key={JSON.stringify([filters, business])}
            rows={rows}
            business={props.admin && business}
            onFilter={selectFilter}
          />
        </>
      )}
    </section>
  )
}
