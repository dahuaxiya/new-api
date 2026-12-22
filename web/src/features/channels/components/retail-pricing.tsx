import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { RefreshCw, Settings2 } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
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
import { refreshRetailCatalogs } from '@/features/channels/retail-catalog-cache'
import type { GroupReview } from '@/features/group-management/quote-coverage'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  generateRetailOfficialDraft,
  getRetailPricing,
  importRetailRates,
  previewRetailPricing,
  publishRetailPricing,
  saveModelPrice,
  savePriceThreshold,
  money,
  type RetailPrices,
  syncOfficialPrices,
  retailPricingDraftSchema,
  type RetailPriceBook,
  type RetailPricePreview,
  type RetailPricingState,
  type RetailOfficialDraft,
  type OfficialPriceCheck,
} from '../retail-pricing-api'
import { ModelTariffs, RetailGroupBindings } from './retail-group-bindings'
import { RetailSupplies } from './retail-supplies'

/** 分组页的倍率和同步配置。两种保存独立校验版本，切换视图保留尚未提交的价表草稿。
 * @return 供货绑定、倍率跟随及正式价表编辑区；只由中转站超级管理员挂载。
 */
export function RetailPricing(
  props: {
    review?: GroupReview
    onClearReview?: () => void
    section?: 'pricing' | 'routes'
    onSectionChange?: (section: 'pricing' | 'routes') => void
  } = {}
) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const [draftBase, setDraftBase] = useState<RetailPricingState | null>(null)
  const [discard, setDiscard] = useState(false)
  const [reload, setReload] = useState(0)
  const [staleDraft, setStaleDraft] = useState(false)
  const identity = useAuthStore(
    (s) => `${s.auth.user?.id}:${s.auth.session?.sid}`
  )
  const query = useQuery({
    queryKey: ['retail-pricing', identity],
    queryFn: ({ signal }) => getRetailPricing(signal),
    refetchInterval: ({ state }) => {
      const status = state.data?.official_price_task?.status
      return !state.error && (status === 'pending' || status === 'running')
        ? 2000
        : false
    },
    retry: false,
  })
  /** 价表与绑定共享版本，发布后同时刷新广场、模型管理和限额，不覆盖未保存的草稿。 */
  function invalidateCatalog() {
    void refreshRetailCatalogs(client)
    for (const key of ['pricing', 'retail-key-library', 'upstream-keys']) {
      void client.invalidateQueries({ queryKey: [key] })
    }
  }
  const editorState = draftBase ?? query.data
  /** 单项改价保留整表草稿；版本变化时旧草稿只能显式重载。 */
  async function refreshPublished() {
    invalidateCatalog()
    await Promise.all([
      query.refetch(),
      client.invalidateQueries({
        queryKey: ['retail-group-bindings', identity],
      }),
    ])
  }
  /** 仅在用户确认并读取成功后丢弃旧草稿。同版重读也需要清除表单与预览。 */
  async function reloadPricing() {
    const refreshed = await query.refetch()
    if (refreshed.isSuccess) {
      setStaleDraft(false)
      setDraftBase(null)
      setReload((n) => n + 1)
    }
    setDiscard(false)
  }
  const needsRefresh =
    staleDraft ||
    query.isError ||
    (!!draftBase && draftBase.version !== query.data?.version)
  return (
    <section aria-label={t('Rates and sync')} className='gm-rates min-w-0'>
      <Tabs
        // 工作区会保留已访问页签。用当前路由控制选中项，避免再次跳转时仍停在旧页。
        value={props.section}
        defaultValue={props.section ? undefined : 'routes'}
        onValueChange={(value) =>
          props.onSectionChange?.(value === 'pricing' ? 'pricing' : 'routes')
        }
        className='space-y-3'
      >
        <TabsList>
          <TabsTrigger value='routes'>{t('Sync bindings')}</TabsTrigger>
          <TabsTrigger value='pricing'>{t('Automatic pricing')}</TabsTrigger>
        </TabsList>
        {props.review && (
          <div className='bg-muted flex flex-wrap items-center justify-between gap-2 rounded-lg px-3 py-2 text-sm wrap-anywhere'>
            <strong>
              {props.review.name} · {props.review.model}
            </strong>
            <Button size='sm' variant='outline' onClick={props.onClearReview}>
              {t('Clear filters')}
            </Button>
          </div>
        )}
        {/* Keep both drafts mounted when switching views; only explicit saves write changes. */}
        <TabsContent
          value='routes'
          keepMounted
          className='space-y-3 data-hidden:hidden'
        >
          <RetailGroupBindings
            review={props.review}
            key={identity}
            identity={identity}
            onSaved={() => {
              invalidateCatalog()
              // 目录与编辑器共享正式价表。保留正在编辑的草稿，仍须让目录读取已发布版本。
              void client.invalidateQueries({
                queryKey: ['retail-supplies', identity],
              })
              // A binding is saved independently; never erase an unsaved tariff draft.
              void query.refetch()
              if (draftBase) {
                // Keep local catalog edits, but block previews/publication with old economics.
                // A deliberate refresh reloads the complete committed version atomically.
                setStaleDraft(true)
                toast.info(
                  t(
                    'Bindings saved. Refresh pricing before publishing the existing draft.'
                  )
                )
              }
            }}
          />
          <RetailSupplies readOnly />
        </TabsContent>
        <TabsContent
          value='pricing'
          keepMounted
          className='space-y-4 data-hidden:hidden'
        >
          {query.isPending && <LoadingState inline message={t('Loading...')} />}
          {query.isError && (
            <ErrorState
              title={t('Unable to load retail pricing')}
              onRetry={() => void query.refetch()}
            />
          )}
          {editorState && (draftBase || !query.isError) && (
            <>
              {query.data && !query.isError && (
                <PriceBookDirectory
                  key={identity}
                  onSaved={refreshPublished}
                  state={query.data}
                  target={props.review}
                  refreshing={query.isFetching}
                  refresh={() =>
                    draftBase ? setDiscard(true) : void reloadPricing()
                  }
                />
              )}
              <ConfirmDialog
                open={discard}
                onOpenChange={setDiscard}
                title={t('Refresh')}
                desc={t('Reloading will discard unsaved changes.')}
                confirmText={t('Discard changes')}
                destructive
                isLoading={query.isFetching}
                handleConfirm={() => void reloadPricing()}
              />
              <details className='space-y-3'>
                <summary className='cursor-pointer text-sm'>
                  {t('Manual price book settings')}
                </summary>
                <RetailPricingEditor
                  key={`${identity}:${editorState.version}:${reload}`}
                  state={editorState}
                  staleDraft={needsRefresh}
                  onSaved={() => {
                    invalidateCatalog()
                    setDraftBase(null)
                    setStaleDraft(false)
                    void query.refetch()
                    void client.invalidateQueries({
                      queryKey: ['retail-group-bindings', identity],
                    })
                  }}
                  onDirtyChange={setDraftBase}
                />
              </details>
            </>
          )}
        </TabsContent>
      </Tabs>
    </section>
  )
}

