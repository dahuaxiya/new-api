import {
  useIsMutating,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { GitFork, KeyRound, RefreshCw, Search, X } from 'lucide-react'
import { useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'
import {
  Popover,
  PopoverTrigger,
  PopoverContent,
} from '@/components/ui/popover'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { updateChannelStatus } from '@/features/channels/api'
import {
  CHANNEL_STATUS,
  CHANNEL_STATUS_LABELS,
} from '@/features/channels/constants'
import { channelsQueryKeys } from '@/features/channels/lib/channel-actions'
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
import {
  getRetailGroupBindings,
  reviewRetailGroupDeletion,
  reviewRetailGroupListing,
  type RetailBindingState,
  type RetailPriceBook,
  type RetailPricingState,
  type RetailCatalog,
} from '@/features/channels/retail-pricing-api'
import { RetailModelCard } from '@/features/pricing/components/retail-model-card'
import { configuredGroupIcon } from '@/features/pricing/lib/retail-model-brand'
import { routeReport, type Inventory } from '@/features/upstream-keys/coverage'
import { EditLibraryKeyButton } from '@/features/upstream-keys/library'
import { inventoryOptions } from '@/features/upstream-keys/route-inventory'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getLobeIcon } from '@/lib/lobe-icon'
import { requireServerSuccess } from '@/lib/server-error-message'

import { GroupModelDialog } from './group-model-dialog'
import { GroupOrderHandle } from './group-order-handle'
import { RenameGroupButton } from './linked-group-names'
import type { QuoteCoverage, ReviewHandler } from './quote-coverage'
import { useSaveGroupOrder } from './use-save-group-order'

type Product = RetailPriceBook['products'][number]
type DirectoryProps = {
  diagnostics?: Map<string, QuoteCoverage>
  quoteUnavailable?: boolean
  onReview?: ReviewHandler
  offers?: RetailCatalog['products']
  refreshing?: boolean
  identity: string
  multipliers?: Record<string, string> | null
  orderState?: RetailPricingState
  book?: RetailPriceBook
  version?: number
  supply?: RetailBindingState
  priceError: boolean
  supplyError: boolean
  retryPrices: () => void
  retrySupply: () => void
  publishButton: ReactNode
  onEdit: (product: Product, trigger: HTMLElement) => void
}

/** 按渠道号合并各类供货资料；列表展示与写后核对使用同一份状态来源。
 * @param supply 当前管理员可见的供货资料，加载失败时无法判断状态。
 * @return 包含停用线路的渠道索引。
 */
function routeChannels(supply?: RetailBindingState) {
  return new Map(
    [
      ...(supply?.channels ?? []),
      ...(supply?.routing_channels ?? []),
      ...(supply?.rate_channels ?? []),
    ].map((channel) => [channel.id, channel])
  )
}

/** 从价表取实际请求线路，从渠道取配置开关。定价来源可以不接请求。
 * @param book 正式价表，旧商品可能没有库存编号或绑定记录。
 * @param supply 本次读取的供货配置。未返回的渠道保持未知。
 * @return 按原有商品及线路顺序排列的显示资料。
 */
function directoryGroups(book?: RetailPriceBook, supply?: RetailBindingState) {
  const channels = routeChannels(supply)
  const keys = new Map(supply?.inventory_keys?.map((key) => [key.id, key]))
  const bindings = new Map(
    book?.group_bindings?.map((item) => [
      `${item.local_group}/${item.channel_id}`,
      item.upstream_group,
    ])
  )
  return (book?.products ?? []).map((product) => {
    const routes = (product.routes ?? []).map((route) => {
      const channel = channels.get(route.channel_id)
      const keyId = route.library_id || channel?.library_id
      const key = keyId ? keys.get(keyId) : undefined
      const upstream =
        key?.upstream_group ||
        bindings.get(`${product.binding_group}/${route.channel_id}`)
      // 旧记录的渠道号和库存 Key 编号来自两张表，不能用渠道号冒充 Key。
      return {
        channelId: route.channel_id,
        keyId,
        keyName: key?.name,
        channelName: channel?.name,
        site: channel && channels.get(channel.site_id)?.name,
        upstream,
        status: channel?.status ?? CHANNEL_STATUS.UNKNOWN,
      }
    })
    const anchor = channels.get(product.rate_source_channel_id ?? 0)
    const sourceID = product.rate_source_key_id || anchor?.library_id
    const sourceKey = sourceID ? keys.get(sourceID) : undefined
    return {
      product,
      routes,
      sourceID,
      sourceKey,
      icon: configuredGroupIcon(product, book),
    }
  })
}

type GroupRow = ReturnType<typeof directoryGroups>[number]

/** 只允许更改服务端已识别的开关状态，包括重新启用自动停用的线路。
 * @param status 服务端状态，未知或缺失时禁用操作。
 * @return 管理员是否可以设置该线路的启停状态。
 */
function canChangeStatus(status?: number): boolean {
  return (
    status === CHANNEL_STATUS.ENABLED ||
    status === CHANNEL_STATUS.MANUAL_DISABLED ||
    status === CHANNEL_STATUS.AUTO_DISABLED
  )
}

type SwitchTarget = { channelId: number; enabled: boolean }
type ListingTarget = { product: Product; version: number; remove: boolean }
type SwitchControls = {
  pendingId?: number
  onToggle: (target: SwitchTarget) => void
}

/** 点击和键盘通过 Switch 切换；横向拖动按方向提交，沿用线路停用确认及服务端回读。
 * @param props 当前线路的已保存状态，以及列表统一的提交入口。
 * @return 仅在状态已知时使用的线路开关。
 */
function RouteSwitch(props: {
  channelId: number
  enabled: boolean
  label: string
  controls: SwitchControls
}) {
  const start = useRef<number | null>(null)
  const dragged = useRef(false)
  const { channelId, enabled, controls } = props
  return (
    <Switch
      className='gm-route-switch'
      checked={enabled}
      disabled={controls.pendingId !== undefined}
      aria-busy={controls.pendingId === channelId}
      aria-label={props.label}
      onPointerDown={(event) => {
        if (!event.isPrimary || event.button !== 0) return
        dragged.current = false
        start.current = event.clientX
        event.currentTarget.setPointerCapture(event.pointerId)
      }}
      onPointerMove={(event) => {
        if (!event.isPrimary || start.current === null) return
        const distance = event.clientX - start.current
        const offset = Math.max(0, Math.min(16, (enabled ? 16 : 0) + distance))
        event.currentTarget.style.setProperty(
          '--gm-thumb-offset',
          `${offset}px`
        )
      }}
      onPointerCancel={(event) => {
        start.current = null
        event.currentTarget.style.removeProperty('--gm-thumb-offset')
      }}
      onPointerUp={(event) => {
        if (!event.isPrimary || start.current === null) return
        const distance = event.clientX - start.current
        start.current = null
        event.currentTarget.style.removeProperty('--gm-thumb-offset')
        if (Math.abs(distance) < 7) return
        dragged.current = true
        if (distance > 0 !== enabled && controls.pendingId === undefined) {
          controls.onToggle({ channelId, enabled: distance > 0 })
        }
      }}
      onClickCapture={(event) => {
        // 浏览器在拖动结束后还会派发 click，不能让它再反向切换一次。
        if (event.detail && dragged.current) {
          event.preventDefault()
          event.stopPropagation()
        }
        dragged.current = false
      }}
      onCheckedChange={(next) =>
        controls.onToggle({ channelId, enabled: next })
      }
    />
  )
}

/** 缺价项优先，已报价项直接复用广场卡片，避免另算分组售价和上下文阶梯。
 * @param props 同版正式线路、公开报价与工作区定位入口。
 * @return 按本站模型聚合的报价清单，展开后仅渲染当前选中的价格卡。
 */
function QuoteDetails(props: {
  product: Product
  coverage: QuoteCoverage
  offers?: RetailCatalog['products'][number]['models']
  onReview?: ReviewHandler
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [open, setOpen] = useState(false)
  const [selected, setSelected] = useState<string>()
  const { quoted, total, missing } = props.coverage
  const { product } = props
  const reasons = {
    expired: t('Base price expired'),
    paused: t('Missing from upstream catalog'),
    tariff: t('Upstream price unavailable'),
    check: t('Check routes and purchase rates'),
  }
  const label = `${t('Quotable')} ${formatNumber(quoted, locale)} / ${formatNumber(total, locale)}`
  if (props.coverage.allWithdrawn) {
    return (
      <small className='text-muted-foreground block'>
        {t('All models withdrawn')}
      </small>
    )
  }
  if (!total) {
    return (
      <small className='text-destructive block'>
        {t('No models configured')}
      </small>
    )
  }
  // 只在打开时构造详情，避免长目录逐行生成所有模型的价格卡。
  const rows = open
    ? [
        ...missing.map((item) => ({ ...item, offer: undefined })),
        ...(props.offers ?? []).map((offer) => ({
          id: offer.id,
          offer,
          reason: undefined,
          alsoPaused: undefined,
        })),
      ]
    : []
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            variant='link'
            size='sm'
            className='h-auto p-0 text-xs underline decoration-dotted underline-offset-4'
            aria-label={`${label} · ${product.name}`}
          />
        }
      >
        <span
          className={
            missing.length ? 'text-destructive' : 'text-muted-foreground'
          }
        >
          {label}
        </span>
      </PopoverTrigger>
      <PopoverContent
        align='start'
        className='w-[28rem] max-w-[94vw] gap-1 p-3'
      >
        <strong className='wrap-anywhere'>
          {product.name} · {t('Quotable / configured')}
        </strong>
        <ul className='max-h-[min(64vh,36rem)] divide-y overflow-y-auto overscroll-contain'>
          {rows.map(({ id, offer, reason, alsoPaused }) => {
            const routes = product.routes.filter((r) =>
              Object.hasOwn(r.models, id)
            )
            // 线路缺价不一定有同步绑定。只有明确暂停的模型才直接定位同步表单。
            const actions = {
              expired: { section: 'pricing', action: t('Automatic pricing') },
              tariff: { section: 'pricing', action: t('Automatic pricing') },
              paused: { section: 'routes', action: t('Sync bindings') },
              check: { section: 'supply', action: t('Supply routes') },
            } as const
            const { section, action } = actions[reason ?? 'check']
            return (
              <li key={id} className='space-y-2 py-3 text-xs'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <div className='min-w-0 space-y-1 wrap-anywhere'>
                    <b className='text-sm'>{id}</b>
                    {reason && (
                      <div className='text-destructive'>
                        {reasons[reason]}
                        {alsoPaused && <div>{reasons.paused}</div>}
                      </div>
                    )}
                    {routes.map((route) => (
                      <div
                        key={route.channel_id}
                        className='text-muted-foreground'
                      >
                        {t('Channel')} #{route.channel_id}
                        {route.models[id] !== id && ` → ${route.models[id]}`}
                      </div>
                    ))}
                  </div>
                  {offer ? (
                    <Button
                      size='sm'
                      variant='outline'
                      aria-expanded={selected === id}
                      aria-label={`${t('View details')} · ${id}`}
                      onClick={() =>
                        setSelected(selected === id ? undefined : id)
                      }
                    >
                      {t('Model prices')}
                    </Button>
                  ) : (
                    props.onReview && (
                      <Button
                        size='sm'
                        variant='outline'
                        aria-label={`${action} · ${id}`}
                        onClick={() => {
                          setOpen(false)
                          props.onReview?.(section, {
                            productId: product.id,
                            model: id,
                            name: product.name,
                            binding: product.binding_group,
                            channels: routes.map((r) => r.channel_id),
                          })
                        }}
                      >
                        {action}
                      </Button>
                    )
                  )}
                </div>
                {offer && selected === id && <RetailModelCard model={offer} />}
              </li>
            )
          })}
        </ul>
      </PopoverContent>
    </Popover>
  )
}

