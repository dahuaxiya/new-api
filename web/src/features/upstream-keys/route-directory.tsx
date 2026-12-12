import type { UseQueryResult } from '@tanstack/react-query'
import { Search } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
} from '@/components/ui/input-group'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import type { RetailBindingChannel } from '@/features/channels/retail-pricing-api'
import type {
  GroupReview,
  ReviewHandler,
} from '@/features/group-management/quote-coverage'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { credentialUses, routeReport, type Inventory } from './coverage'

/** 每条线路只计一次。同一模型在不同分组的出站映射和备用渠道可能不同，按商品分别保留。 */
function routeRows(data: Inventory, review?: GroupReview) {
  const channels = data.channels ?? []
  return channels.flatMap((row) => {
    if (review && !review.channels.includes(row.id)) return []
    const uses = credentialUses(data, row.id)
    const groups = uses.products.flatMap((product) => {
      // 跨页定位必须同时命中原商品、渠道和模型，不能用相似的展示名称代替。
      if (review && review.productId !== product.id) return []
      const models = routeReport(
        product,
        row.id,
        channels,
        data.targets
      ).filter((m) => !review || m.model === review.model)
      if (review && !models.length) return []
      return [{ product, models }]
    })
    if (review && !groups.length) return []
    // 已下架的商品留作追溯，不计入当前异常；停用的线路没有出站目标，不算映射故障。
    const active = groups
      .filter((g) => !g.product.withdrawn)
      .flatMap((g) => g.models)
    const issues = new Set(
      active.filter((m) => ['absent', 'mismatch', 'key'].includes(m.state))
    )
    const single = new Set(
      active.filter(
        (m) => m.state === 'matched' && !m.uncertain && !m.alternatives.length
      )
    )
    const siteName = channels.find((c) => c.id === row.site_id)?.name
    return [
      {
        row,
        siteName,
        groups,
        bindings: review ? [] : uses.bindings,
        issues,
        single,
      },
    ]
  })
}

