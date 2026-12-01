/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQuery } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import {
  flexRender,
  type SortingState,
  type Table as TanstackTable,
} from '@tanstack/react-table'
import { Database } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
  DataTablePage,
  useDebouncedColumnFilter,
  useDataTable,
} from '@/components/data-table'
import { StatusBadge } from '@/components/status-badge'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { getApiKeys, searchApiKeys } from '../api'
import {
  API_KEY_STATUS,
  API_KEY_STATUS_OPTIONS,
  API_KEY_STATUSES,
  ERROR_MESSAGES,
} from '../constants'
import type { ApiKey } from '../types'
import { ApiKeyDetails } from './api-key-details'
import { ApiKeyUsedAmount } from './api-key-quota-cell'
import { ApiKeyCell } from './api-keys-cells'
import { useApiKeysColumns } from './api-keys-columns'
import { useApiKeys } from './api-keys-provider'
import { DataTableBulkActions } from './data-table-bulk-actions'
import { DataTableRowActions } from './data-table-row-actions'

const route = getRouteApi('/_authenticated/keys/')
const API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY = 'api-keys:column-visibility'
const API_KEYS_MOBILE_SKELETON_IDS = Array.from(
  { length: 5 },
  (_, index) => `api-key-mobile-skeleton-${index + 1}`
)

function isDisabledApiKeyRow(apiKey: ApiKey) {
  return apiKey.status !== API_KEY_STATUS.ENABLED
}

function ApiKeysMobileSkeleton() {
  return (
    <div className='min-w-0 space-y-3'>
      {API_KEYS_MOBILE_SKELETON_IDS.map((id) => (
        <div
          key={id}
          className='border-border/60 bg-card space-y-2 rounded-xl border p-3.5'
        >
          <div className='flex items-center justify-between'>
            <Skeleton className='h-4 w-32' />
            <Skeleton className='h-5 w-16 rounded-md' />
          </div>
          <div className='flex items-center justify-between gap-3'>
            <Skeleton className='h-7 w-44' />
            <Skeleton className='h-8 w-16' />
          </div>
          <Skeleton className='h-3 w-28' />
        </div>
      ))}
    </div>
  )
}

/** 手机每把密钥用两行展示身份、调用分组和金额，点名称查看详情。
 * @param props 当前页行模型、加载状态以及共享时钟。
 * @return 单列密钥卡片或加载、空列表提示。
 */
function ApiKeysMobileList({
  table,
  isLoading,
  now,
}: {
  table: TanstackTable<ApiKey>
  isLoading: boolean
  now: number
}) {
  const { t } = useTranslation()
  const rows = table.getRowModel().rows

  if (isLoading) return <ApiKeysMobileSkeleton />

  if (!rows.length) {
    return (
      <div className='rounded-lg border p-8'>
        <Empty className='border-none p-0'>
          <EmptyHeader>
            <EmptyMedia variant='icon'>
              <Database className='size-6' />
            </EmptyMedia>
            <EmptyTitle>{t('No API Keys Found')}</EmptyTitle>
            <EmptyDescription>
              {t(
                'No API keys available. Create your first API key to get started.'
              )}
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      </div>
    )
  }

  return (
    <div className='min-w-0 space-y-3'>
      {rows.some((row) => row.original.service_mode === 'retail') && (
        <p className='text-muted-foreground text-xs'>
          {t('Total usage')} · {t('Includes pending reservations')}
        </p>
      )}
      {rows.map((row) => {
        const apiKey = row.original
        const statusConfig = API_KEY_STATUSES[apiKey.status]
        const groupCell = row
          .getAllCells()
          .find((cell) => cell.column.id === 'group')
        return (
          <div
            key={row.id}
            className={cn(
              'border-border/60 bg-card grid min-w-0 grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 rounded-lg border px-3 py-1.5 text-xs',
              isDisabledApiKeyRow(apiKey) && DISABLED_ROW_MOBILE
            )}
          >
            <div className='flex min-w-0 items-center gap-1'>
              <ApiKeyDetails apiKey={apiKey} now={now} nameTrigger />
              {statusConfig && isDisabledApiKeyRow(apiKey) && (
                <StatusBadge
                  label={t(statusConfig.label)}
                  variant={statusConfig.variant}
                  copyable={false}
                  className='shrink-0'
                />
              )}
            </div>
            <div className='flex items-center justify-end gap-1 font-medium'>
              <span className='sr-only'>{t('Total usage')}</span>
              <ApiKeyUsedAmount apiKey={apiKey} />
              <DataTableRowActions row={row} compact />
            </div>
            <div className='max-w-full min-w-0 justify-self-start'>
              <span className='sr-only'>{t('Group')}</span>
              {groupCell &&
                flexRender(
                  groupCell.column.columnDef.cell,
                  groupCell.getContext()
                )}
            </div>
            <div className='max-w-[47vw] min-w-0 justify-self-end'>
              <ApiKeyCell apiKey={apiKey} />
            </div>
          </div>
        )
      })}
    </div>
  )
}

/** 显示桌面密钥账本或手机卡片，并共用筛选与分页状态。
 * @return 当前密钥列表。
 */