/** 预演停用对每个本站模型的影响。未知开关单独标记，不能当成可靠备用或确定中断。
 * @param props 全部正式分组和即将停用的渠道，不受列表筛选影响。
 * @return 无已启用替代线路、状态待核实的模型清单。这里只判断配置，不承诺请求成功。
 */
function DisableImpact(props: {
  groups: GroupRow[]
  channelId: number
  inventory: Inventory
}) {
  const { t } = useTranslation()
  const impact = props.groups.flatMap(({ product }) => {
    if (product.withdrawn) return []
    const rows = routeReport(
      product,
      props.channelId,
      props.inventory.channels ?? [],
      props.inventory.targets
    )
    // 上游模型名可能已改动，不能仅凭备用渠道开关判定有覆盖。
    const lost = rows
      .filter((r) => !r.alternatives.length && !r.uncertain)
      .map((r) => r.model)
    const unknown = rows.filter((r) => r.uncertain).map((r) => r.model)
    return lost.length || unknown.length ? [{ product, lost, unknown }] : []
  })
  if (!impact.length) return null
  return (
    <div className='bg-muted max-h-[40vh] space-y-3 overflow-y-auto rounded-lg p-3 text-sm wrap-anywhere'>
      {impact.map(({ product, lost, unknown }) => (
        <div key={product.id}>
          <strong>{product.name}</strong>
          {!!lost.length && (
            <div>
              <span className='text-destructive'>
                {t('No enabled route after disabling')}
              </span>
              <p>{lost.join(', ')}</p>
            </div>
          )}
          {!!unknown.length && (
            <div>
              {t('Backup status unknown')}
              <p>{unknown.join(', ')}</p>
            </div>
          )}
        </div>
      ))}
    </div>
  )
}