/** 按线路排查缺价和备用覆盖。跳转时临时忽略旧筛选，返回全部后恢复手工查询。 */
export function RouteDirectory({
  query,
  channel,
  review,
  onReview,
  clearFocus,
  onChange,
}: {
  query: UseQueryResult<Inventory>
  channel?: number
  review?: GroupReview
  onReview?: ReviewHandler
  clearFocus: () => void
  onChange: (row: RetailBindingChannel) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [search, setSearch] = useState('')
  const [site, setSite] = useState('')
  const [scope, setScope] = useState('all')
  const data = query.data
  const rows = useMemo(
    () => (data ? routeRows(data, review) : []),
    [data, review]
  )
  if (query.isError) {
    return (
      <ErrorState
        title={t(getServerErrorMessage(query.error))}
        onRetry={() => void query.refetch()}
      />
    )
  }
  if (!data) return <p role='status'>{t('Loading...')}</p>
  const focused = !!review || !!channel
  const term = search.trim().toLowerCase()
  const sites = new Map(rows.map((r) => [r.row.site_id, r.siteName]))
  const scopes = [
    { id: 'all', label: t('All'), rows },
    {
      id: 'issues',
      label: t('Mapping issues'),
      rows: rows.filter((r) => r.issues.size),
    },
    {
      id: 'single',
      label: t('No matching backup'),
      rows: rows.filter((r) => r.single.size),
    },
    {
      id: 'enabled',
      label: t('Enabled'),
      rows: rows.filter((r) => r.row.status === 1),
    },
    {
      id: 'disabled',
      label: t('Disabled'),
      rows: rows.filter((r) => r.row.status !== 1),
    },
  ]
  const selected = scopes.find((s) => s.id === scope) ?? scopes[0]
  // 先收窄模型再匹配搜索词，避免从其他正常模型命中一条异常线路。
  const visible = focused
    ? rows.filter((r) => !channel || channel === r.row.id)
    : selected.rows.flatMap((item) => {
        const { row, siteName, bindings } = item
        if (site && String(row.site_id) !== site) return []
        const subset =
          scope === 'issues' || scope === 'single' ? item[scope] : undefined
        const matches = (value?: string) => value?.toLowerCase().includes(term)
        const routeMatch =
          !term ||
          [
            row.name,
            siteName,
            data.groups[row.id],
            `${t('Channel')} #${row.id}`,
            row.library_id ? `Key #${row.library_id}` : undefined,
          ].some(matches)
        const groups = item.groups.flatMap(({ product, models }) => {
          const match =
            routeMatch || [product.name, product.binding_group].some(matches)
          const hits = models.filter(
            (m) =>
              (!subset || subset.has(m)) &&
              (match || [m.model, m.expected, m.actual].some(matches))
          )
          if (!hits.length && (subset || !match)) return []
          return [{ product, models: hits }]
        })
        const links = subset
          ? []
          : bindings.filter(
              (b) =>
                routeMatch || [b.local_group, b.upstream_group].some(matches)
            )
        if (!groups.length && !links.length && !routeMatch) return []
        return [{ ...item, groups, bindings: links }]
      })
  const ids = new Set(data.channels?.map((c) => c.id))
  const missing = new Set(
    [
      ...Object.keys(data.groups ?? {}).map(Number),
      ...(data.bindings ?? []).map((b) => b.channel_id),
      ...(data.products ?? []).flatMap((p) => [
        p.rate_source_channel_id ?? 0,
        ...(p.routes ?? []).map((r) => r.channel_id),
      ]),
    ].filter((id) => id && !ids.has(id))
  )
  const status = {
    matched: t('Matched'),
    key: t('No usable Key'),
    unknown: t('Unknown'),
    absent: t('No active mapping'),
    disabled: t('Disabled'),
    mismatch: t('Mapping mismatch'),
  }
  const reset = (
    <Button
      variant='outline'
      size='sm'
      onClick={() => {
        if (focused) {
          clearFocus()
          return
        }
        setScope('all')
        setSite('')
        setSearch('')
      }}
    >
      {t('Clear filters')}
    </Button>
  )
  return (
    <div className='space-y-3'>
      {focused ? (
        <div className='bg-muted flex flex-wrap items-center justify-between gap-2 rounded-lg p-3 wrap-anywhere'>
          <strong>
            {review
              ? `${review.name} · ${review.model}`
              : `${t('Channel')} #${channel}`}
          </strong>
          <div className='flex flex-wrap gap-2'>
            {review && onReview && visible.length > 0 && (
              <>
                <Button
                  size='sm'
                  variant='outline'
                  onClick={() => onReview('pricing', review)}
                >
                  {t('Automatic pricing')}
                </Button>
                {data.bindings?.some(
                  (b) =>
                    b.local_group === review.binding &&
                    review.channels.includes(b.channel_id)
                ) && (
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() => onReview('routes', review)}
                  >
                    {t('Sync bindings')}
                  </Button>
                )}
              </>
            )}
            {reset}
          </div>
        </div>
      ) : (
        <div className='flex flex-wrap items-center gap-2'>
          <div
            className='me-auto flex flex-wrap gap-1.5'
            role='group'
            aria-label={t('Supply routes')}
          >
            <span className='text-muted-foreground self-center text-xs'>
              {t('Channels')}
            </span>
            {scopes.map((s) => (
              <Button
                key={s.id}
                size='sm'
                aria-pressed={selected === s}
                variant={selected === s ? 'default' : 'outline'}
                onClick={() => setScope(selected === s ? 'all' : s.id)}
              >
                {s.label} {formatNumber(s.rows.length, locale)}
              </Button>
            ))}
          </div>
          <NativeSelect
            aria-label={t('Upstream site')}
            className='max-w-48'
            value={site}
            onChange={(e) => setSite(e.target.value)}
          >
            <NativeSelectOption value=''>{t('All sites')}</NativeSelectOption>
            {[...sites].map(([id, name]) => (
              <NativeSelectOption key={id} value={id}>
                {name ?? `#${id}`}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <InputGroup className='w-full sm:w-60'>
            <InputGroupAddon>
              <Search aria-hidden />
            </InputGroupAddon>
            <InputGroupInput
              value={search}
              aria-label={t('Group, model, Key or channel')}
              placeholder={t('Group, model, Key or channel')}
              onChange={(e) => setSearch(e.target.value)}
            />
          </InputGroup>
          {!!visible.length && (term || site || scope !== 'all') && reset}
        </div>
      )}
      <p className='text-muted-foreground text-xs'>
        {t(
          'Coverage reflects configuration only. Upstream availability may vary.'
        )}
      </p>
      {!!missing.size && (
        <p className='text-destructive text-sm'>
          {t('Unavailable credential references')} ·{' '}
          {[...missing].map((id) => `#${id}`).join(', ')}
        </p>
      )}
      {!visible.length && (
        <EmptyState
          title={t('No matching channels')}
          action={focused ? undefined : reset}
        />
      )}
      <div className='divide-y rounded-xl border empty:hidden'>
        {visible.map(({ row, siteName, groups, bindings, issues, single }) => {
          const action = row.status === 1 ? t('Disable') : t('Enable')
          const cannotEnable =
            row.status !== 1 && (!row.has_key || !row.models?.trim())
          return (
            <article
              aria-label={`${t('Channel')} #${row.id}`}
              key={row.id}
              className='min-w-0 space-y-2 p-4 wrap-anywhere'
            >
              <div className='flex flex-wrap items-center gap-x-5 gap-y-2'>
                <div className='min-w-0 flex-auto'>
                  <strong>{row.name}</strong>{' '}
                  <span className='text-muted-foreground text-xs'>
                    {t('Channel')} #{row.id} ·{' '}
                    {t(row.status === 1 ? 'Enabled' : 'Disabled')}
                  </span>
                  <div className='text-muted-foreground text-xs'>
                    {row.id !== row.site_id &&
                      `${siteName ?? `#${row.site_id}`} · `}
                    {row.library_id
                      ? `${t('Inventory Key')} #${row.library_id}`
                      : t(
                          row.has_key ? 'Existing site Keys' : 'No usable Key'
                        )}{' '}
                    {row.library_id &&
                      !row.has_key &&
                      ` · ${t('No usable Key')} `}
                    · {data.groups[row.id] || t('Unassigned')}
                  </div>
                </div>
                <div className='flex flex-wrap items-center gap-3 text-xs'>
                  {!!issues.size && (
                    <span className='text-destructive'>
                      {t('Mapping issues')} ·{' '}
                      {formatNumber(issues.size, locale)} {t('models')}
                    </span>
                  )}
                  {!!single.size && (
                    <span>
                      {t('No matching backup')} ·{' '}
                      {formatNumber(single.size, locale)} {t('models')}
                    </span>
                  )}
                  {cannotEnable && row.has_key && (
                    <span>{t('No models configured')}</span>
                  )}
                  <Button
                    size='sm'
                    variant='outline'
                    aria-label={`${action} · ${t('Channel')} #${row.id}`}
                    disabled={query.isFetching || cannotEnable}
                    onClick={() => onChange(row)}
                  >
                    {action}
                  </Button>
                </div>
              </div>
              {groups.map(({ product, models }) => {
                const title = (
                  <>
                    {product.name}
                    {product.withdrawn && ` · ${t('Withdrawn')}`}
                    {product.rate_source_channel_id === row.id &&
                      ` · ${t('Selling multiplier source')}`}
                  </>
                )
                if (!models.length) {
                  return (
                    <div
                      key={product.id}
                      className='text-muted-foreground text-xs'
                    >
                      {title}
                    </div>
                  )
                }
                return (
                  <details
                    key={`${product.id}:${focused}:${scope}:${term}`}
                    open={
                      focused ||
                      !!term ||
                      scope === 'issues' ||
                      scope === 'single'
                    }
                    className='bg-muted/40 rounded-lg px-3 text-xs'
                  >
                    <summary className='cursor-pointer py-2'>
                      {title} · {t('Model')}{' '}
                      {formatNumber(models.length, locale)}
                    </summary>
                    <ul className='divide-y border-t'>
                      {models.map((m) => (
                        <li
                          key={m.model}
                          className='grid items-center gap-1 py-2 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)_minmax(0,1fr)]'
                        >
                          <span>
                            <b>{m.model}</b>
                            {m.expected !== m.model && ` → ${m.expected}`}
                          </span>
                          <span
                            className={
                              m.state === 'matched' || m.state === 'disabled'
                                ? 'text-muted-foreground'
                                : 'text-destructive'
                            }
                          >
                            {status[m.state]}
                            {m.state === 'mismatch' && (
                              <>
                                {' '}
                                · {t('Current')} <b>{m.actual}</b>
                              </>
                            )}
                          </span>
                          <span>
                            {m.uncertain && t('Backup status unknown')}
                            {!m.uncertain &&
                              (m.alternatives.length
                                ? `${t('Configured alternatives')} · ${m.alternatives.map((id) => `#${id}`).join(', ')}`
                                : t('No matching backup'))}
                          </span>
                        </li>
                      ))}
                    </ul>
                  </details>
                )
              })}
              {bindings.map((b) => (
                <div
                  key={b.local_group}
                  className='text-muted-foreground text-xs'
                >
                  {b.local_group} · {t('Supply binding')} · {b.upstream_group}
                </div>
              ))}
              {!groups.length && !bindings.length && (
                <span className='text-muted-foreground text-xs'>
                  {t('Unused')}
                </span>
              )}
            </article>
          )
        })}
      </div>
    </div>
  )
}
