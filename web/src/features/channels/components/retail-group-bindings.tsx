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
import { useMutation, useQuery } from '@tanstack/react-query'
import {
  ArrowDownToLine,
  ChevronDown,
  RefreshCw,
  RotateCcw,
  SlidersHorizontal,
} from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import type { GroupReview } from '@/features/group-management/quote-coverage'
import { SiteKeyPicker } from '@/features/upstream-keys/library'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  getRetailGroupBindings,
  getRetailPublicRates,
  setModelTariff,
  type ModelTariffChoice,
  saveRetailGroupBindings,
  supportsRetailModelSync,
  syncRetailGroupBindings,
  type RetailBindingState,
  type RetailGroupBinding,
  type RetailSalePolicy,
  type RetailSupplyEdit,
} from '../retail-pricing-api'
import { PriceSyncReason } from './price-sync-reason'
import { RetailSupplyModelPicker } from './retail-supply-model-picker'
import { SupplyRouteTable } from './supply-route-table'

/** 按会话读取已发布的同步规则，普通读取不覆盖打开的草稿，显式重载用于放弃草稿。
 * @param props 管理员会话和保存后刷新正式价表的回调。
 * @return 供货与跟随规则编辑器。
 */
export function RetailGroupBindings(props: {
  review?: GroupReview
  identity: string
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const [reload, setReload] = useState(0)
  const [draftBase, setDraftBase] = useState<RetailBindingState | null>(null)
  const [discard, setDiscard] = useState(false)
  const query = useQuery({
    queryKey: ['retail-group-bindings', props.identity],
    queryFn: ({ signal }) => getRetailGroupBindings(signal),
    retry: false,
    refetchOnWindowFocus: false,
  })
  // 目录和编辑器共用查询。别处发布或刷新失败时仍保留原版本的表单，不把旧改动套到新版本。
  const base = draftBase ?? query.data
  const stale = query.isError || base?.version !== query.data?.version
  if (query.isPending && !draftBase) {
    return <LoadingState inline message={t('Loading group bindings...')} />
  }
  if ((query.isError && !draftBase) || !base?.local_groups) {
    return (
      <ErrorState
        title={t('Unable to load group bindings')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  /** 只在成功读回后清除草稿，版本未变化时也要重置编辑器。 */
  async function reloadSaved() {
    const result = await query.refetch()
    if (result.isSuccess && result.data?.local_groups) {
      setDraftBase(null)
      setReload((n) => n + 1)
    }
    setDiscard(false)
  }
  return (
    <>
      {Boolean(query.data?.model_tariff_choices?.length) && query.data && (
        <ModelTariffs
          state={query.data}
          onSaved={async () => {
            await query.refetch()
            props.onSaved()
          }}
        />
      )}
      <BindingEditor
        key={`${props.identity}:${base.version}:${reload}`}
        state={base}
        stale={stale}
        onDirtyChange={setDraftBase}
        review={props.review}
        identity={props.identity}
        onSaved={() => {
          setDraftBase(null)
          void query.refetch()
          props.onSaved()
        }}
        onReload={() => (draftBase ? setDiscard(true) : void reloadSaved())}
      />
      <ConfirmDialog
        open={discard}
        onOpenChange={setDiscard}
        title={t('Reload saved bindings')}
        desc={t('Reloading will discard unsaved changes.')}
        confirmText={t('Discard changes')}
        destructive
        isLoading={query.isFetching}
        handleConfirm={() => void reloadSaved()}
      />
    </>
  )
}

/** 读取快照的秒级时间，排除未设置和超出浏览器时间范围的值。
 * @param seconds 上游返回的 Unix 秒数。
 * @return 可用于展示的日期，无法核实则不展示。
 */
function snapshotDate(seconds?: number) {
  if (!seconds || seconds <= 0) return
  const date = new Date(seconds * 1000)
  return Number.isFinite(date.getTime()) ? date : undefined
}

/** 独立保留当前版本的毛利和跟随草稿，显式保存前不改动绑定。
 * @param props 已发布的配置快照、管理员身份及保存和重载回调。
 * @return 当前库存的供货线路和同步策略；旧版接口使用兼容编辑器。
 */
function BindingEditor(props: {
  state: RetailBindingState
  review?: GroupReview
  identity: string
  onSaved: () => void
  stale: boolean
  onDirtyChange: (state: RetailBindingState | null) => void
  onReload: () => void
}) {
  const { t, i18n } = useTranslation()
  const [bindings, setBindings] = useState<
    Array<
      RetailGroupBinding & {
        rowID: string
        newRow?: boolean
        newCredential?: boolean
      }
    >
  >(() =>
    (props.state.bindings ?? []).map((binding) => ({
      ...binding,
      rowID: crypto.randomUUID(),
    }))
  )
  // Row identity survives edits/removal; UI-only IDs never enter the price contract.
  // 仅重排可见行，编辑和提交继续使用原绑定索引，避免调整展示顺序改变线路配置。
  const groupRanks = new Map(
    props.state.local_groups.map((name, index) => [name, index])
  )
  const visibleBindings = bindings
    .map((row, index) => ({ row, index }))
    .sort(
      (a, b) =>
        (groupRanks.get(a.row.local_group) ?? groupRanks.size) -
        (groupRanks.get(b.row.local_group) ?? groupRanks.size)
    )
  const mapping = bindings.map(
    ({ local_group, channel_id, upstream_group, follow_models }) => ({
      local_group,
      channel_id,
      upstream_group,
      ...(follow_models ? { follow_models: true } : {}),
    })
  )
  const [channels, setChannels] = useState(props.state.channels)
  const [supplies, setSupplies] = useState<Record<number, RetailSupplyEdit>>({})
  // Older servers expose registrations through saved routes only. Drafts never override saved ownership.
  const registered =
    props.state.credential_groups ??
    Object.fromEntries(
      (props.state.bindings ?? []).map((b) => [b.channel_id, b.upstream_group])
    )
  const [draftGroups, setDraftGroups] = useState<Record<number, string>>({})
  const [nextDraftID, setNextDraftID] = useState(-1)
  // Saved Keys can be paused even when no route uses them. Never submit an abandoned draft.
  const supplyEdits = Object.values(supplies).filter(
    (edit) =>
      edit.enabled !== undefined ||
      bindings.some((row) => row.channel_id === edit.id)
  )
  const sites = props.state.channels.filter(
    (channel) => channel.site_id === channel.id
  )

  /** Only dirty groups are sent. A blank existing Key retains the server credential. */
  function editSupply(id: number, patch: Partial<RetailSupplyEdit>): void {
    const channel = channels.find((item) => item.id === id)
    if (!channel) return
    setSupplies((previous) => ({
      ...previous,
      [id]: {
        ...(previous[id] ?? {
          id,
          site_id: channel.site_id,
          name: channel.name,
          models: channel.models,
          key: '',
        }),
        ...patch,
      },
    }))
  }

  /** Browser-only negative IDs are resolved by the server in the same transaction as the bindings. */
  function addSupply(siteID: number): void {
    const site = sites.find((item) => item.id === siteID)
    if (!site) return
    setChannels([
      ...channels,
      {
        ...site,
        id: nextDraftID,
        name: '',
        models: '',
        has_key: false,
        status: 2,
      },
    ])
    setSupplies({
      ...supplies,
      [nextDraftID]: {
        id: nextDraftID,
        site_id: siteID,
        name: '',
        key: '',
        models: '',
      },
    })
    setBindings([
      ...bindings,
      {
        local_group: '',
        channel_id: nextDraftID,
        newCredential: true,
        upstream_group: '',
        newRow: true,
        rowID: crypto.randomUUID(),
      },
    ])
    setNextDraftID(nextDraftID - 1)
  }
  const [enabled, setEnabled] = useState(props.state.sync.enabled)
  const [salePolicy, setSalePolicy] = useState<RetailSalePolicy>(() => ({
    ...props.state.sale_policy,
    receipt_ratio: props.state.sale_policy.receipt_ratio || '1',
  }))
  const initialPolicy = {
    ...props.state.sale_policy,
    receipt_ratio: props.state.sale_policy.receipt_ratio || '1',
  }
  const [confirm, setConfirm] = useState(false)
  const [failure, setFailure] = useState('')
  const feed = useQuery({
    queryKey: ['retail-binding-source', props.identity],
    queryFn: ({ signal }) => getRetailPublicRates(signal),
    enabled: false,
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })
  const committed = props.state.sync.snapshot
  // 旧快照可能没有完整时间。无效时间仅隐藏对应标签，不能中断整个同步面板。
  const fetchedAt = snapshotDate(committed?.fetched_at)
  // Saving re-reads the feed on the server; an earlier preview must not hide that newer result.
  const source =
    committed && committed.fetched_at >= (feed.data?.fetched_at ?? 0)
      ? committed
      : (feed.data ?? committed)
  const updatedAt = snapshotDate(source?.updated_at)
  // 只比较保存契约中的字段：服务端可省略 false，也不保证 JSON 字段顺序。
  // 未修改时必须允许立即同步，不能要求管理员先提交一次无效改动。
  const savedBindings = props.state.bindings ?? []
  const changed =
    supplyEdits.length > 0 ||
    mapping.length !== savedBindings.length ||
    mapping.some((row, index) => {
      const saved = savedBindings[index]
      return (
        row.local_group !== saved.local_group ||
        row.channel_id !== saved.channel_id ||
        row.upstream_group !== saved.upstream_group ||
        !!row.follow_models !== !!saved.follow_models
      )
    }) ||
    enabled !== props.state.sync.enabled ||
    salePolicy.margin_bps !== initialPolicy.margin_bps ||
    salePolicy.receipt_ratio !== initialPolicy.receipt_ratio ||
    salePolicy.fee_bps !== initialPolicy.fee_bps ||
    salePolicy.buffer_bps !== initialPolicy.buffer_bps
  const { onDirtyChange, state } = props
  // 只保存服务端基线，未提交的密钥仍只在当前编辑器内存中。
  useEffect(() => {
    onDirtyChange(changed ? state : null)
  }, [changed, state, onDirtyChange])
  const incomplete = bindings.some(
    (row) => !row.local_group || !row.channel_id || !row.upstream_group
  )
  const duplicates = bindings.some((row, index) =>
    bindings.some(
      (other, otherIndex) =>
        index !== otherIndex &&
        row.channel_id === other.channel_id &&
        (row.local_group === other.local_group ||
          row.upstream_group !== other.upstream_group)
    )
  )
  const policyValid =
    /^(0|[1-9][0-9]{0,8})(\.[0-9]{1,8})?$/.test(salePolicy.receipt_ratio) &&
    Number(salePolicy.receipt_ratio) > 0 &&
    Number(salePolicy.receipt_ratio) <= 1 &&
    Number.isInteger(salePolicy.margin_bps) &&
    salePolicy.margin_bps >= 0 &&
    salePolicy.margin_bps <= 9500 &&
    Number.isInteger(salePolicy.fee_bps) &&
    salePolicy.fee_bps >= 0 &&
    salePolicy.fee_bps <= 5000 &&
    Number.isInteger(salePolicy.buffer_bps) &&
    salePolicy.buffer_bps >= 0 &&
    salePolicy.buffer_bps <= 10000
  const valid =
    !props.stale &&
    policyValid &&
    !incomplete &&
    supplyEdits.every(
      (edit) =>
        edit.name.trim().length > 0 &&
        (!edit.key ||
          !channels.find((ch) => ch.id === edit.id)?.has_key ||
          (!!edit.confirm_key_group &&
            bindings.every(
              (b) =>
                b.channel_id !== edit.id ||
                b.upstream_group === edit.confirm_key_group
            )))
    ) &&
    !duplicates &&
    (!enabled || bindings.length > 0)
  const mutation = useMutation({
    retry: false,
    gcTime: 0,
    mutationFn: async (action: 'save' | 'sync') => {
      setFailure('')
      if (action === 'save') {
        await saveRetailGroupBindings(
          props.state.version,
          mapping,
          enabled,
          salePolicy,
          supplyEdits
        )
      } else {
        await syncRetailGroupBindings(props.state.version)
      }
    },
    onSettled: () => {
      // Keep non-secret drafts for retry, but never retain a submitted Key after an error.
      setSupplies((previous) =>
        Object.fromEntries(
          Object.entries(previous).map(([id, edit]) => [
            id,
            { ...edit, key: '' },
          ])
        )
      )
    },
    onSuccess: () => {
      setConfirm(false)
      toast.success(t('Saved successfully'))
      props.onSaved()
    },
    onError: (error) => {
      setConfirm(false)
      setFailure(getServerErrorMessage(error))
      handleServerError(error)
      if (!changed) props.onSaved()
    },
  })
  const dateFormat = new Intl.DateTimeFormat(
    toIntlLocale(i18n.resolvedLanguage || i18n.language),
    { dateStyle: 'short', timeStyle: 'medium' }
  )
  // Upstream timestamps describe publication. Only sync failures or missing groups pause a binding.
  const healthy =
    props.state.sync.enabled && !props.state.sync.last_error && committed
  let syncLabel = 'Not following'
  let syncTone: 'neutral' | 'warning' | 'success' = 'neutral'
  if (props.state.sync.enabled) {
    syncLabel = 'Waiting for first sync'
    if (props.state.sync.last_error) {
      syncLabel = 'Refresh failed'
      syncTone = 'warning'
    } else if (committed) {
      syncLabel = 'Automatic following'
      syncTone = 'success'
    }
  }
  // 只过滤显示行，开关沿用草稿原下标，提交时仍按完整绑定及其原始顺序发送。
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const target = props.state.inventory_keys ? props.review : undefined
  const visible = bindings
    .map((binding, index) => ({ binding, index }))
    .filter(
      ({ binding }) =>
        !target ||
        (binding.local_group === target.binding &&
          target.channels.includes(binding.channel_id))
    )
  // 筛选之外的改动同样会提交，确认框必须逐项列明。此处仅处理无凭据字段的库存模式。
  const changes: { label: string; before: string; after: string }[] = []
  if (props.state.inventory_keys && confirm) {
    const options = [
      ['margin_bps', t('Target margin (%)')],
      ['fee_bps', t('Payment fee (%)')],
      ['buffer_bps', t('Cost buffer (%)')],
    ] as const
    for (const [key, label] of options) {
      if (initialPolicy[key] !== salePolicy[key]) {
        changes.push({
          label,
          before: formatNumber(initialPolicy[key] / 100, locale),
          after: formatNumber(salePolicy[key] / 100, locale),
        })
      }
    }
    // 实收比例最多八位小数，保留原始十进制文本，避免舍入后看似未改变。
    if (initialPolicy.receipt_ratio !== salePolicy.receipt_ratio) {
      changes.push({
        label: t('Cash received per CNY of credit'),
        before: initialPolicy.receipt_ratio,
        after: salePolicy.receipt_ratio,
      })
    }
    if (enabled !== props.state.sync.enabled) {
      changes.push({
        label: t('Automatically follow upstream multipliers'),
        before: t(enabled ? 'Disabled' : 'Enabled'),
        after: t(enabled ? 'Enabled' : 'Disabled'),
      })
    }
    bindings.forEach((row, index) => {
      if (!!row.follow_models === !!savedBindings[index]?.follow_models) return
      const name =
        props.state.binding_names?.[`${row.channel_id}:${row.local_group}`] ||
        row.local_group
      changes.push({
        label: `${name} · ${t('Channel')} #${row.channel_id} · ${t('Sync models and prices')}`,
        before: t(row.follow_models ? 'Disabled' : 'Enabled'),
        after: t(row.follow_models ? 'Enabled' : 'Disabled'),
      })
    })
  }
  // Older deployments expose route credentials here. The inventory-aware API exposes the group-to-Key mapping as read-only on this page.
  const supplyFields = props.state.inventory_keys ? (
    <SupplyRouteTable
      rows={visible}
      filtered={!!target}
      state={props.state}
      busy={mutation.isPending}
      onFollowChange={(index, value) =>
        setBindings((rows) =>
          rows.map((row, pos) =>
            pos === index ? { ...row, follow_models: value } : row
          )
        )
      }
    />
  ) : (
    <>
      {channels.length === 0 && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'No approved Xingxing supply channel. Register its channel in the supply allowlist first.'
          )}
        </p>
      )}
      <div className='space-y-2'>
        {sites.map((site) => (
          <div
            key={site.id}
            className='bg-muted/40 space-y-3 rounded-md border p-3'
          >
            <div className='flex flex-wrap items-center justify-between gap-3'>
              <div className='min-w-0 space-y-1'>
                <p className='text-sm font-medium'>{site.name}</p>
                <p className='text-muted-foreground font-mono text-xs break-all'>
                  {site.base_url}
                </p>
              </div>
              <Button
                variant='outline'
                size='sm'
                disabled={
                  mutation.isPending ||
                  bindings.length >= 200 ||
                  channels.length >= 100
                }
                onClick={() => addSupply(site.id)}
              >
                {t('Add Key and bind group')}
              </Button>
            </div>
            <ul className='divide-y border-t'>
              {props.state.channels
                .filter((ch) => ch.site_id === site.id)
                .map((ch) => {
                  const draft = supplies[ch.id]
                  const savedEnabled = ch.status === 1
                  const keyEnabled = draft?.enabled ?? savedEnabled
                  const missingKeyOrModels =
                    (!ch.has_key && !draft?.key.trim()) ||
                    !(draft?.models ?? ch.models).trim()
                  return (
                    <li
                      key={ch.id}
                      className='flex flex-wrap items-center justify-between gap-2 pt-2 pb-1'
                    >
                      <div className='min-w-0 text-sm break-words'>
                        <span>
                          {ch.name} · #{ch.id}
                        </span>
                        {registered[ch.id] && (
                          <span className='text-muted-foreground'>
                            {' '}
                            · {registered[ch.id]}
                          </span>
                        )}
                      </div>
                      <SiteKeyPicker channel={ch.id} />
                      <Label className='flex items-center gap-2'>
                        {keyEnabled ? t('Enabled') : t('Disabled')}
                        <Switch
                          aria-label={`${t('Upstream API Key')}: ${ch.name} #${ch.id}`}
                          checked={keyEnabled}
                          disabled={
                            mutation.isPending ||
                            (!keyEnabled && missingKeyOrModels)
                          }
                          onCheckedChange={(value) =>
                            editSupply(ch.id, {
                              enabled:
                                value === savedEnabled ? undefined : value,
                            })
                          }
                        />
                      </Label>
                      {missingKeyOrModels && (
                        <p className='text-muted-foreground w-full text-xs'>
                          {t(
                            'Add a Key and at least one model before enabling it'
                          )}
                        </p>
                      )}
                    </li>
                  )
                })}
            </ul>
          </div>
        ))}
      </div>
      <div className='space-y-3'>
        {visibleBindings.map(({ row, index }) => {
          const channel = channels.find((item) => item.id === row.channel_id)
          const draft = supplies[row.channel_id]
          // 旧编辑器也按供货凭据归属展示价目，防止同名的外站分组显示星行倍率。
          const siteId =
            props.state.rate_site_by_channel?.[row.channel_id] ??
            channel?.site_id
          const siteFeed = siteId ? props.state.site_feeds?.[siteId] : undefined
          const rowSource = siteFeed?.snapshot ?? (channel ? source : undefined)
          const rate = rowSource?.groups.find(
            (group) => group.group === row.upstream_group
          )
          const saved = props.state.bindings?.find(
            (binding) =>
              binding.local_group === row.local_group &&
              binding.channel_id === row.channel_id &&
              binding.upstream_group === row.upstream_group
          )
          const active =
            (siteFeed ? !siteFeed.last_error : healthy) &&
            (siteFeed?.snapshot ?? committed)?.groups.some(
              (group) => group.group === row.upstream_group
            ) &&
            saved
          let status = t('Paused: multiplier unavailable')
          if (active) status = t('Following saved multiplier')
          // The sync record can outlive its binding. A draft toggle must not revive an old result.
          const modelState =
            row.follow_models && saved?.follow_models
              ? props.state.model_sync?.[`${row.channel_id}:${row.local_group}`]
              : undefined
          if (!channel && siteFeed) {
            // 外站路由在分组管理中编辑，供货页只读展示并保留此次保存中的原记录。
            return (
              <p key={row.rowID}>
                {row.local_group} ← {row.upstream_group} · #{row.channel_id} ·{' '}
                {active && rate
                  ? `${rate.multiplier}×`
                  : t('Paused: multiplier unavailable')}
              </p>
            )
          }
          if (changed) status = t('Unsaved changes')
          return (
            <details
              key={row.rowID}
              open={row.newRow}
              className='space-y-3 rounded-md border p-3'
            >
              <summary className='cursor-pointer text-sm font-medium'>
                {row.local_group || t('Select group')} ←{' '}
                {row.upstream_group || t('Select upstream group')}
                {rate && (
                  <span className='text-muted-foreground ml-2'>
                    {t('Purchase multiplier')} {rate.multiplier}×
                  </span>
                )}
                {/* Display is approximate; server decimal arithmetic determines quotes and charges. */}
                {rate &&
                  policyValid &&
                  (!props.state.rate_source_channels?.[row.local_group] ||
                    props.state.rate_source_channels[row.local_group] ===
                      row.channel_id) && (
                    <output
                      className='ml-2 font-mono tabular-nums'
                      aria-label={`${t('Estimated selling multiplier')} ${index + 1}`}
                    >
                      {t('Estimated selling multiplier')}: ≈
                      {(
                        (Number(rate.multiplier) *
                          (1 + salePolicy.buffer_bps / 10000)) /
                        Number(salePolicy.receipt_ratio) /
                        (1 - salePolicy.fee_bps / 10000) /
                        (1 -
                          (props.state.group_margins?.[row.local_group] ??
                            salePolicy.margin_bps) /
                            10000)
                      )
                        .toFixed(8)
                        .replace(/0+$/, '')
                        .replace(/\.$/, '')}
                      ×
                    </output>
                  )}
                {(!active || changed) && (
                  <span className='text-muted-foreground ml-2'>{status}</span>
                )}
                {!!modelState?.pending?.length && (
                  <span className='text-muted-foreground ml-2'>
                    {t('Sync skipped · automatic retry')} (
                    {modelState.pending.length})
                  </span>
                )}
              </summary>
              <FieldGroup
                className={
                  row.newCredential
                    ? 'grid gap-3 sm:grid-cols-2'
                    : 'grid gap-3 sm:grid-cols-3'
                }
              >
                <Field>
                  <FieldLabel htmlFor={`binding-local-${row.rowID}`}>
                    {t('Customer group')} {index + 1}
                  </FieldLabel>
                  <NativeSelect
                    id={`binding-local-${row.rowID}`}
                    className='w-full'
                    value={row.local_group}
                    disabled={mutation.isPending}
                    onChange={(event) =>
                      setBindings(
                        bindings.map((item, i) =>
                          i === index
                            ? { ...item, local_group: event.target.value }
                            : item
                        )
                      )
                    }
                  >
                    <NativeSelectOption value=''>
                      {t('Select group')}
                    </NativeSelectOption>
                    {[
                      ...new Set([
                        ...props.state.local_groups,
                        ...(row.local_group ? [row.local_group] : []),
                      ]),
                    ].map((group) => (
                      <NativeSelectOption key={group} value={group}>
                        {group}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </Field>
                {/* A new Key already belongs to the selected site. Offering #1 here would turn creation into a shared credential edit. */}
                {!row.newCredential && (
                  <Field>
                    <FieldLabel htmlFor={`binding-channel-${row.rowID}`}>
                      {t('Supply credential')} {index + 1}
                    </FieldLabel>
                    <NativeSelect
                      id={`binding-channel-${row.rowID}`}
                      className='w-full'
                      value={row.channel_id || ''}
                      disabled={mutation.isPending}
                      onChange={(event) =>
                        setBindings(
                          bindings.map((item, i) =>
                            i === index
                              ? {
                                  ...item,
                                  channel_id: Number(event.target.value),
                                  // Resolve both fields together so a quote cannot use the previous credential's rate.
                                  upstream_group:
                                    registered[Number(event.target.value)] ??
                                    draftGroups[Number(event.target.value)] ??
                                    '',
                                }
                              : item
                          )
                        )
                      }
                    >
                      <NativeSelectOption value=''>
                        {t('Select channel')}
                      </NativeSelectOption>
                      {row.channel_id !== 0 &&
                        !channels.some(
                          (channel) => channel.id === row.channel_id
                        ) && (
                          <NativeSelectOption value={row.channel_id}>
                            #{row.channel_id} · {t('Unavailable')}
                          </NativeSelectOption>
                        )}
                      {channels.map((channel) => (
                        <NativeSelectOption key={channel.id} value={channel.id}>
                          {supplies[channel.id]?.name ||
                            channel.name ||
                            t('New supply group')}{' '}
                          {channel.id > 0 ? `· #${channel.id}` : ''}
                        </NativeSelectOption>
                      ))}
                    </NativeSelect>
                  </Field>
                )}
                <Field>
                  <FieldLabel htmlFor={`binding-upstream-${row.rowID}`}>
                    {t('Upstream group')} {index + 1}
                  </FieldLabel>
                  <NativeSelect
                    id={`binding-upstream-${row.rowID}`}
                    className='w-full'
                    value={row.upstream_group}
                    disabled={
                      mutation.isPending ||
                      !row.channel_id ||
                      !!registered[row.channel_id]
                    }
                    onChange={(event) => {
                      const upstream = event.target.value
                      setDraftGroups({
                        ...draftGroups,
                        [row.channel_id]: upstream,
                      })
                      setBindings(
                        bindings.map((item) =>
                          item.channel_id === row.channel_id
                            ? { ...item, upstream_group: upstream }
                            : item
                        )
                      )
                      // Use the upstream label as the initial local remark; preserve an operator's rename.
                      if (
                        row.channel_id < 0 &&
                        (!draft?.name || draft.name === row.upstream_group)
                      ) {
                        editSupply(row.channel_id, { name: upstream })
                      }
                    }}
                  >
                    <NativeSelectOption value=''>
                      {t('Select group')}
                    </NativeSelectOption>
                    {row.upstream_group && !rate && (
                      <NativeSelectOption value={row.upstream_group}>
                        {row.upstream_group} · {t('Unavailable')}
                      </NativeSelectOption>
                    )}
                    {rowSource?.groups.map((group) => (
                      <NativeSelectOption key={group.group} value={group.group}>
                        {group.group} · {group.multiplier}×
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </Field>
              </FieldGroup>
              {channel && (
                <FieldGroup className='grid gap-3 sm:grid-cols-2'>
                  <Field>
                    <FieldLabel htmlFor={`supply-name-${row.rowID}`}>
                      {t('Credential label')} {index + 1}
                    </FieldLabel>
                    <Input
                      id={`supply-name-${row.rowID}`}
                      value={draft?.name ?? channel.name}
                      maxLength={120}
                      disabled={mutation.isPending}
                      onChange={(event) =>
                        editSupply(channel.id, { name: event.target.value })
                      }
                    />
                  </Field>
                  {(!row.newRow || row.newCredential || !channel.has_key) && (
                    <Field>
                      <FieldLabel htmlFor={`supply-key-${row.rowID}`}>
                        {t('Upstream API Key')} {index + 1}
                      </FieldLabel>
                      <Input
                        id={`supply-key-${row.rowID}`}
                        type='password'
                        autoComplete='new-password'
                        spellCheck={false}
                        maxLength={4096}
                        value={draft?.key ?? ''}
                        placeholder={t(
                          channel.has_key
                            ? 'Configured; leave blank to keep'
                            : 'Key for the selected upstream group'
                        )}
                        disabled={mutation.isPending}
                        onChange={(event) =>
                          editSupply(channel.id, {
                            key: event.target.value,
                            confirm_key_group: undefined,
                          })
                        }
                      />
                    </Field>
                  )}
                  {!row.newRow && channel.has_key && draft?.key && (
                    <label className='text-sm sm:col-span-2'>
                      <input
                        type='checkbox'
                        disabled={!row.upstream_group || mutation.isPending}
                        checked={
                          !!row.upstream_group &&
                          draft.confirm_key_group === row.upstream_group
                        }
                        onChange={(event) =>
                          editSupply(channel.id, {
                            confirm_key_group: event.target.checked
                              ? row.upstream_group
                              : undefined,
                          })
                        }
                      />{' '}
                      {t('The replacement Key belongs to this upstream group')}:{' '}
                      {row.upstream_group}
                    </label>
                  )}
                  <Field className='sm:col-span-2'>
                    <RetailSupplyModelPicker
                      key={channel.id}
                      channel={channel}
                      draftKey={draft?.key ?? ''}
                      value={draft?.models ?? channel.models}
                      label={`${t('Allowed models')} ${index + 1}`}
                      following={bindings.some(
                        (other) =>
                          supportsRetailModelSync(channel) &&
                          other.channel_id === channel.id &&
                          other.follow_models
                      )}
                      disabled={mutation.isPending}
                      onChange={(models) => editSupply(channel.id, { models })}
                    />
                  </Field>
                </FieldGroup>
              )}
              <div className='space-y-1 text-sm'>
                {(supportsRetailModelSync(channel) || row.follow_models) && (
                  <div className='flex items-center gap-2'>
                    <Switch
                      id={`follow-models-${row.rowID}`}
                      checked={!!row.follow_models}
                      disabled={mutation.isPending}
                      onCheckedChange={(on) =>
                        setBindings(
                          bindings.map((item, i) =>
                            i === index ? { ...item, follow_models: on } : item
                          )
                        )
                      }
                    />
                    <Label htmlFor={`follow-models-${row.rowID}`}>
                      {t('Follow this supply group’s models and prices')}
                    </Label>
                  </div>
                )}
                {supportsRetailModelSync(channel) && row.follow_models && (
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Every 10 minutes while selling, sync prices and list priced models automatically. Two complete lists confirm removals.'
                    )}
                  </p>
                )}
                {modelState?.failed && (
                  <p role='status'>
                    <PriceSyncReason reason={modelState.failure} />
                    {modelState.failure && ' · '}
                    {t(
                      'Models or prices unavailable. Previous routes retained.'
                    )}
                  </p>
                )}
                {!!modelState?.pending?.length && (
                  <details>
                    <summary className='cursor-pointer text-sm'>
                      {t('Sync skipped · automatic retry')} (
                      {modelState.pending.length})
                    </summary>
                    <p className='text-muted-foreground mt-2 text-xs'>
                      {t(
                        'Missing prices, unsupported billing or conflicting model IDs are retried on the next sync.'
                      )}
                    </p>
                    <ul className='mt-2 list-inside list-disc text-xs'>
                      {modelState.pending.map((name) => (
                        <li key={name}>
                          {name}{' '}
                          <PriceSyncReason
                            reason={modelState.pending_reasons?.[name]}
                          />
                        </li>
                      ))}
                    </ul>
                  </details>
                )}
                {!!modelState?.paused?.length && (
                  <p>
                    {t('Paused on this route')}: {modelState.paused.join(', ')}
                  </p>
                )}
              </div>
              <div className='flex flex-wrap items-center justify-between gap-2 text-xs'>
                <Button
                  variant='ghost'
                  size='sm'
                  disabled={mutation.isPending}
                  onClick={() => {
                    setBindings(bindings.filter((_, i) => i !== index))
                    if (
                      !bindings.some(
                        (other, i) =>
                          i !== index && other.channel_id === row.channel_id
                      )
                    ) {
                      // Removing the last reference also removes its unsaved credential from memory.
                      if (row.channel_id < 0) {
                        // An abandoned credential has no server ID and must not remain available for reuse.
                        setChannels(
                          channels.filter((item) => item.id !== row.channel_id)
                        )
                      }
                      setSupplies((previous) => {
                        const remaining = { ...previous }
                        delete remaining[row.channel_id]
                        return remaining
                      })
                    }
                  }}
                >
                  {t('Remove binding')} {index + 1}
                </Button>
              </div>
            </details>
          )
        })}
        {bindings.length === 0 && (
          <p className='text-muted-foreground py-2 text-sm'>
            {t(
              'No group bindings yet. Add one and choose the corresponding upstream group.'
            )}
          </p>
        )}
      </div>
      <Button
        variant='outline'
        size='sm'
        disabled={mutation.isPending || bindings.length >= 200}
        onClick={() =>
          setBindings([
            ...bindings,
            {
              local_group: '',
              channel_id: 0,
              upstream_group: '',
              newRow: true,
              rowID: crypto.randomUUID(),
            },
          ])
        }
      >
        {t('Reuse an existing Key')}
      </Button>
    </>
  )
  return (
    <section className='gm-sync-panel' aria-label={t('Supply routes')}>
      <header className='gm-sync-head'>
        <span aria-hidden className='gm-directory-mark'>
          <SlidersHorizontal />
        </span>
        <div className='gm-sync-intro'>
          <div className='gm-heading-line'>
            <h3>{t('Group multiplier bindings')}</h3>
            <StatusBadge
              type='text'
              copyable={false}
              showDot
              variant={syncTone}
              label={t(syncLabel)}
            />
          </div>
          {fetchedAt && (
            <p>
              {t('Last successful read')} ·{' '}
              <time dateTime={fetchedAt.toISOString()}>
                {dateFormat.format(fetchedAt)}
              </time>
            </p>
          )}
        </div>
        <div className='gm-sync-actions'>
          <Button
            disabled={!changed || !valid || mutation.isPending}
            onClick={() => setConfirm(true)}
          >
            {props.state.inventory_keys
              ? t('Save sync and margin settings')
              : t('Save bindings and margin')}
          </Button>
          <Button
            variant='outline'
            disabled={
              props.stale ||
              changed ||
              !props.state.sync.enabled ||
              mutation.isPending
            }
            onClick={() => mutation.mutate('sync')}
          >
            <RefreshCw aria-hidden />
            {t('Sync bound multipliers now')}
          </Button>
        </div>
      </header>
      {props.stale && (
        <div role='alert' className='gm-notice text-destructive'>
          {t(
            'Saved bindings changed or could not be verified. Reload before saving.'
          )}
        </div>
      )}
      <div className='gm-sync-policy'>
        <div className='gm-policy-controls'>
          <Field className='gm-sync-margin'>
            <FieldLabel htmlFor='following-margin'>
              {t('Target margin (%)')}
            </FieldLabel>
            <Input
              id='following-margin'
              type='number'
              min={0}
              max={95}
              step='0.01'
              value={
                Number.isFinite(salePolicy.margin_bps)
                  ? salePolicy.margin_bps / 100
                  : ''
              }
              disabled={mutation.isPending}
              onChange={(event) =>
                setSalePolicy({
                  ...salePolicy,
                  margin_bps: Math.round(event.target.valueAsNumber * 100),
                })
              }
            />
          </Field>
          <div className='gm-sync-follow'>
            <Switch
              id='binding-auto-sync'
              checked={enabled}
              disabled={mutation.isPending}
              onCheckedChange={setEnabled}
            />
            <Label htmlFor='binding-auto-sync'>
              {t('Automatically follow upstream multipliers')}
            </Label>
          </div>
        </div>
        <details className='gm-fees'>
          <summary>
            <ChevronDown aria-hidden />
            {t('Fees, buffer and credit discount')}
          </summary>
          <FieldGroup className='grid gap-3 sm:grid-cols-3'>
            <Field>
              <FieldLabel htmlFor='following-receipts'>
                {t('Cash received per CNY of credit')}
              </FieldLabel>
              <Input
                id='following-receipts'
                inputMode='decimal'
                value={salePolicy.receipt_ratio}
                disabled={mutation.isPending}
                onChange={(event) =>
                  setSalePolicy({
                    ...salePolicy,
                    receipt_ratio: event.target.value,
                  })
                }
              />
            </Field>
            {(
              [
                { key: 'fee_bps', label: t('Payment fee (%)'), max: 50 },
                { key: 'buffer_bps', label: t('Cost buffer (%)'), max: 100 },
              ] as const
            ).map((field) => (
              <Field key={field.key}>
                <FieldLabel htmlFor={`following-${field.key}`}>
                  {field.label}
                </FieldLabel>
                <Input
                  id={`following-${field.key}`}
                  type='number'
                  min={0}
                  max={field.max}
                  step='0.01'
                  value={
                    Number.isFinite(salePolicy[field.key])
                      ? salePolicy[field.key] / 100
                      : ''
                  }
                  disabled={mutation.isPending}
                  onChange={(event) =>
                    setSalePolicy({
                      ...salePolicy,
                      [field.key]: Math.round(event.target.valueAsNumber * 100),
                    })
                  }
                />
              </Field>
            ))}
          </FieldGroup>
          <p className='text-muted-foreground text-xs'>
            {t(
              'The estimate includes credit discount, payment fees and cost buffer. Final charges use the server price book.'
            )}
          </p>
        </details>
      </div>
      {!props.state.pricing_ready && (
        <p className='bg-muted rounded-md p-3 text-sm'>
          {t(
            'Bindings can be saved now. Configure official models and product routes before accepting priced requests.'
          )}
        </p>
      )}
      <div className='gm-supply-list-head'>
        <div className='gm-heading-line'>
          <h4>
            {props.state.inventory_keys
              ? t('Sync bindings')
              : t('Supply routes')}
          </h4>
          <span className='gm-count'>
            {target && `${formatNumber(visible.length, locale)} / `}
            {formatNumber(bindings.length, locale)}
          </span>
        </div>
        <div className='gm-supply-tools'>
          <Button
            variant='outline'
            size='sm'
            disabled={feed.isFetching || mutation.isPending}
            onClick={() => void feed.refetch()}
          >
            <ArrowDownToLine aria-hidden />
            {t('Load upstream groups')}
          </Button>
          <Button
            variant='ghost'
            size='sm'
            disabled={mutation.isPending}
            onClick={props.onReload}
          >
            <RotateCcw aria-hidden />
            {t('Reload saved bindings')}
          </Button>
        </div>
      </div>
      {feed.isFetching && <LoadingState inline message={t('Loading...')} />}
      {feed.isError && (
        <p role='alert' className='text-destructive text-sm'>
          {t('Unable to read upstream public multipliers')}
        </p>
      )}
      {supplyFields}
      {duplicates && (
        <p role='alert' className='text-destructive text-sm'>
          {t(
            'Each local group and channel pair must be unique. One channel Key can bind only one upstream group.'
          )}
        </p>
      )}

      {props.state.sync.last_error && (
        <p role='alert' className='text-destructive text-sm'>
          {t(props.state.sync.last_error)}
        </p>
      )}
      {failure && (
        <p role='alert' className='text-destructive text-sm'>
          {failure}
        </p>
      )}

      {source && (
        <details className='gm-rate-catalog'>
          <summary>
            <ChevronDown aria-hidden />
            {t('Available upstream multipliers')}
          </summary>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {t(
              'Multipliers sync every minute and have no expiry. A failed sync or missing group pauses the affected routes.'
            )}
          </p>
          {updatedAt && (
            <p className='text-muted-foreground text-xs'>
              {t('Upstream update time')}: {dateFormat.format(updatedAt)}
            </p>
          )}
          <StaticDataTable
            data={source.groups}
            getRowKey={(row) => row.group}
            columns={[
              {
                id: 'group',
                header: t('Upstream group'),
                cell: (row) => row.group,
              },
              {
                id: 'rate',
                header: t('Public multiplier'),
                cell: (row) => (
                  <span className='font-mono'>{row.multiplier}×</span>
                ),
              },
            ]}
          />
        </details>
      )}
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={
          props.state.inventory_keys
            ? t('Save sync and margin settings')
            : t('Save bindings and margin?')
        }
        desc={
          props.state.inventory_keys
            ? t(
                'Only sync preferences and margin settings will change. Manage routes and inventory separately.'
              )
            : t(
                'Save supply credentials, model permissions, group bindings and margin together. Existing Keys stay unchanged when blank. This does not enable sales.'
              )
        }
        confirmText={t('Confirm save')}
        disabled={!valid}
        isLoading={mutation.isPending}
        handleConfirm={() => mutation.mutate('save')}
      >
        {changes.length > 0 && (
          <ul className='max-h-[42vh] divide-y overflow-y-auto text-sm'>
            {changes.map(({ label, before, after }) => (
              <li
                key={label}
                className='flex flex-wrap justify-between gap-2 py-2 wrap-anywhere'
              >
                <span>{label}</span>
                <span className='tabular-nums'>
                  {before} → <strong>{after}</strong>
                </span>
              </li>
            ))}
          </ul>
        )}
      </ConfirmDialog>
    </section>
  )
}

/** Display only supported model/group pairs. A failed save leaves the committed switch unchanged. */
export function ModelTariffs({
  state,
  tariffs,
  onSaved,
}: {
  tariffs?: import('../retail-pricing-api').RetailPriceBook['xing_model_tariffs']
  state: Pick<
    RetailBindingState,
    'model_tariff_choices' | 'server_time' | 'version'
  >
  onSaved: () => Promise<void>
}) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState<
    (ModelTariffChoice & { version: number }) | null
  >(null)
  const change = useMutation({
    mutationFn: (row: ModelTariffChoice & { version: number }) =>
      setModelTariff(row, row.version),
    onSuccess: async () => {
      setSelected(null)
      await onSaved()
    },
    onError: (error) => handleServerError(error),
  })
  return (
    <section
      className='space-y-3 border-t pt-4'
      aria-label={t('Follow upstream model prices')}
    >
      <div>
        <h3 className='font-medium'>{t('Follow upstream model prices')}</h3>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Follow upstream time bands for text and per-second resolution prices for video. Each request keeps its quoted price.'
          )}
        </p>
      </div>
      {state.model_tariff_choices?.map((row) => {
        const tariff = tariffs?.[row.product]?.[row.model]
        return (
          <div
            key={JSON.stringify([row.product, row.model])}
            className='flex items-center justify-between gap-3 border-t pt-2'
          >
            <div className='min-w-0'>
              <span className='text-muted-foreground text-xs'>
                {row.product_name || row.product}
              </span>
              <p className='text-sm break-all'>{row.model}</p>
              {row.enabled && row.video && tariff?.video_prices && (
                <p className='text-muted-foreground text-xs tabular-nums'>
                  {t('Upstream base price per second')} ·{' '}
                  {Object.entries(tariff.video_prices)
                    .map(([resolution, price]) => `${resolution} $${price}`)
                    .join(' · ')}
                </p>
              )}
              {row.enabled && !row.video && tariff && (
                <p className='text-muted-foreground text-xs tabular-nums'>
                  {t('Upstream base price · input / output per 1M tokens')} ·{' '}
                  {t('Peak hours')} ${tariff.peak.input} / ${tariff.peak.output}{' '}
                  · {t('Off-peak hours')} ${tariff.off_peak.input} / $
                  {tariff.off_peak.output}
                </p>
              )}
              {row.enabled &&
                (row.checked === 0 ||
                  state.server_time - row.checked >= 900) && (
                  <span className='text-destructive text-xs'>
                    {t('Pricing unavailable')}
                  </span>
                )}
            </div>
            <Switch
              checked={row.enabled}
              disabled={change.isPending}
              aria-label={`${row.product_name || row.product} · ${row.model}`}
              onCheckedChange={() =>
                setSelected({ ...row, version: state.version })
              }
            />
          </div>
        )
      })}
      <ConfirmDialog
        open={selected !== null}
        onOpenChange={(open) => {
          if (!open && !change.isPending) setSelected(null)
        }}
        title={t('Follow upstream model prices')}
        disabled={selected?.version !== state.version}
        desc={
          <>
            {selected?.product_name || selected?.product} · {selected?.model}
            <br />
            {selected &&
              selected.version !== state.version &&
              t('Prices changed. Reopen to review.')}
            {selected?.enabled &&
              t('New requests will use the local price book.')}
            {!selected?.enabled &&
              selected?.video &&
              t(
                'New requests will use the upstream price per second for each resolution.'
              )}
            {!selected?.enabled &&
              !selected?.video &&
              t('New requests will use the upstream time-based price.')}
          </>
        }
        confirmText={t('Confirm save')}
        isLoading={change.isPending}
        handleConfirm={() => {
          if (selected) change.mutate(selected)
        }}
      />
    </section>
  )
}