/** 从正式价表反查每个模型覆盖的分组。只说明基础有效期，实际能否报价以分组目录为准。
 * @param props 正式版本、异常跳转目标和显式刷新操作。
 * @return 可搜索的模型基价目录，不读取正在编辑的 JSON。
 */
function PriceBookDirectory(props: {
  onSaved: () => Promise<void>
  state: RetailPricingState
  target?: GroupReview
  refreshing: boolean
  refresh: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [term, setTerm] = useState('')
  const [scope, setScope] = useState<'expired' | 'pending' | 'manual' | 'all'>(
    'all'
  )
  const [selected, setSelected] = useState<PriceSelection | null>(null)
  const [limit, setLimit] = useState<{ value: string; version: number } | null>(
    null
  )
  const { book, server_time: now } = props.state
  const task = props.state.official_price_task
  const onSaved = props.onSaved
  const running = task?.status === 'pending' || task?.status === 'running'
  const client = useQueryClient()
  const watched = useRef<string | null>(null)
  const threshold = (book.official_price_review_threshold_bps || 1000) / 100
  const sync = useMutation({
    mutationFn: syncOfficialPrices,
    onSuccess: async (id) => {
      watched.current = id
      await client.invalidateQueries({ queryKey: ['retail-pricing'] })
    },
    onError: (error) => handleServerError(error),
  })
  // 同步可能在第一次回读前完成。仅在看到已完成的任务后刷新所有报价消费者。
  useEffect(() => {
    if (running && task) watched.current = task.id
    if (!running && task && watched.current === task.id) {
      watched.current = null
      void onSaved()
    }
  }, [task, running, onSaved])
  const policy = useMutation({
    mutationFn: (input: { version: number; value: string }) =>
      savePriceThreshold(input.version, Math.round(Number(input.value) * 100)),
    onSuccess: async () => {
      setLimit(null)
      await props.onSaved()
    },
    onError: (error) => handleServerError(error),
  })
  const choices = props.state.model_tariff_choices?.filter(
    (row) =>
      !props.target ||
      (row.model === props.target.model &&
        row.product_name === props.target.name)
  )
  const consumers = new Map<string, string[]>()
  for (const p of book.products) {
    // 同一分组的主备线路只计一次；保留受限分组和已下架配置，方便判断改价影响。
    for (const id of new Set(p.routes.flatMap((r) => Object.keys(r.models)))) {
      let suffix = p.public ? '' : t('Restricted access')
      if (p.withdrawn) suffix = t('Withdrawn')
      const names = consumers.get(id) ?? []
      names.push(suffix ? `${p.name} (${suffix})` : p.name)
      consumers.set(id, names)
    }
  }
  const search = term.trim().toLowerCase()
  const rows = book.models.map((m) => ({
    model: m,
    groups: consumers.get(m.id) ?? [],
    expired: m.price_mode !== 'upstream' && m.valid_until <= now,
    check: book.official_price_checks?.[m.id],
  }))
  // 按服务端时钟提示全局基价。线路单价独立按分钟续期，不参与 48 小时计数。
  const expiring = rows.filter(
    ({ model, expired }) =>
      model.price_mode !== 'upstream' &&
      !expired &&
      model.valid_until <= now + 48 * 3600
  )
  const matching = rows.filter(({ model, groups, expired, check }) =>
    props.target
      ? model.id === props.target.model
      : (scope !== 'expired' || expired) &&
        (scope !== 'manual' ||
          expired ||
          (model.price_mode !== 'official' &&
            model.price_mode !== 'upstream')) &&
        (scope !== 'pending' || check?.pending) &&
        [model.id, model.official_model, ...groups].some((v) =>
          v?.toLowerCase().includes(search)
        )
  )
  return (
    <section className='space-y-3 rounded-xl border p-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='font-semibold'>
          {t('Base Price')} · {t('Price version')} {props.state.version}
        </h3>
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            size='sm'
            variant='outline'
            disabled={!props.state.version}
            onClick={() =>
              setLimit({
                version: props.state.version,
                value: String(threshold),
              })
            }
          >
            <Settings2 />
            {t('Review threshold')} · {threshold}%
          </Button>
          <Button
            size='sm'
            variant='outline'
            disabled={props.refreshing}
            onClick={props.refresh}
          >
            {t('Refresh')}
          </Button>
          <Button
            size='sm'
            disabled={!book.enabled || running || sync.isPending}
            onClick={() => sync.mutate()}
          >
            <RefreshCw className={running ? 'animate-spin' : ''} />
            {running || sync.isPending
              ? t('Syncing...')
              : t('Sync official prices')}
          </Button>
        </div>
      </div>
      {limit && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !policy.isPending) setLimit(null)
          }}
          title={t('Review threshold')}
          desc={t(
            'If any price changes by more than this percentage, the next sync requires approval.'
          )}
          disabled={
            limit.version !== props.state.version ||
            !/^\d{1,3}(\.\d{1,2})?$/.test(limit.value) ||
            Number(limit.value) < 0.01 ||
            Number(limit.value) > 100
          }
          isLoading={policy.isPending}
          handleConfirm={() => policy.mutate(limit)}
          confirmText={t('Save')}
        >
          <Label htmlFor='price-threshold'>
            {t('Review threshold')} (0.01% – 100%)
          </Label>
          <Input
            id='price-threshold'
            inputMode='decimal'
            value={limit.value}
            onChange={(e) => setLimit({ ...limit, value: e.target.value })}
          />
          {limit.version !== props.state.version && (
            <p role='alert'>{t('Prices changed. Reopen to review.')}</p>
          )}
        </ConfirmDialog>
      )}
      <p className='text-muted-foreground text-sm' role='status'>
        {t('Following official prices for {{count}} of {{total}} models', {
          count: rows.filter(
            (r) =>
              r.model.price_mode === 'official' && r.model.valid_until > now
          ).length,
          total: rows.length,
        })}
        {' · '}
        {book.enabled ? t('Every 6 hours') : t('Automatic sync paused')}
        {task && !running && (
          <>
            {' · '}
            {formatTimestampToDate(task.updated_at)}{' '}
            {task.status === 'failed' ? (
              <span className='text-destructive'>
                {task.reason === 'source_unavailable' ||
                task.reason === 'parse_failed' ? (
                  <CheckReason reason={task.reason} />
                ) : (
                  t('Sync failed')
                )}
              </span>
            ) : (
              t('Sync completed')
            )}
            {task.counts && (
              <>
                {' '}
                · {t('Verified')} {task.counts.verified} · {t('Needs review')}{' '}
                {task.counts.pending} · {t('Manual')} {task.counts.manual} ·{' '}
                {t('Unverified')} {task.counts.unverified}
              </>
            )}
          </>
        )}
      </p>
      {expiring.length > 0 && (
        <div
          role='alert'
          className='rounded-md border border-amber-500 p-3 text-sm wrap-anywhere'
        >
          <strong>{t('Base prices expiring within 48 hours')}</strong>
          <p>{t('Route-specific supplier prices renew separately.')}</p>
          {expiring.map(({ model }) => (
            <div key={model.id}>
              {model.id} · {formatTimestampToDate(model.valid_until)}
            </div>
          ))}
        </div>
      )}
      {!props.target && (
        <div className='flex flex-wrap items-center gap-2'>
          <Input
            className='max-w-xs'
            type='search'
            aria-label={t('Search models')}
            placeholder={t('Group, model or official model')}
            value={term}
            onChange={(e) => setTerm(e.target.value)}
          />
          <Button
            variant={scope === 'expired' ? 'default' : 'outline'}
            aria-pressed={scope === 'expired'}
            onClick={() => setScope(scope === 'expired' ? 'all' : 'expired')}
          >
            {t('Base price expired')} ·{' '}
            {formatNumber(rows.filter((r) => r.expired).length, locale)}
          </Button>
          <Button
            variant={scope === 'pending' ? 'default' : 'outline'}
            aria-pressed={scope === 'pending'}
            onClick={() => setScope(scope === 'pending' ? 'all' : 'pending')}
          >
            {t('Needs review')} ·{' '}
            {formatNumber(rows.filter((r) => r.check?.pending).length, locale)}
          </Button>
          <Button
            variant={scope === 'manual' ? 'default' : 'outline'}
            aria-pressed={scope === 'manual'}
            onClick={() => setScope(scope === 'manual' ? 'all' : 'manual')}
          >
            {t('Models outside automatic pricing')}
          </Button>
        </div>
      )}
      <StaticDataTable
        className='max-h-[45vh] overflow-auto'
        tableProps={{ 'aria-label': t('Model prices') }}
        data={matching}
        getRowKey={(r) => r.model.id}
        emptyContent={t('No results found')}
        columns={[
          {
            id: 'model',
            header: t('Model'),
            cell: ({ model }) => (
              <div className='max-w-72 font-medium wrap-anywhere whitespace-normal'>
                {model.id}
                {model.official_model !== model.id && (
                  <small className='text-muted-foreground block'>
                    {model.official_model}
                  </small>
                )}
              </div>
            ),
          },
          {
            id: 'source',
            header: t('Price source'),
            cell: ({ model, check }) => {
              let source = t('Unverified')
              if (model.price_mode === 'official') source = t('Official')
              if (model.price_mode === 'manual') source = t('Manual')
              if (model.price_mode === 'upstream') {
                source = t('Upstream price sync')
              }
              return (
                <div className='space-y-1'>
                  <span>{source}</span>
                  {check?.pending && (
                    <Badge variant='warning'>
                      {t('Needs review')} ·{' '}
                      {((check.change_bps ?? 0) / 100).toFixed(2)}%
                    </Badge>
                  )}
                  {check?.reason &&
                    !check.pending &&
                    model.price_mode !== 'manual' &&
                    model.price_mode !== 'upstream' && (
                      <small className='text-muted-foreground block'>
                        <CheckReason reason={check.reason} />
                      </small>
                    )}
                  {check?.checked_at && (
                    <small className='text-muted-foreground block'>
                      {t('Last checked')} ·{' '}
                      {formatTimestampToDate(check.checked_at)}
                    </small>
                  )}
                </div>
              )
            },
          },
          {
            id: 'expiry',
            header: t('Expires at'),
            // 同名模型按线路分别续期，不能展示首次发现时的时间或编辑为全局单价。
            cell: ({ model, expired }) =>
              model.price_mode === 'upstream' ? (
                '—'
              ) : (
                <span className={expired ? 'text-destructive' : ''}>
                  {expired && `${t('Expired')} · `}
                  {formatTimestampToDate(model.valid_until)}
                </span>
              ),
          },
          {
            id: 'groups',
            header: t('Call group'),
            cell: ({ groups }) => (
              <div className='max-w-md wrap-anywhere whitespace-normal'>
                {groups.join(', ') || '—'}
              </div>
            ),
          },
          {
            id: 'actions',
            header: t('Actions'),
            cell: ({ model, check }) =>
              model.price_mode === 'upstream' ? (
                '—'
              ) : (
                <Button
                  size='sm'
                  variant='outline'
                  onClick={() =>
                    setSelected({ model, check, version: props.state.version })
                  }
                >
                  {check?.pending ? t('Review price') : t('Edit price')}
                </Button>
              ),
          },
        ]}
      />
      {!!choices?.length && (
        <ModelTariffs
          state={{ ...props.state, model_tariff_choices: choices }}
          tariffs={book.xing_model_tariffs}
          onSaved={props.onSaved}
        />
      )}
      {selected && (
        <PriceReviewDialog
          state={props.state}
          selected={selected}
          onClose={() => setSelected(null)}
          onSaved={() => {
            setSelected(null)
            void props.onSaved()
          }}
        />
      )}
    </section>
  )
}