/** 同一组的多条线路共享组名和编辑按钮，手机上每条线路的状态仍贴着自己的 Key。
 * @param props 商品、对应线路及操作入口。非公开或没有绑定组的商品仅展示。
 * @return 该商品的表格行组，空线路也保留商品。
 */
function ProductRows(props: {
  group: GroupRow
  prices?: RetailPriceBook['models']
  coverage?: QuoteCoverage
  offers?: RetailCatalog['products'][number]['models']
  onReview?: DirectoryProps['onReview']
  version?: number
  handle?: ReactNode
  identity: string
  factor?: string
  supplyState: 'loading' | 'error' | 'ready'
  controls: SwitchControls
  onEdit: DirectoryProps['onEdit']
  onListing?: (product: Product, remove: boolean) => void
}) {
  const { t, i18n } = useTranslation()
  const { product, routes, sourceID, sourceKey } = props.group
  const anchor = product.rate_source_channel_id
  const pricingOnly =
    !product.fixed_sale_multiplier &&
    !!anchor &&
    !routes.some((route) => route.channelId === anchor)
  const exact = props.factor
  // 列表倍率最多三位小数；详情仍可核对历史报价的原值。
  const short =
    exact &&
    new Intl.NumberFormat(
      toIntlLocale(i18n.resolvedLanguage || i18n.language),
      { maximumFractionDigits: 3, useGrouping: false }
    ).format(Number(exact))
  const lines = routes.length ? routes : [undefined]
  let listingLabel = product.public ? null : t('Restricted access')
  if (product.withdrawn) listingLabel = t('Withdrawn')
  return (
    <TableBody className='gm-product'>
      {lines.map((route, index) => (
        <TableRow className='gm-row' key={route?.channelId ?? 'empty'}>
          {index === 0 && (
            <TableHead
              className='gm-group'
              scope='rowgroup'
              rowSpan={lines.length}
            >
              <div className='gm-group-label'>
                {props.handle}
                <span
                  className='gm-group-logo'
                  aria-hidden
                  title={props.group.icon}
                >
                  {getLobeIcon(props.group.icon, 18)}
                </span>
                <div>
                  <div className='gm-name-line'>
                    <span className='gm-group-name'>{product.name}</span>
                    {product.public &&
                      product.binding_group &&
                      props.version !== undefined && (
                        <RenameGroupButton
                          id={product.id}
                          name={product.name}
                          version={props.version}
                        />
                      )}
                  </div>
                  {props.coverage && (
                    <QuoteDetails
                      product={product}
                      offers={props.offers}
                      coverage={props.coverage}
                      onReview={props.onReview}
                    />
                  )}
                  {listingLabel && (
                    <small className='gm-listing'>{listingLabel}</small>
                  )}
                </div>
              </div>
            </TableHead>
          )}
          {index === 0 && (
            <TableCell className='gm-rate' rowSpan={lines.length}>
              <span className='gm-rate-label'>{t('Selling multiplier')} </span>
              {anchor || product.fixed_sale_multiplier ? (
                <Popover>
                  <PopoverTrigger
                    render={
                      <Button
                        variant='ghost'
                        size='sm'
                        className='gm-rate-trigger'
                        data-missing={!exact}
                        aria-label={`${t('Selling multiplier')} · ${product.name} · ${exact ? `${exact}×` : t('Rate unavailable')}`}
                      />
                    }
                  >
                    {exact ? `${short}×` : t('Rate unavailable')}
                  </PopoverTrigger>
                  <PopoverContent className='w-auto max-w-72 space-y-2 text-sm'>
                    <div>
                      <span className='text-muted-foreground'>
                        {t('Selling multiplier')}
                      </span>{' '}
                      <strong className='tabular-nums'>
                        {exact ? `${exact}×` : t('Rate unavailable')}
                      </strong>
                    </div>
                    <div>
                      {product.fixed_sale_multiplier ? (
                        t('Fixed selling multiplier')
                      ) : (
                        <>
                          {t('Selling multiplier source')}:{' '}
                          {sourceID
                            ? `${sourceKey?.name ?? t('Inventory Key')} #${sourceID}`
                            : `${t('Channel')} #${anchor}`}
                        </>
                      )}
                    </div>
                    {pricingOnly && (
                      <div className='text-muted-foreground'>
                        {t('Pricing only')}
                      </div>
                    )}
                  </PopoverContent>
                </Popover>
              ) : (
                <span className='gm-variable'>{t('Route-based rate')}</span>
              )}
              {pricingOnly && (
                <small className='gm-rate-origin'>
                  {sourceID ? (
                    <EditLibraryKeyButton
                      identity={props.identity}
                      id={sourceID}
                      label={`${t('Edit Key')} · ${t('Selling multiplier source')} #${sourceID}`}
                    >
                      {t('Pricing only')} · #{sourceID}
                    </EditLibraryKeyButton>
                  ) : (
                    <>
                      {t('Pricing only')} · {t('Channel')} #{anchor}
                    </>
                  )}
                </small>
              )}
            </TableCell>
          )}
          <TableCell className='gm-key'>
            {route ? (
              <div className='gm-binding'>
                {route.keyId ? (
                  <EditLibraryKeyButton
                    id={route.keyId}
                    identity={props.identity}
                    label={`${t('Edit Key')} · ${route.keyName || t('Inventory Key')} #${route.keyId}`}
                  >
                    <span className='gm-key-id'>
                      <KeyRound aria-hidden />#{route.keyId}
                    </span>
                    {route.keyName && <span>{route.keyName}</span>}
                  </EditLibraryKeyButton>
                ) : (
                  <span className='gm-legacy'>
                    {t('Channel')} #{route.channelId}
                  </span>
                )}
              </div>
            ) : (
              <span className='text-muted-foreground'>
                {t('No routes configured')}
              </span>
            )}
            {route?.keyId && (
              <div className='text-muted-foreground text-xs'>
                {route.site && <span>{route.site} · </span>}
                <span>
                  {t('Channel')} #{route.channelId}
                </span>
              </div>
            )}
          </TableCell>
          <TableCell className='gm-upstream'>
            <span className='gm-narrow-label' aria-hidden>
              {t('Upstream group')}{' '}
            </span>
            <span>{route?.upstream || '—'}</span>
          </TableCell>
          <TableCell className='gm-state'>
            {route && canChangeStatus(route.status) && (
              <span className='inline-flex items-center gap-2 whitespace-nowrap'>
                <RouteSwitch
                  channelId={route.channelId}
                  enabled={route.status === CHANNEL_STATUS.ENABLED}
                  label={`${t('Configured route status')} · ${product.name} · #${route.channelId}`}
                  controls={props.controls}
                />
                {props.controls.pendingId === route.channelId && (
                  <span className='text-muted-foreground text-xs' role='status'>
                    {t('Saving...')}
                  </span>
                )}
                {props.controls.pendingId !== route.channelId && (
                  <span className='text-muted-foreground text-xs'>
                    {t(
                      CHANNEL_STATUS_LABELS[
                        route.status as keyof typeof CHANNEL_STATUS_LABELS
                      ]
                    )}
                  </span>
                )}
              </span>
            )}
            {route && !canChangeStatus(route.status) && (
              <span className='gm-route-unavailable'>
                {props.supplyState === 'loading' && t('Loading...')}
                {props.supplyState === 'error' && t('Could not load status')}
                {props.supplyState === 'ready' && (
                  <>
                    <span>{t('Status not reported')}</span>{' '}
                    <a href={`/channels?filter=%22${route.channelId}%22`}>
                      {t('Channel')} #{route.channelId}
                    </a>
                  </>
                )}
              </span>
            )}
            {!route && '—'}
          </TableCell>
          {index === 0 && (
            <TableCell className='gm-action' rowSpan={lines.length}>
              {product.public &&
                product.binding_group &&
                !product.withdrawn &&
                props.version !== undefined && (
                  <GroupModelDialog
                    product={product}
                    version={props.version}
                    prices={props.prices ?? []}
                    coverage={props.coverage}
                  />
                )}
              {product.public &&
                product.binding_group &&
                !product.withdrawn && (
                  <Button
                    variant='ghost'
                    size='sm'
                    aria-label={`${t('Configure routes')} · ${product.name}`}
                    onClick={(event) =>
                      props.onEdit(product, event.currentTarget)
                    }
                  >
                    {t('Configure routes')}
                  </Button>
                )}
              {product.public && product.binding_group && props.onListing && (
                <Button
                  variant='ghost'
                  size='sm'
                  aria-label={`${t(product.withdrawn ? 'Relist group' : 'Withdraw group')} · ${product.name}`}
                  onClick={() => props.onListing?.(product, false)}
                >
                  {t(product.withdrawn ? 'Relist group' : 'Withdraw group')}
                </Button>
              )}
              {product.public &&
                product.binding_group &&
                product.withdrawn &&
                props.onListing && (
                  <Button
                    variant='ghost'
                    size='sm'
                    aria-label={`${t('Delete group')} · ${product.name}`}
                    onClick={() => props.onListing?.(product, true)}
                  >
                    {t('Delete group')}
                  </Button>
                )}
              {(!product.public || !product.binding_group) && (
                <span className='gm-variable'>{t('View only')}</span>
              )}
            </TableCell>
          )}
        </TableRow>
      ))}
    </TableBody>
  )
}

