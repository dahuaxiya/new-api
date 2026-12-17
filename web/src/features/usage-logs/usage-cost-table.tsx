import type { ColumnDef } from '@tanstack/react-table'
import { ArrowDown, ArrowUp, Box } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTableColumnHeader,
  DataTablePagination,
  DataTableView,
  MobileCardList,
  useDataTable,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { RetailGroupIcon } from '@/features/keys/components/retail-key-group-cell'
import { useIsMobile } from '@/hooks/use-mobile'
import { toIntlLocale } from '@/i18n/languages'
import { formatLocalCurrencyAmount } from '@/lib/currency'
import { formatNumber } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import { cn } from '@/lib/utils'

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

/** 成本表和下拉候选共用品牌图标，名称仍是唯一的筛选值和读屏文本。
 * @param props 历史账单中的维度及原始名称，不依赖当前在售目录。
 * @return 带装饰性图标的名称，未知品牌使用通用分组或模型图标。
 */
export function UsageCostLabel(props: {
  field: 'group' | 'model'
  name: string
}) {
  // 历史分组可能包含多个厂商，不能拿当前行的模型推断整个分组的品牌。
  const provider =
    props.field === 'model' ? resolveModelProvider(props.name) : null
  return (
    <>
      {props.field === 'group' && (
        <RetailGroupIcon product={{ name: props.name, models: [] }} />
      )}
      {props.field === 'model' && (
        <span
          aria-hidden='true'
          title={provider?.label ?? provider?.name}
          className='text-foreground inline-flex size-4 shrink-0 items-center justify-center'
        >
          {provider ? (
            getLobeIcon(provider.icon, 16)
          ) : (
            <Box className='text-muted-foreground size-4' />
          )}
        </span>
      )}
      <span className='min-w-0 [overflow-wrap:anywhere]'>{props.name}</span>
    </>
  )
}

/**
 * 使用同一批汇总行生成指标，保证页面顶部和明细表使用同一统计口径。
 * @param props 当前筛选后的汇总行和账单视角。
 * @return 展示请求量、实扣金额、缓存命中率或经营指标的概览。
 */