type PriceSelection = {
  model: RetailPriceBook['models'][number]
  check?: OfficialPriceCheck
  version: number
}

/** 只显示已知的核验结论，避免直接展示上游报错或内部状态码。 */
function CheckReason({ reason }: { reason?: string }) {
  const { t } = useTranslation()
  switch (reason) {
    case 'parse_failed':
      return t('Price table could not be parsed')
    case 'unsupported_billing':
      return t('Unsupported or ambiguous billing rule')
    case 'source_unavailable':
      return t('Official source unavailable')
    case 'source_mismatch':
      return t('Model or pricing source does not match')
    case 'missing':
      return t('No matching official price')
    case 'structure_changed':
      return t('Price tiers or billable items changed')
    case 'promotion_ended':
      return t('Promotional price expired')
    case 'unverified':
      return t('First price change requires review')
    default:
      return t('No current official observation')
  }
}

/** 固定打开时的版本和官网观测，刷新发现基准已变化时禁止提交旧确认。 */
function PriceReviewDialog(props: {
  state: RetailPricingState
  selected: PriceSelection
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const { model, check, version } = props.selected
  const latest = props.state.book.official_price_checks?.[model.id]
  const candidate =
    !!check?.latest_verified_at &&
    !!check.latest_tiers?.length &&
    (check.pending || check.reason === 'manual') &&
    (check.latest_valid_until ?? 0) > props.state.server_time
  const [mode, setMode] = useState<'official' | 'manual'>(
    candidate ? 'official' : 'manual'
  )
  const [days, setDays] = useState('30')
  const [tiers, setTiers] = useState(model.tiers ?? [])
  const [video, setVideo] = useState(model.video?.prices ?? {})
  const [saving, setSaving] = useState(false)
  const manual = mode === 'manual'
  const stale =
    version !== props.state.version ||
    (!manual &&
      (latest?.latest_verified_at !== check?.latest_verified_at ||
        JSON.stringify(latest?.latest_tiers) !==
          JSON.stringify(check?.latest_tiers)))
  const fields: Record<keyof RetailPrices, string> = {
    input: t('Input'),
    output: t('Output'),
    cache_read: t('Cache read'),
    cache_write: t('Cache write'),
    cache_write_1h: t('Cache write (1h)'),
  }
  const keys = Object.keys(fields) as Array<keyof RetailPrices>
  const invalid =
    !/^\d{1,3}$/.test(days) ||
    Number(days) < 1 ||
    Number(days) > 365 ||
    Object.values(video).some(
      (v) => !money.safeParse(v).success || Number(v) <= 0
    ) ||
    tiers.some((tier, i) =>
      keys.some(
        (k) =>
          !money.safeParse(tier.prices[k]).success ||
          (Number(tier.prices[k]) === 0 &&
            Number(model.tiers[i].prices[k]) !== 0)
      )
    )
  const overrides = props.state.model_tariff_choices?.filter(
    (row) => row.enabled && row.model === model.id
  )
  /** 仅提交所选模式的值；不允许自定义官网价格、阶梯边界或有效期。 */
  async function save() {
    setSaving(true)
    try {
      if (mode === 'official') {
        if (!candidate || !check?.latest_verified_at) return
        await saveModelPrice({
          expected_version: version,
          model: model.id,
          mode,
          observed_at: check.latest_verified_at,
          tiers: check.latest_tiers ?? [],
        })
      } else {
        await saveModelPrice({
          expected_version: version,
          model: model.id,
          mode,
          days: Number(days),
          tiers,
          video_prices: model.video ? video : undefined,
        })
      }
      toast.success(t('Model price saved'))
      props.onSaved()
    } catch (error) {
      handleServerError(error)
    } finally {
      setSaving(false)
    }
  }
  return (
    <ConfirmDialog
      open
      className='data-[size=default]:sm:max-w-2xl'
      onOpenChange={(open) => !open && !saving && props.onClose()}
      title={`${model.id} · ${t('Price review')}`}
      desc={
        <span className='wrap-anywhere'>
          {model.currency} / {model.video ? t('second') : t('1M tokens')} ·{' '}
          {model.source}
        </span>
      }
      disabled={stale || (manual ? invalid : !candidate)}
      confirmText={manual ? t('Save manual price') : t('Apply official price')}
      isLoading={saving}
      handleConfirm={() => void save()}
    >
      <div className='min-w-0 space-y-3 text-sm'>
        {candidate && (
          <Tabs
            value={mode}
            onValueChange={(v) =>
              setMode(v === 'manual' ? 'manual' : 'official')
            }
          >
            <TabsList>
              <TabsTrigger value='official'>{t('Follow official')}</TabsTrigger>
              <TabsTrigger value='manual'>{t('Set manually')}</TabsTrigger>
            </TabsList>
          </Tabs>
        )}
        {stale && (
          <p role='alert' className='text-destructive'>
            {t('Prices changed. Reopen to review.')}
          </p>
        )}
        {check?.pending && (
          <Badge variant='warning'>
            {t('Maximum change')} · {((check.change_bps ?? 0) / 100).toFixed(2)}
            %
          </Badge>
        )}
        {!candidate && !model.video && !check?.latest_tiers && (
          <p className='text-muted-foreground'>
            <CheckReason reason={check?.reason} />
          </p>
        )}
        {!!overrides?.length && (
          <p className='text-muted-foreground'>
            {t('Upstream prices stay in effect for')}:{' '}
            {overrides.map((row) => row.product_name).join(', ')}
          </p>
        )}
        {manual ? (
          <div className='flex flex-wrap items-center gap-2'>
            <Label htmlFor='valid-days'>
              {t('Manual price validity (days)')}
            </Label>
            <Input
              className='w-24'
              id='valid-days'
              type='number'
              min={1}
              max={365}
              value={days}
              onChange={(e) => setDays(e.target.value)}
            />
            <span className='text-muted-foreground'>
              {t('Manual prices do not follow official updates.')}
            </span>
          </div>
        ) : (
          <p>
            {t('Expires at')} ·{' '}
            {formatTimestampToDate(check?.latest_valid_until ?? 0)}
          </p>
        )}
        {manual && invalid && (
          <p role='alert' className='text-destructive'>
            {t('Check the prices and validity (1–365 days).')}
          </p>
        )}
        <div className='max-h-[43dvh] space-y-3 overflow-auto tabular-nums'>
          {tiers.map((tier, i) => (
            <StaticDataTable
              key={tier.up_to}
              data={keys}
              getRowKey={(key) => key}
              tableProps={{
                'aria-label': `${t('Context limit')} ${tier.up_to}`,
              }}
              columns={[
                {
                  id: 'field',
                  header: `≤ ${formatNumber(tier.up_to)}`,
                  cell: (key) => fields[key],
                },
                {
                  id: 'current',
                  header: t('Current price'),
                  cell: (key) => model.tiers[i].prices[key],
                },
                {
                  id: 'next',
                  header: manual ? t('Manual') : t('Official'),
                  cell: (key) =>
                    manual ? (
                      <Input
                        className='w-28'
                        aria-label={`${fields[key]} · ${tier.up_to}`}
                        inputMode='decimal'
                        value={tier.prices[key]}
                        onChange={(e) =>
                          setTiers(
                            tiers.map((row, j) =>
                              j === i
                                ? {
                                    ...row,
                                    prices: {
                                      ...row.prices,
                                      [key]: e.target.value,
                                    },
                                  }
                                : row
                            )
                          )
                        }
                      />
                    ) : (
                      <span
                        className={
                          Number(check?.latest_tiers?.[i].prices[key]) !==
                          Number(tier.prices[key])
                            ? 'text-primary font-semibold'
                            : ''
                        }
                      >
                        {check?.latest_tiers?.[i].prices[key]}
                      </span>
                    ),
                },
              ]}
            />
          ))}
          {model.video && (
            <StaticDataTable
              data={Object.keys(video)}
              getRowKey={(resolution) => resolution}
              columns={[
                {
                  id: 'resolution',
                  header: t('Resolution'),
                  cell: (key) => key,
                },
                {
                  id: 'current',
                  header: t('Current price'),
                  cell: (key) => model.video?.prices[key],
                },
                {
                  id: 'next',
                  header: t('Manual'),
                  cell: (key) => (
                    <Input
                      className='w-28'
                      aria-label={key}
                      inputMode='decimal'
                      value={video[key]}
                      onChange={(e) =>
                        setVideo({ ...video, [key]: e.target.value })
                      }
                    />
                  ),
                },
              ]}
            />
          )}
        </div>
      </div>
    </ConfirmDialog>
  )
}

/** Keep drafts local and publish only the exact book that the operator has previewed. */
function RetailPricingEditor(props: {
  state: RetailPricingState
  staleDraft: boolean
  onSaved: () => void
  onDirtyChange: (base: RetailPricingState | null) => void
}) {
  const { t } = useTranslation()
  const form = useForm({
    resolver: zodResolver(retailPricingDraftSchema),
    defaultValues: {
      book: {
        ...props.state.book,
        wallet_cny_per_unit: props.state.book.wallet_cny_per_unit || '',
        receipt_ratio: props.state.book.receipt_ratio || '1',
      },
      models: JSON.stringify(props.state.book.models ?? [], null, 2),
      products: JSON.stringify(props.state.book.products ?? [], null, 2),
      rates: JSON.stringify(props.state.book.rates ?? [], null, 2),
    },
  })
  const [book, models, products, rates] = useWatch({
    control: form.control,
    name: ['book', 'models', 'products', 'rates'],
  })
  const [preview, setPreview] = useState<{
    draft: string
    rows: RetailPricePreview[]
    book: RetailPriceBook
  } | null>(null)
  const [confirm, setConfirm] = useState<'book' | 'rates' | null>(null)
  const [generated, setGenerated] = useState<RetailOfficialDraft | null>(null)
  const draft = JSON.stringify({ book, models, products, rates })
  const [initialDraft] = useState(draft)
  const onDirtyChange = props.onDirtyChange
  useEffect(() => {
    // 固定草稿基于的版本；其他页签刷新共享查询时，目录可以更新，编辑器不能被悄悄重置。
    onDirtyChange(draft !== initialDraft ? props.state : null)
  }, [draft, initialDraft, onDirtyChange, props.state])
  const previewValid = !props.staleDraft && preview?.draft === draft
  const catalog = useMemo(() => {
    try {
      const parsedModels: RetailPriceBook['models'] = JSON.parse(models)
      const parsedProducts: RetailPriceBook['products'] = JSON.parse(products)
      if (!Array.isArray(parsedModels) || !Array.isArray(parsedProducts)) {
        return null
      }
      return {
        models: parsedModels.length,
        products: parsedProducts.length,
        groups: [
          ...new Set(parsedProducts.flatMap((item) => item?.user_groups ?? [])),
        ],
        hasPublic: parsedProducts.some((item) => item?.public),
        callGroups: parsedProducts.map((item) => item.name),
      }
    } catch {
      return null
    }
  }, [models, products])
  // A successful empty preview is a setup draft, not a publishable price book.
  // Pausing an existing book is still allowed when all current routes have expired.
  const canPublish = Boolean(
    previewValid &&
    catalog?.models &&
    catalog.products &&
    (!book.enabled || preview?.rows.some((row) => row.available))
  )
  const mutation = useMutation({
    mutationFn: async (
      action: 'generate' | 'preview' | 'review' | 'book' | 'rates'
    ) => {
      if (action === 'generate') {
        const proposal = await generateRetailOfficialDraft(props.state.version)
        // Only the model catalog and routes enter the local draft. Generation
        // cannot change the sales switch, economics or consent on the server.
        form.setValue(
          'models',
          JSON.stringify(proposal.book.models ?? [], null, 2)
        )
        form.setValue(
          'products',
          JSON.stringify(proposal.book.products ?? [], null, 2)
        )
        setGenerated(proposal)
        setPreview(null)
        return
      }
      // A parse failure stays in this form; it cannot turn an incomplete import into a successful publication.
      const next: RetailPriceBook = {
        ...book,
        models: JSON.parse(models),
        products: JSON.parse(products),
        rates: JSON.parse(rates),
      }
      if (action === 'preview' || action === 'review') {
        const rows = await previewRetailPricing(next)
        // Bind the review to its submitted snapshot. Edits while the request is
        // running invalidate confirmation instead of publishing unseen changes.
        setPreview({ draft, rows, book: next })
        if (action === 'review') setConfirm('book')
        return
      }
      if (!previewValid || !preview) {
        throw new Error(t('Preview the current draft before publishing'))
      }
      if (action === 'rates') {
        await importRetailRates(props.state.version, next.rates)
      } else {
        if (!canPublish) {
          throw new Error(
            t(
              'Cannot publish an empty price book. Generate official prices and routes first.'
            )
          )
        }
        await publishRetailPricing(props.state.version, preview.book)
      }
      setConfirm(null)
      toast.success(
        t(
          next.enabled
            ? 'Price book published for new requests'
            : 'Price book saved; model requests remain paused'
        )
      )
      props.onSaved()
    },
    onError: (error) => handleServerError(error),
  })
  return (
    <>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <Badge variant={book.enabled ? 'secondary' : 'outline'}>
          {t('Price version')} {props.state.version}
        </Badge>
        <div className='flex items-center gap-2'>
          <Switch
            id='retail-pricing-enabled'
            checked={book.enabled}
            onCheckedChange={(enabled) =>
              form.setValue('book.enabled', enabled)
            }
          />
          <Label htmlFor='retail-pricing-enabled'>
            {t('Accept new priced requests')}
          </Label>
        </div>
      </div>
      <section
        className='space-y-3 rounded-xl border p-4'
        aria-label={t('Model catalog setup')}
      >
        <div className='flex flex-wrap items-center justify-between gap-3'>
          <h3 className='text-sm font-medium'>{t('Model catalog setup')}</h3>
          <Button
            variant='outline'
            disabled={
              mutation.isPending || props.staleDraft || draft !== initialDraft
            }
            onClick={() => mutation.mutate('generate')}
          >
            {t('Generate official prices and routes')}
          </Button>
        </div>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Uses saved supply bindings and verified official model IDs. Existing prices are preserved. No file upload is needed.'
          )}
        </p>
        <p className='text-sm' aria-live='polite'>
          {t('{{models}} models · {{products}} plans', {
            models: catalog?.models ?? 0,
            products: catalog?.products ?? 0,
          })}
        </p>
        <p className='text-muted-foreground text-sm'>
          {t('Call groups')}: {catalog?.callGroups.join(', ') || t('None')}
        </p>
        {catalog?.hasPublic && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'Public call groups can be selected by every registered user. No account group change is needed.'
            )}
          </p>
        )}
        {props.state.account_group &&
          !catalog?.hasPublic &&
          !catalog?.groups.includes(props.state.account_group) && (
            <p className='text-sm text-amber-700 dark:text-amber-400'>
              {t(
                'Your account is in {{group}} and has no plan in this draft. Assign an account to an authorized group in User management, or change the saved supply binding.',
                { group: props.state.account_group }
              )}
            </p>
          )}
        {!book.enabled && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'Model requests remain paused. Enable new priced requests and preview before publishing.'
            )}
          </p>
        )}
        {draft !== initialDraft && (
          <p className='text-muted-foreground text-xs'>
            {t(
              'Refresh saved pricing before generating another proposal. Unsaved edits are kept until you refresh.'
            )}
          </p>
        )}
        {generated && (
          <div className='space-y-2' aria-live='polite'>
            <p className='text-sm'>
              {t(
                'Proposal generated locally. Preview the selling prices, then publish to apply it.'
              )}
            </p>
            {generated.excluded.length > 0 && (
              <details>
                <summary className='cursor-pointer text-sm'>
                  {t('Skipped {{count}} model entries', {
                    count: generated.excluded.length,
                  })}
                </summary>
                <ul className='text-muted-foreground mt-2 space-y-1 text-xs'>
                  {generated.excluded.map((item) => (
                    <li key={`${item.channel_id}:${item.model}:${item.reason}`}>
                      #{item.channel_id} · {item.model || t('Supply channel')} ·{' '}
                      {item.reason === 'product_access_conflict' &&
                        t('Existing product access differs from this binding')}
                      {item.reason === 'model_mapping_conflict' &&
                        t('Channel model mapping differs from the price route')}
                      {item.reason !== 'product_access_conflict' &&
                        item.reason !== 'model_mapping_conflict' &&
                        t(
                          item.reason === 'supply_unavailable'
                            ? 'Supply is disabled or missing credentials'
                            : 'Official price is unverified or expired'
                        )}
                    </li>
                  ))}
                </ul>
              </details>
            )}
          </div>
        )}
      </section>
      <details className='space-y-3'>
        <summary className='cursor-pointer text-sm font-medium'>
          {t('Advanced settings')}
        </summary>
        <div className='grid gap-4 sm:grid-cols-2'>
          <div className='space-y-2'>
            <Label htmlFor='retail-wallet-rate'>
              {t('CNY per existing wallet unit')}
            </Label>
            <Input
              id='retail-wallet-rate'
              {...form.register('book.wallet_cny_per_unit')}
              inputMode='decimal'
            />
          </div>
        </div>
        <details className='space-y-3'>
          <summary className='cursor-pointer text-sm font-medium'>
            {t('Manual multipliers · other suppliers')}
          </summary>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Only for suppliers without automatic following. Bound Xingxing channels do not need this file or JSON.'
            )}
          </p>
          <div className='space-y-2'>
            <Label htmlFor='retail-rates'>
              {t('Upstream group multipliers (JSON)')}
            </Label>
            <p className='text-muted-foreground text-sm'>
              {t(
                'Include id, multiplier and verified_at (Unix seconds). Set valid_until within seven days, or use until_changed=true and valid_until=0 for a standing rate.'
              )}
            </p>
            <Input
              type='file'
              accept='.json,application/json'
              aria-label={t('Import multiplier file')}
              onChange={async (e) => {
                const file = e.target.files?.[0]
                if (!file) return
                if (file.size > 128 * 1024) {
                  toast.error(t('Multiplier file must be smaller than 128 KB'))
                  return
                }
                try {
                  form.setValue('rates', await file.text())
                  setPreview(null)
                } catch (error) {
                  handleServerError(error)
                }
                e.target.value = ''
              }}
            />
            <Textarea
              id='retail-rates'
              {...form.register('rates')}
              rows={6}
              spellCheck={false}
              className='font-mono text-xs'
            />
          </div>
          <Button
            variant='outline'
            disabled={
              mutation.isPending ||
              !previewValid ||
              props.state.version === 0 ||
              JSON.stringify(book) !==
                JSON.stringify({
                  ...props.state.book,
                  wallet_cny_per_unit:
                    props.state.book.wallet_cny_per_unit || '',
                  receipt_ratio: props.state.book.receipt_ratio || '1',
                }) ||
              models !==
                JSON.stringify(props.state.book.models ?? [], null, 2) ||
              products !==
                JSON.stringify(props.state.book.products ?? [], null, 2)
            }
            onClick={() => setConfirm('rates')}
          >
            {t('Update multipliers only')}
          </Button>
        </details>
        <details className='space-y-4'>
          <summary className='cursor-pointer text-sm font-medium'>
            {t('Official catalog and product access')}
          </summary>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Models require official_model, currency, source, verified_at, valid_until, max_output and tiers. Products bind authorized user_groups to channel_id, rate_id and model mappings.'
            )}
          </p>
          <div className='space-y-2'>
            <Label htmlFor='retail-models'>
              {t('Official model catalog (JSON)')}
            </Label>
            <Textarea
              id='retail-models'
              {...form.register('models')}
              rows={10}
              spellCheck={false}
              className='font-mono text-xs'
            />
          </div>
          <div className='space-y-2'>
            <Label htmlFor='retail-products'>
              {t('Sales products and access (JSON)')}
            </Label>
            <Textarea
              id='retail-products'
              {...form.register('products')}
              rows={8}
              spellCheck={false}
              className='font-mono text-xs'
            />
          </div>
        </details>
      </details>
      <div className='flex flex-wrap gap-2'>
        {props.staleDraft && (
          <p role='alert' className='text-muted-foreground w-full text-sm'>
            {t(
              'Bindings saved. Refresh pricing before publishing the existing draft.'
            )}
          </p>
        )}
        <Button
          variant='outline'
          disabled={mutation.isPending || props.staleDraft}
          onClick={form.handleSubmit(() => mutation.mutate('preview'))}
        >
          {t('Preview CNY selling prices')}
        </Button>
        <Button
          disabled={
            mutation.isPending ||
            props.staleDraft ||
            !catalog?.models ||
            !catalog.products
          }
          onClick={form.handleSubmit(() => mutation.mutate('review'))}
        >
          {t('Publish price book')}
        </Button>
      </div>
      {Object.keys(form.formState.errors).length > 0 && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Import valid JSON arrays before previewing')}
        </p>
      )}
      {previewValid && confirm === null && (
        <SellingPricePreview rows={preview.rows} />
      )}
      <ConfirmDialog
        className='data-[size=default]:max-w-[calc(100vw-2rem)] data-[size=default]:sm:max-w-3xl'
        open={confirm !== null}
        onOpenChange={(open) => !open && setConfirm(null)}
        title={t('Publish new prices?')}
        desc={t(
          'New requests use this version. Existing requests keep their accepted price. Disabled or expired pricing pauses new requests.'
        )}
        confirmText={t('Publish')}
        isLoading={mutation.isPending}
        disabled={confirm === 'book' ? !canPublish : !previewValid}
        handleConfirm={() => confirm && mutation.mutate(confirm)}
      >
        <div className='max-h-[55dvh] overflow-y-auto'>
          {preview && <SellingPricePreview rows={preview.rows} />}
          {(!previewValid || (confirm === 'book' && !canPublish)) && (
            <p role='alert' className='text-destructive text-sm'>
              {t(
                'Prices cannot be published. Close this review, check the draft and available routes, then try again.'
              )}
            </p>
          )}
        </div>
      </ConfirmDialog>
    </>
  )
}