export function ApiKeysTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useApiKeys()
  const [now, setNow] = useState(() => Date.now())
  const columns = useApiKeysColumns(now)
  const identity = useAuthStore(
    (s) => `${s.auth.user?.id}:${s.auth.session?.sid}`
  )
  const [sorting, setSorting] = useState<SortingState>([])
  const sorted = sorting.length > 0

  useEffect(() => {
    const intervalId = window.setInterval(() => {
      setNow(Date.now())
    }, 30_000)

    return () => window.clearInterval(intervalId)
  }, [])

  const {
    globalFilter,
    onGlobalFilterChange,
    columnFilters,
    onColumnFiltersChange,
    pagination,
    onPaginationChange,
    ensurePageInRange,
  } = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPage: 1, defaultPageSize: 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      { columnId: 'status', searchKey: 'status', type: 'array' },
      { columnId: '_tokenSearch', searchKey: 'token', type: 'string' },
    ],
  })

  const {
    value: tokenFilter,
    inputValue: tokenFilterInput,
    setInputValue: setTokenFilterInput,
  } = useDebouncedColumnFilter({
    columnFilters,
    columnId: '_tokenSearch',
    onColumnFiltersChange,
  })
  const shouldSearch = Boolean(globalFilter?.trim() || tokenFilter.trim())

  // 默认仍按服务端分页。仅排序时读取当前筛选命中的完整脱敏列表，
  // 按原始数值排序后再分页；翻页、切换字段和方向共用同一份数据。
  const requestPage = sorted ? 1 : pagination.pageIndex + 1
  const requestSize = sorted ? 100 : pagination.pageSize
  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: [
      'keys',
      identity,
      sorted,
      requestPage,
      requestSize,
      globalFilter,
      tokenFilter,
      refreshTrigger,
    ],
    queryFn: async ({ signal }) => {
      const readPage = async (p: number) => {
        const result = shouldSearch
          ? await searchApiKeys(
              {
                keyword: globalFilter,
                token: tokenFilter,
                p,
                size: requestSize,
              },
              signal
            )
          : await getApiKeys({ p, size: requestSize }, signal)
        if (!result.success || !result.data) {
          throw createServerError(result, t(ERROR_MESSAGES.LOAD_FAILED))
        }
        return result.data
      }
      const first = await readPage(requestPage)
      if (!sorted || first.items.length >= first.total) return first
      const items = new Map(first.items.map((item) => [item.id, item]))
      // 顺序读页，避免一次启动大量请求。按首次总数限制次数，期间新增或删除不产生重复行。
      for (let page = 2; page <= Math.ceil(first.total / requestSize); page++) {
        const next = await readPage(page)
        next.items.forEach((item) => items.set(item.id, item))
        if (next.items.length < requestSize) break
      }
      return { ...first, items: [...items.values()], total: items.size }
    },
  })

  const apiKeys = data?.items || []

  const { table } = useDataTable({
    data: apiKeys,
    columns,
    enableRowSelection: true,
    getRowId: (row) => String(row.id),
    sorting,
    onSortingChange: (updater) => {
      setSorting(updater)
      if (pagination.pageIndex !== 0) {
        onPaginationChange({ ...pagination, pageIndex: 0 })
      }
    },
    autoResetPageIndex: false,
    columnFilters,
    columnVisibilityStorageKey: API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY,
    globalFilter,
    pagination,
    globalFilterFn: () => true,
    onPaginationChange,
    onGlobalFilterChange,
    onColumnFiltersChange,
    manualPagination: !sorted,
    totalCount: sorted ? undefined : data?.total || 0,
    ensurePageInRange,
  })

  if (error && !data) {
    return (
      <div role='alert' className='flex items-center gap-3 p-4'>
        {t(ERROR_MESSAGES.LOAD_FAILED)}
        <button
          type='button'
          className='underline'
          onClick={() => void refetch()}
        >
          {t('Retry')}
        </button>
      </div>
    )
  }
  return (
    <DataTablePage
      table={table}
      columns={columns}
      isLoading={isLoading}
      isFetching={isFetching}
      emptyTitle={t('No API Keys Found')}
      emptyDescription={t(
        'No API keys available. Create your first API key to get started.'
      )}
      skeletonKeyPrefix='api-keys-skeleton'
      // 表框保持全宽。数据列沿用列定义的宽度，宽屏余量留在操作按钮之后，
      // 避免浏览器把额外空间平均摊进字段之间。隐藏列后也沿用同一组宽度。
      colgroup={
        <colgroup>
          {table.getVisibleLeafColumns().map((column) => (
            <col
              key={column.id}
              style={
                column.id === 'actions'
                  ? undefined
                  : { width: column.getSize() }
              }
            />
          ))}
        </colgroup>
      }
      getColumnClassName={(id, kind) =>
        id === 'used_quota'
          ? cn(
              'text-end font-medium tabular-nums pe-3',
              kind === 'header' && '[&>div]:justify-end'
            )
          : undefined
      }
      toolbarProps={{
        searchPlaceholder: t('Filter by name...'),
        searchDebounceMs: 500,
        additionalSearch: (
          <Input
            placeholder={t('Filter by API key...')}
            aria-label={t('Filter by API key...')}
            value={tokenFilterInput}
            onChange={(e) => setTokenFilterInput(e.target.value)}
            className='w-full sm:w-50 lg:w-60'
          />
        ),
        filters: [
          {
            columnId: 'status',
            title: t('Status'),
            options: API_KEY_STATUS_OPTIONS,
            singleSelect: true,
          },
        ],
      }}
      mobile={
        <ApiKeysMobileList table={table} isLoading={isLoading} now={now} />
      }
      getRowClassName={(row) =>
        isDisabledApiKeyRow(row.original)
          ? DISABLED_ROW_DESKTOP
          : 'even:bg-muted/25'
      }
      bulkActions={<DataTableBulkActions table={table} />}
    />
  )
}