export function UsageCostSummary(props: {
  rows?: UsageCostRow[]
  business: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const summary = useMemo(() => {
    const result = {
      requests: 0,
      input: 0,
      cached: 0,
      sales: 0,
      cost: 0,
      profit: 0,
      complete: true,
    }
    for (const row of props.rows ?? []) {
      result.requests += row.requests
      result.input += row.input
      result.cached += row.cached
      result.sales += Number(row.sales)
      if (row.cost == null || row.profit == null) {
        result.complete = false
      } else {
        result.cost += Number(row.cost)
        result.profit += Number(row.profit)
      }
    }
    return result
  }, [props.rows])
  if (!props.rows?.length) return null
  const hitRate = summary.input ? summary.cached / summary.input : 0
  const money = `¥${formatLocalCurrencyAmount(summary.sales, {
    locale,
    showSymbol: false,
    abbreviate: false,
    digitsLarge: 6,
    digitsSmall: 6,
  })}`
  const businessMoney = (amount: number) =>
    summary.complete
      ? `¥${formatLocalCurrencyAmount(amount, {
          locale,
          showSymbol: false,
          abbreviate: false,
          digitsLarge: 6,
          digitsSmall: 6,
        })}`
      : '—'
  /** 数字在窄屏单独占一行，保留账单的小数精度和完整单位。 */
  const metric = (label: string, value: string, tone: string) => (
    <div className='flex min-w-0 flex-col gap-1 px-3 py-2.5 sm:px-4'>
      <span className='text-muted-foreground flex items-center gap-1.5 text-xs'>
        <span aria-hidden className={cn('h-3 w-0.5 rounded-full', tone)} />
        {label}
      </span>
      <span className='text-foreground text-base font-semibold tracking-tight [overflow-wrap:anywhere] tabular-nums sm:text-lg'>
        {value}
      </span>
    </div>
  )
  return (
    <section
      className='bg-card overflow-hidden rounded-lg border'
      aria-label={t('Usage costs')}
    >
      <div className='bg-border *:bg-card grid grid-cols-2 gap-px md:grid-cols-4'>
        {metric(
          t('Requests'),
          formatNumber(summary.requests, locale),
          'bg-muted-foreground'
        )}
        {metric(
          props.business ? t('Sales revenue') : t('Total charged'),
          money,
          'bg-chart-1'
        )}
        {metric(
          props.business ? t('Procurement cost') : t('Cache hit rate'),
          props.business
            ? businessMoney(summary.cost)
            : `${formatNumber(hitRate * 100, locale)}%`,
          'bg-chart-2'
        )}
        {metric(
          props.business ? t('Gross profit') : t('Input tokens'),
          props.business
            ? businessMoney(summary.profit)
            : formatNumber(summary.input, locale),
          'bg-chart-3'
        )}
      </div>
    </section>
  )
}

/** 金额用收据的人民币单位，不跟随站点的美元汇率二次换算。
 * @param props 一次查询的全部汇总行及展示视角，未返回时显示骨架。
 * @return 桌面表格与手机卡片共用排序和分页，未知金额和零分母始终显示为缺失。
 */
export function UsageCostTable(props: {
  rows?: UsageCostRow[]
  business: boolean
  onFilter: (field: 'model' | 'group', value: string) => void
}) {
  const { t, i18n } = useTranslation()
  const mobile = useIsMobile()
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
        meta: { directSort: true, label: title, mobileTitle: id === 'model' },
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
                className='text-foreground hover:text-primary h-auto max-w-full justify-start p-0 text-left whitespace-normal md:whitespace-nowrap'
                title={`${t('Search')}: ${title} · ${value}`}
                onClick={() => onFilter(id, value)}
              >
                <UsageCostLabel field={id} name={value} />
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
  // 空提示不能放进横向滚动的表格，否则居中点会落在手机视口以外。
  if (props.rows?.length === 0) {
    return (
      <EmptyState bordered className='min-h-40' title={t('No results found')} />
    )
  }
  const sort = table.getState().sorting[0]
  return (
    <div className='min-w-0 space-y-3'>
      {mobile ? (
        <>
          {data.length > 0 && (
            <div className='text-muted-foreground flex items-center gap-2 text-xs'>
              {t('Sort')}
              <NativeSelect
                aria-label={t('Sort')}
                className='text-foreground min-w-0 flex-1'
                value={sort?.id ?? 'group'}
                onChange={(event) => {
                  table.setSorting([{ id: event.target.value, desc: false }])
                  table.firstPage()
                }}
              >
                {table.getVisibleLeafColumns().map((item) => (
                  <NativeSelectOption key={item.id} value={item.id}>
                    {item.columnDef.meta?.label}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
              <Button
                type='button'
                variant='outline'
                onClick={() => {
                  table.setSorting([
                    { id: sort?.id ?? 'group', desc: !sort?.desc },
                  ])
                  table.firstPage()
                }}
              >
                {sort?.desc ? (
                  <ArrowDown aria-hidden />
                ) : (
                  <ArrowUp aria-hidden />
                )}
                {sort?.desc ? t('Descending') : t('Ascending')}
              </Button>
            </div>
          )}
          <MobileCardList
            table={table}
            isLoading={!props.rows}
            getRowClassName={() => 'bg-card tabular-nums'}
          />
        </>
      ) : (
        <DataTableView
          table={table}
          isLoading={!props.rows}
          emptyTitle={t('No results found')}
          tableClassName='whitespace-nowrap tabular-nums'
          tableContainerClassName='overflow-x-auto'
          containerClassName='[--table-header:var(--muted)] [--table-row:var(--card)]'
        />
      )}
      {data.length > 0 && <DataTablePagination table={table} compact />}
    </div>
  )
}