/** 展示发布复核的完整售价，视频按分辨率逐项标明每秒价格。 */
export function SellingPricePreview(props: { rows: RetailPricePreview[] }) {
  const { t } = useTranslation()
  return (
    <div className='space-y-4' aria-live='polite'>
      {props.rows.length === 0 && (
        <p className='text-muted-foreground text-sm'>
          {t('No products configured')}
        </p>
      )}
      {props.rows.map((row) => (
        <div
          key={`${row.product}:${row.model}`}
          className='space-y-2 border-b pb-4'
        >
          <p className='text-sm'>
            {row.product} · {row.model}
          </p>
          {!row.available && (
            <Badge variant='warning'>{t('Unavailable or expired')}</Badge>
          )}
          {row.video && (
            <div className='flex flex-wrap gap-4 text-sm'>
              {Object.entries(row.video.prices).map(([resolution, price]) => (
                <span key={resolution}>
                  {resolution} · ¥{price} / {t('second')}
                </span>
              ))}
            </div>
          )}
          {!row.video && (
            <p className='text-sm font-medium'>
              {t('Selling prices · CNY per million tokens')}
            </p>
          )}
          {row.tiers?.map((tier) => (
            <div
              key={tier.up_to}
              className='grid grid-cols-2 gap-2 text-sm sm:grid-cols-3'
            >
              <span>
                {t('Context limit')}: {formatNumber(tier.up_to)}
              </span>
              <span>
                {t('Input')}: ¥{tier.prices.input}
              </span>
              <span>
                {t('Output')}: ¥{tier.prices.output}
              </span>
              <span>
                {t('Cache read')}: ¥{tier.prices.cache_read}
              </span>
              <span>
                {t('Cache write')}: ¥{tier.prices.cache_write}
              </span>
              <span>
                {t('Cache write (1h)')}: ¥{tier.prices.cache_write_1h}
              </span>
            </div>
          ))}
        </div>
      ))}
    </div>
  )
}