/** 展示已发布的调用分组。搜索命中一条线路时保留整组，方便对照备用线路。
 * @param props 正式价表与库存元数据分别加载，失败时可单独重试。
 * @return 可搜索的路由目录和上架入口。
 */
export function PublishedGroupDirectory(props: DirectoryProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [search, setSearch] = useState('')
  const [filter, setFilter] = useState('all')
  const groups = useMemo(
    () => directoryGroups(props.book, props.supply),
    [props.book, props.supply]
  )
  const client = useQueryClient()
  const [confirm, setConfirm] = useState<SwitchTarget | null>(null)
  const [listing, setListing] = useState<ListingTarget | null>(null)
  const statusKey = ['retail-group-bindings', props.identity]
  // 仅在停用确认时读取出站映射。即便缓存有旧值，也必须等本次核对结束。
  const check = useQuery({
    ...inventoryOptions(props.identity),
    enabled: !!confirm && !confirm.enabled,
  })
  const snapshot = check.data
  const changed =
    !!confirm &&
    !confirm.enabled &&
    !!snapshot &&
    (snapshot.version !== props.version ||
      !snapshot.channels?.some(
        (c) => c.id === confirm.channelId && c.status === CHANNEL_STATUS.ENABLED
      ))
  const blocked =
    !!confirm &&
    !confirm.enabled &&
    (check.isFetching ||
      check.isError ||
      !snapshot ||
      changed ||
      props.priceError ||
      props.supplyError)
  const listingChange = useMutation({
    retry: false,
    mutationFn: ({
      target,
      reviewedKeys,
    }: {
      target: ListingTarget
      reviewedKeys?: number
    }) => {
      const input = {
        product_id: target.product.id,
        expected_version: target.version,
        reviewed_keys: reviewedKeys,
      }
      return target.remove
        ? reviewRetailGroupDeletion(input)
        : reviewRetailGroupListing({
            ...input,
            withdrawn: !target.product.withdrawn,
          })
    },
    onSuccess: async (_, { target, reviewedKeys }) => {
      if (reviewedKeys === undefined) return
      void refreshRetailCatalogs(client)
      await Promise.all(
        [
          ['retail-pricing'],
          ['retail-key-library'],
          ['upstream-keys'],
          statusKey,
        ].map((queryKey) => client.invalidateQueries({ queryKey }))
      )
      setListing(null)
      let message = t('Group withdrawn')
      if (target.remove) message = t('Group deleted')
      else if (target.product.withdrawn) message = t('Group relisted')
      toast.success(message)
    },
    onError: (error, { target }) => {
      handleServerError(
        error,
        t(
          target.remove
            ? 'Could not delete group'
            : 'Could not change group listing'
        )
      )
      setListing(null)
      void client.invalidateQueries({ queryKey: ['retail-pricing'] })
    },
  })
  const change = useMutation({
    retry: false,
    mutationFn: async (target: SwitchTarget) => {
      const status = target.enabled
        ? CHANNEL_STATUS.ENABLED
        : CHANNEL_STATUS.MANUAL_DISABLED
      requireServerSuccess(await updateChannelStatus(target.channelId, status))
      // 状态接口的 success 不能区分重复设置和未能持久化；必须回读真实线路。
      // 取消点击前发起的读，避免它覆盖这次变更，或被 fetchQuery 复用为验收结果。
      await client.cancelQueries({ queryKey: statusKey, exact: true })
      const saved = await client.fetchQuery({
        queryKey: statusKey,
        queryFn: ({ signal }) => getRetailGroupBindings(signal),
        staleTime: 0,
        retry: false,
      })
      if (routeChannels(saved).get(target.channelId)?.status !== status) {
        throw new Error('Failed to update channel')
      }
    },
    onSuccess: (_, target) =>
      toast.success(
        t(
          target.enabled
            ? 'Channel enabled successfully'
            : 'Channel disabled successfully'
        )
      ),
    onError: (error) => {
      handleServerError(error, t('Failed to update channel'))
      // 网络异常时写入结果不确定；恢复以服务端为准，不自行翻转或重试写请求。
      void client.invalidateQueries({ queryKey: statusKey, exact: true })
    },
    onSettled: () => {
      void refreshRetailCatalogs(client)
      for (const key of [
        channelsQueryKeys.all,
        ['retail-supplies'],
        ['retail-key-library'],
        ['upstream-keys'],
      ]) {
        void client.invalidateQueries({ queryKey: key })
      }
    },
  })
  // 一个渠道可能供多个分组使用。即使列表已搜索过滤，确认框也要列出所有引用它的分组。
  const consumers = new Map<number, Set<string>>()
  for (const group of groups) {
    for (const route of group.routes) {
      const names = consumers.get(route.channelId) ?? new Set<string>()
      names.add(group.product.name)
      consumers.set(route.channelId, names)
    }
  }
  const controls: SwitchControls = {
    pendingId: change.isPending ? change.variables.channelId : undefined,
    onToggle: (target) => {
      if (change.isPending) return
      if (!target.enabled || (consumers.get(target.channelId)?.size ?? 0) > 1) {
        setConfirm(target)
      } else change.mutate(target)
    },
  }
  const query = search.trim().toLowerCase()
  // 每项统计的是分组，过期和暂停可能发生在同一组。没有同版目录时不显示零值。
  const rows = [...(props.diagnostics ?? [])]
  const scopes = [
    { id: 'all', label: t('All'), ids: groups.map((g) => g.product.id) },
    {
      id: 'issues',
      label: t('Issues only'),
      ids: rows
        .filter(([, r]) => !r.allWithdrawn && (!r.total || r.missing.length))
        .map(([id]) => id),
    },
    {
      id: 'empty',
      label: t('No public quotes'),
      ids: rows
        .filter(([, r]) => !r.allWithdrawn && !r.quoted)
        .map(([id]) => id),
    },
    {
      id: 'expired',
      label: t('Base price expired'),
      ids: rows
        .filter(([, r]) => r.missing.some((m) => m.reason === 'expired'))
        .map(([id]) => id),
    },
    {
      id: 'paused',
      label: t('Paused by model sync'),
      ids: rows
        .filter(([, r]) =>
          r.missing.some((m) => m.reason === 'paused' || m.alsoPaused)
        )
        .map(([id]) => id),
    },
    {
      id: 'withdrawn',
      label: t('Withdrawn'),
      ids: groups.filter((g) => g.product.withdrawn).map((g) => g.product.id),
    },
  ]
  const scope = scopes.find((s) => s.id === filter && s.ids.length) ?? scopes[0]
  const matches = new Set(scope.ids)
  const total = rows.reduce((sum, [, row]) => sum + row.total, 0)
  const quoted = rows.reduce((sum, [, row]) => sum + row.quoted, 0)
  const save = useSaveGroupOrder()
  const busy = useIsMutating({ mutationKey: ['group-display-order'] }) > 0
  // 过滤后的相邻行可能隔着其他分组，只有完整、同版本的展示顺序才能拖动。
  const state = props.orderState
  const sortable =
    !query &&
    scope.id === 'all' &&
    state?.display_product_ids?.length === groups.length &&
    groups.length > 1 &&
    groups.every(
      ({ product }, i) => product.id === state.display_product_ids?.[i]
    )
  const visible = groups.filter(
    ({ product, routes, sourceID, sourceKey }) =>
      matches.has(product.id) &&
      (!query ||
        [
          ...product.routes.flatMap((route) =>
            Object.entries(route.models ?? {}).flat()
          ),
          product.rate_source_channel_id
            ? `${t('Channel')} #${product.rate_source_channel_id}`
            : undefined,
          product.name,
          product.binding_group,
          sourceID ? `#${sourceID}` : undefined,
          sourceKey?.name,
          sourceKey?.upstream_group,
          ...routes.flatMap((line) => [
            line.keyName,
            line.upstream,
            line.channelName,
            line.site,
            `${t('Channel')} #${line.channelId}`,
            line.keyId ? `Key #${line.keyId}` : undefined,
          ]),
        ].some((value) => value?.toLowerCase().includes(query)))
  )
  let supplyState: 'error' | 'loading' | 'ready' = props.supply
    ? 'ready'
    : 'loading'
  if (props.supplyError) supplyState = 'error'
  let listingDescription = t('Checking affected API Keys…')
  if (listing && listing.version !== props.version) {
    listingDescription = t('Retail pricing changed. Reload before saving.')
  } else if (listing && listingChange.data) {
    const count = listingChange.data.keys
    if (listing.remove) {
      listingDescription =
        count > 0
          ? t(
              'Move the {{count}} bound API Keys to another group before deleting.',
              { count }
            )
          : t(
              'This removes the group and its supply bindings. Inventory Keys and billing history are retained.'
            )
    } else {
      listingDescription = t(
        listing.product.withdrawn
          ? 'Relisting makes this group available again. Bound API Keys: {{count}}.'
          : 'New calls on this group will be blocked. Bound API Keys: {{count}}. Keys and billing history are retained.',
        { count }
      )
    }
  }
  const listingLabel = listing?.remove
    ? t('Delete group')
    : t(listing?.product.withdrawn ? 'Relist group' : 'Withdraw group')
  return (
    <section className='gm-directory' aria-label={t('Retail call groups')}>
      {listing && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open && !listingChange.isPending) setListing(null)
          }}
          title={`${listingLabel} · ${listing.product.name}`}
          desc={listingDescription}
          confirmText={listingLabel}
          destructive={listing.remove || !listing.product.withdrawn}
          isLoading={listingChange.isPending}
          disabled={
            listingChange.data === undefined ||
            (listing.remove && listingChange.data.keys > 0) ||
            listing.version !== props.version
          }
          handleConfirm={() => {
            const reviewedKeys = listingChange.data?.keys
            if (
              reviewedKeys === undefined ||
              (listing.remove && reviewedKeys > 0) ||
              listing.version !== props.version
            ) {
              return
            }
            // 提交服务端预览的数量和原版本，后台刷新后必须重新打开确认。
            listingChange.mutate({ target: listing, reviewedKeys })
          }}
        />
      )}
      {confirm && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setConfirm(null)
          }}
          title={`${t(confirm.enabled ? 'Enable' : 'Disable')} · ${t('Channel')} #${confirm.channelId}`}
          desc={t('This changes the route for these call groups: {{groups}}.', {
            groups: [...(consumers.get(confirm.channelId) ?? [])].join(', '),
          })}
          confirmText={t(confirm.enabled ? 'Enable' : 'Disable')}
          destructive={!confirm.enabled}
          disabled={blocked}
          handleConfirm={() => {
            if (blocked) return
            setConfirm(null)
            // 对话框打开期间可能发生后台刷新；消失、未知或已达目标的线路无需再写。
            const latest = routeChannels(props.supply).get(
              confirm.channelId
            )?.status
            if (
              change.isPending ||
              !consumers.has(confirm.channelId) ||
              !canChangeStatus(latest)
            ) {
              return
            }
            if ((latest === CHANNEL_STATUS.ENABLED) !== confirm.enabled) {
              change.mutate(confirm)
            }
          }}
        >
          {!confirm.enabled &&
            (blocked ? (
              <div role='status'>
                {check.isFetching && t('Loading...')}
                {!check.isFetching &&
                  t(
                    changed
                      ? 'Retail pricing changed. Reload before saving.'
                      : 'Could not load status'
                  )}
                {!check.isFetching && (
                  <Button
                    variant='outline'
                    size='sm'
                    onClick={() => {
                      props.retryPrices()
                      props.retrySupply()
                      void check.refetch()
                    }}
                  >
                    {t('Refresh')}
                  </Button>
                )}
              </div>
            ) : (
              snapshot && (
                <>
                  <DisableImpact
                    inventory={snapshot}
                    groups={groups}
                    channelId={confirm.channelId}
                  />
                  <p className='text-muted-foreground text-xs'>
                    {t(
                      'Coverage reflects configuration only. Upstream availability may vary.'
                    )}
                  </p>
                </>
              )
            ))}
        </ConfirmDialog>
      )}
      <header className='gm-directory-head'>
        <div className='gm-directory-title'>
          <span className='gm-directory-mark' aria-hidden>
            <GitFork />
          </span>
          <div>
            <div className='gm-heading-line'>
              <h3>{t('Retail call groups')}</h3>
              {props.book && (
                <span className='gm-count'>
                  {formatNumber(groups.length, locale)}
                </span>
              )}
            </div>
            {props.version !== undefined && (
              <p>
                {t('Price version')} {props.version}
              </p>
            )}
          </div>
        </div>
        {!props.priceError && groups.length > 0 && (
          <div className='gm-tools'>
            <InputGroup className='gm-search'>
              <InputGroupAddon>
                <Search aria-hidden />
              </InputGroupAddon>
              <InputGroupInput
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                aria-label={t('Find a group or Key')}
                placeholder={t('Group, model, Key or channel')}
              />
              {search && (
                <InputGroupAddon align='inline-end'>
                  <InputGroupButton
                    size='icon-xs'
                    aria-label={t('Clear search')}
                    onClick={() => setSearch('')}
                  >
                    <X aria-hidden />
                  </InputGroupButton>
                </InputGroupAddon>
              )}
            </InputGroup>
            {query && (
              <span role='status' className='gm-results'>
                {formatNumber(visible.length, locale)} /{' '}
                {formatNumber(groups.length, locale)}
              </span>
            )}
          </div>
        )}
        <div className='gm-publish flex items-center gap-2'>
          <Button
            size='icon'
            variant='outline'
            aria-label={t('Refresh')}
            disabled={props.refreshing}
            onClick={() => {
              props.retryPrices()
              props.retrySupply()
            }}
          >
            <RefreshCw
              className={props.refreshing ? 'motion-safe:animate-spin' : ''}
              aria-hidden
            />
          </Button>
          {props.publishButton}
        </div>
      </header>
      {!props.priceError && props.quoteUnavailable && (
        <div role='status' className='gm-notice'>
          {t('Quotes could not be verified. Refresh both catalogs.')}
          <Button size='sm' variant='outline' onClick={props.retryPrices}>
            {t('Retry')}
          </Button>
        </div>
      )}
      {!props.priceError && groups.length > 0 && (
        <div className='gm-overview'>
          {props.diagnostics && total > 0 && (
            <div className='gm-coverage'>
              <span>{t('Public quotes / configured')}</span>
              <b>
                {formatNumber(quoted, locale)} / {formatNumber(total, locale)}
              </b>
              <div aria-hidden>
                <span style={{ width: `${(quoted / total) * 100}%` }} />
              </div>
            </div>
          )}
          <div
            className='flex flex-wrap gap-1.5'
            role='group'
            aria-label={t('Retail call groups')}
          >
            {scopes
              .filter((s) => s.id === 'all' || s.ids.length > 0)
              .map((s) => (
                <Button
                  key={s.id}
                  variant={scope === s ? 'default' : 'outline'}
                  size='sm'
                  aria-pressed={scope === s}
                  onClick={() => setFilter(scope === s ? 'all' : s.id)}
                >
                  {s.label}{' '}
                  <span className='tabular-nums opacity-75'>
                    {formatNumber(s.ids.length, locale)}
                  </span>
                </Button>
              ))}
          </div>
        </div>
      )}
      {props.priceError && (
        <ErrorState
          title={t('Failed to load pricing')}
          onRetry={props.retryPrices}
        />
      )}
      {!props.priceError && !props.book && (
        <div
          role='status'
          aria-label={t('Loading...')}
          className='grid gap-3 p-5'
        >
          {[1, 2, 3].map((row) => (
            <Skeleton key={row} className='h-9 motion-reduce:animate-none' />
          ))}
        </div>
      )}
      {!props.priceError && props.book && (
        <>
          {props.supplyError && (
            <div className='gm-notice' role='alert'>
              {t('Key and route details could not be loaded.')}
              <Button variant='outline' size='sm' onClick={props.retrySupply}>
                {t('Retry')}
              </Button>
            </div>
          )}
          {visible.length ? (
            <StaticDataTable
              className='gm-table-wrap'
              tableClassName='gm-table'
              tableProps={{ 'aria-label': t('Retail call groups') }}
            >
              <TableHeader>
                <TableRow>
                  <TableHead>{t('Call group')}</TableHead>
                  <TableHead>{t('Selling multiplier')}</TableHead>
                  <TableHead>{t('Inventory Key')}</TableHead>
                  <TableHead>{t('Upstream group')}</TableHead>
                  <TableHead>{t('Configured route status')}</TableHead>
                  <TableHead>{t('Actions')}</TableHead>
                </TableRow>
              </TableHeader>
              {visible.map((group, index) => (
                <ProductRows
                  key={group.product.id}
                  group={group}
                  prices={props.book?.models}
                  offers={
                    props.offers?.find((p) => p.id === group.product.id)?.models
                  }
                  coverage={props.diagnostics?.get(group.product.id)}
                  onReview={props.onReview}
                  version={props.version}
                  controls={controls}
                  handle={
                    sortable && (
                      <GroupOrderHandle
                        key={state.version}
                        name={group.product.name}
                        index={index}
                        state={state}
                        disabled={busy}
                        save={save.mutate}
                      />
                    )
                  }
                  identity={props.identity}
                  factor={props.multipliers?.[group.product.id]}
                  supplyState={supplyState}
                  onEdit={props.onEdit}
                  onListing={
                    props.version === undefined
                      ? undefined
                      : (product, remove) => {
                          if (
                            props.version === undefined ||
                            listingChange.isPending
                          ) {
                            return
                          }
                          const target = {
                            product,
                            version: props.version,
                            remove,
                          }
                          listingChange.reset()
                          setListing(target)
                          listingChange.mutate({ target })
                        }
                  }
                />
              ))}
            </StaticDataTable>
          ) : (
            <EmptyState
              className='min-h-40'
              icon={query ? Search : GitFork}
              title={t(query ? 'No results found' : 'No published call groups')}
              action={
                query ? (
                  <Button
                    variant='outline'
                    size='sm'
                    onClick={() => setSearch('')}
                  >
                    {t('Clear search')}
                  </Button>
                ) : undefined
              }
            />
          )}
        </>
      )}
    </section>
  )
}
