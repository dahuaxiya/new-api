import type { ColumnDef } from '@tanstack/react-table'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTableColumnHeader,
  DataTablePagination,
  DataTableView,
  useDataTable,
} from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatLocalCurrencyAmount } from '@/lib/currency'
import { formatNumber } from '@/lib/format'

export type UsageCostRow = {
  product: string
  group: string
  model: string
  requests: number
  input: number
  cached: number
  output: number
  sales: string
  confirmed?: number
  cost?: string | null
  profit?: string | null
}

/** 金额用收据的人民币单位，不跟随站点的美元汇率二次换算。
 * @param props 一次查询的全部汇总行及展示视角，未返回时显示骨架。
 * @return 先按真实数值排序再分页的汇总表，未知金额和零分母始终显示为缺失。
 */
export function UsageCostTable(props: {
  rows?: UsageCostRow[]
  business: boolean
  onFilter: (field: 'model' | 'group', value: string) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const data = useMemo(() => props.rows ?? [], [props.rows])
  const onFilter = props.onFilter
  const columns = useMemo<ColumnDef<UsageCostRow>[]>(() => {
    /** 金额和百分比只在渲染时格式化，不能让带币种符号的字符串参与排序。
     * @param id 稳定列标识，不随语言变化。
     * @param title 当前语言的表头。
     * @param read 读取可比较的原始值；尚不能核算的值返回 undefined。
     * @param kind 展示单位。
     * @return 使用项目通用单击排序表头的列定义。
     */
    function column(
      id: string,
      title: string,
      read: (row: UsageCostRow) => string | number | undefined,
      kind: 'text' | 'number' | 'percent' | 'money' = 'number'
    ): ColumnDef<UsageCostRow> {
      return {
        id,
        accessorFn: read,
        sortingFn: kind === 'text' ? 'alphanumeric' : 'basic',
        sortUndefined: 'last',
        meta: { directSort: true },
        header: ({ column }) => (
          <DataTableColumnHeader column={column} title={title} />
        ),
        cell: ({ getValue }) => {
          const value = getValue<string | number | undefined>()
          if (value === undefined) return '—'
          if (typeof value === 'string') {
            if (!value || (id !== 'group' && id !== 'model')) {
              return value || '—'
            }
            return (
              <Button
                type='button'
                variant='link'
                className='h-auto p-0'
                title={`${t('Search')}: ${title} · ${value}`}
                onClick={() => onFilter(id, value)}
              >
                {value}
              </Button>
            )
          }
          if (kind === 'percent') return `${formatNumber(value * 100, locale)}%`
          if (kind === 'money') {
            return `¥${formatLocalCurrencyAmount(value, {
              locale,
              showSymbol: false,
              abbreviate: false,
              digitsLarge: 6,
              digitsSmall: 6,
            })}`
          }
          return formatNumber(value, locale)
        },
      }
    }
    const shared = [
      column('group', t('Group'), (row) => row.group, 'text'),
      column('model', t('Model'), (row) => row.model, 'text'),
      column('requests', t('Requests'), (row) => row.requests),
    ]
    if (props.business) {
      return [
        ...shared,
        column(
          'sales',
          t('Sales revenue'),
          (row) => Number(row.sales),
          'money'
        ),
        column(
          'coverage',
          t('Cost coverage'),
          (row) =>
            row.confirmed == null ? undefined : row.confirmed / row.requests,
          'percent'
        ),
        column(
          'cost',
          t('Procurement cost'),
          (row) => (row.cost == null ? undefined : Number(row.cost)),
          'money'
        ),
        column(
          'profit',
          t('Gross profit'),
          (row) => (row.profit == null ? undefined : Number(row.profit)),
          'money'
        ),
        column(
          'margin',
          t('Gross margin'),
          (row) => {
            if (row.profit == null || Number(row.sales) === 0) return undefined
            return Number(row.profit) / Number(row.sales)
          },
          'percent'
        ),
      ]
    }
    return [
      ...shared,
      column(
        'unit',
        t('Per 1M input'),
        (row) =>
          row.input ? (Number(row.sales) * 1e6) / row.input : undefined,
        'money'
      ),
      column(
        'hit',
        t('Cache hit rate'),
        (row) => (row.input ? row.cached / row.input : undefined),
        'percent'
      ),
      column('sales', t('Total charged'), (row) => Number(row.sales), 'money'),
      column('input', t('Input tokens'), (row) => row.input),
      column('cached', t('Cache read'), (row) => row.cached),
      column('output', t('Output tokens'), (row) => row.output),
    ]
  }, [locale, props.business, onFilter, t])
  const { table } = useDataTable({
    columns,
    data,
    initialSorting: [
      { id: 'group', desc: false },
      { id: 'model', desc: false },
    ],
    autoResetPageIndex: false,
    // 轮询时保留当前页；若旧记录移出时间窗口导致末页消失，回到最后一个有效页。
    ensurePageInRange: (pages) => {
      if (table.getState().pagination.pageIndex >= Math.max(pages, 1)) {
        table.setPageIndex(Math.max(0, pages - 1))
      }
    },
    getRowId: (row) => JSON.stringify([row.product, row.model]),
  })
  return (
    <div className='min-w-0 space-y-3'>
      <DataTableView
        table={table}
        isLoading={!props.rows}
        emptyTitle={t('No results found')}
        tableClassName='whitespace-nowrap tabular-nums'
        tableContainerClassName='overflow-x-auto'
      />
      {data.length > 0 && <DataTablePagination table={table} compact />}
    </div>
  )
}
