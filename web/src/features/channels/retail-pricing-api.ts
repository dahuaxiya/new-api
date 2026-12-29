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
import { z } from 'zod'

import { api } from '@/lib/api'
import {
  createServerError,
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

export type RetailPrices = {
  input: string
  output: string
  cache_read: string
  cache_write: string
  cache_write_1h: string
}
export type RetailTier = { up_to: number; prices: RetailPrices }
export type RetailRate = {
  id: string
  multiplier: string
  verified_at: number
  valid_until: number
  until_changed?: boolean
}
export type RetailPublicRates = {
  source: string
  updated_at: number
  fetched_at: number
  groups: Array<{ group: string; name: string; multiplier: string }>
}

/** Read public multipliers without binding a channel or changing the published price book. */
export async function getRetailPublicRates(
  signal: AbortSignal
): Promise<RetailPublicRates> {
  return requireServerSuccess(
    (await api.get('/api/retail/admin/pricing/public-rates', { signal })).data
  ).data
}
export type RetailPriceBook = {
  official_price_checks?: Record<string, OfficialPriceCheck>
  official_price_review_threshold_bps?: number
  model_sync?: RetailBindingState['model_sync']
  xing_model_tariffs?: Record<
    string,
    Record<
      string,
      {
        peak: RetailPrices
        off_peak: RetailPrices
        checked?: number
        video_prices?: Record<string, string>
      }
    >
  >
  site_group_rates?: Record<number, Record<string, string>>
  group_bindings?: RetailGroupBinding[]
  enabled: boolean
  wallet_cny_per_unit: string
  receipt_ratio: string
  margin_bps: number
  fee_bps: number
  buffer_bps: number
  /** Product IDs in operator order. Missing or new IDs are resolved server-side. */
  group_display_order?: string[]
  models: Array<{
    id: string
    kind?: 'text' | 'image' | 'video' | ''
    price_mode?: 'official' | 'manual' | 'upstream'
    official_model: string
    currency: 'USD' | 'CNY'
    source: string
    verified_at: number
    valid_until: number
    max_input?: number
    max_output: number
    tiers: RetailTier[]
    video?: { max_duration: number; prices: Record<string, string> }
  }>
  products: Array<{
    id: string
    name: string
    icon?: string
    public?: boolean
    withdrawn?: boolean
    withdrawn_models?: string[]
    probe_concurrency?: number
    binding_group?: string
    rate_source_channel_id?: number
    fixed_sale_multiplier?: string
    rate_source_key_id?: number
    margin_bps?: number
    user_groups: string[]
    routes: Array<{
      library_id?: number
      channel_id: number
      rate_id: string
      models: Record<string, string>
    }>
  }>
  rates: RetailRate[]
}
export type RetailPricingState = {
  official_price_task?: {
    id: string
    status: 'pending' | 'running' | 'succeeded' | 'failed'
    updated_at: number
    counts?: {
      verified: number
      pending: number
      manual: number
      unverified: number
    }
    reason?: string
  } | null
  model_tariff_choices?: ModelTariffChoice[]
  display_product_ids?: string[]
  default_product_ids?: string[]
  sale_multipliers?: Record<string, string> | null
  version: number
  server_time: number
  book: RetailPriceBook
  account_group?: string
}

export type OfficialPriceCheck = {
  checked_at: number
  latest_verified_at?: number
  latest_valid_until?: number
  latest_tiers?: RetailTier[]
  change_bps?: number
  pending?: boolean
  reason?: string
}

export type ModelPriceEdit = {
  expected_version: number
  model: string
  tiers: RetailTier[]
} & (
  | { mode: 'manual'; days: number; video_prices?: Record<string, string> }
  | { mode: 'official'; observed_at: number }
)

/** Trigger the existing scheduled worker; the returned ID may be an active run. */
export async function syncOfficialPrices(): Promise<string> {
  return requireServerSuccess(
    (await api.post('/api/retail/admin/pricing/official-sync')).data
  ).data
}

/** Submit the exact values shown in the review, never the entire price book. */
export async function saveModelPrice(edit: ModelPriceEdit): Promise<void> {
  requireServerSuccess(
    (await api.put('/api/retail/admin/pricing/model-price', edit)).data
  )
}

/** The server stores hundredths of a percent independently of the sales margin. */
export async function savePriceThreshold(
  version: number,
  bps: number
): Promise<void> {
  requireServerSuccess(
    (
      await api.put('/api/retail/admin/pricing/official-threshold', {
        expected_version: version,
        threshold_bps: bps,
      })
    ).data
  )
}

export type RetailOfficialDraft = {
  version: number
  book: RetailPriceBook
  excluded: Array<{ channel_id: number; model: string; reason: string }>
}

/** Generate an unpublished proposal from saved bindings; stale versions and unapproved supplies are rejected. */
export async function generateRetailOfficialDraft(
  version: number
): Promise<RetailOfficialDraft> {
  return requireServerSuccess(
    (
      await api.post('/api/retail/admin/pricing/official-draft', {
        expected_version: version,
      })
    ).data
  ).data
}

export type RetailGroupBinding = {
  local_group: string
  channel_id: number
  upstream_group: string
  follow_models?: boolean
}
export type RetailSalePolicy = Pick<
  RetailPriceBook,
  'receipt_ratio' | 'margin_bps' | 'fee_bps' | 'buffer_bps'
>
export type RetailBindingChannel = {
  library_id?: number
  allow_new_credential?: boolean
  model_sync_supported?: boolean
  id: number
  name: string
  site_id: number
  type: number
  base_url: string
  models: string
  has_key: boolean
  status: number
}

/** 只有专门校验完整清单的协议才可以定时同步；普通渠道的手动探测支持更多协议。
 * @param channel 已登记的供货线路；旧接口没有返回同步资格时按协议判断。
 * @return 该线路是否可开启同步。后端明确拒绝时不能只按协议放行。
 */
export function supportsRetailModelSync(
  channel?: RetailBindingChannel
): boolean {
  return (
    channel?.model_sync_supported ??
    (channel?.type === 1 || channel?.type === 14)
  )
}

export type RetailSupplyEdit = {
  enabled?: boolean
  confirm_key_group?: string
  id: number
  site_id: number
  name: string
  key: string
  models: string
}
export type RetailSiteFeed = {
  url: string
  follow: boolean
  last_error?: string
  snapshot: RetailPublicRates
}

/** 服务端重新读取同源接口，浏览器只提交站点、地址和跟随选项。 */
export async function saveRetailSiteFeed(
  site: number,
  version: number,
  url: string,
  follow?: boolean
) {
  requireServerSuccess(
    (
      await api.put('/api/retail/admin/pricing/site-rates', {
        site_id: site,
        expected_version: version,
        url,
        follow,
      })
    ).data
  )
}

export type ModelTariffChoice = {
  video?: boolean
  product: string
  product_name: string
  model: string
  enabled: boolean
  checked: number
}

/** Submit the chosen model only. The server reads all prices directly from the supplier. */
export async function setModelTariff(
  row: ModelTariffChoice,
  version: number
): Promise<void> {
  requireServerSuccess(
    (
      await api.put('/api/retail/admin/pricing/model-tariff', {
        product: row.product,
        model: row.model,
        enabled: !row.enabled,
        expected_version: version,
      })
    ).data
  )
}

export type RetailBindingState = {
  binding_names?: Record<string, string>
  model_tariff_choices?: ModelTariffChoice[]
  inventory_keys?: Array<{
    id: number
    owner_site_id: number
    name: string
    upstream_group: string
  }>
  rate_channels?: RetailBindingChannel[]
  rate_site_by_channel?: Record<number, number>
  rate_source_channels?: Record<string, number>
  site_feeds?: Record<number, RetailSiteFeed>
  group_margins?: Record<string, number>
  credential_groups?: Record<number, string>
  sale_policy: RetailSalePolicy
  version: number
  server_time: number
  model_sync?: Record<
    string,
    {
      pending?: string[]
      failure?: string
      pending_reasons?: Record<string, string>
      paused?: string[]
      failed?: boolean
      prices?: Record<string, { checked: number }>
    }
  >
  bindings: RetailGroupBinding[] | null
  local_groups: string[]
  channels: RetailBindingChannel[]
  routing_channels?: RetailBindingChannel[]
  sync: { enabled: boolean; last_error?: string; snapshot?: RetailPublicRates }
  pricing_ready: boolean
  pricing_enabled: boolean
}

/** Read safe root options; queries pass a cancellation signal, manual candidate refreshes may omit it. */
export async function getRetailGroupBindings(
  signal?: AbortSignal
): Promise<RetailBindingState> {
  return requireServerSuccess(
    (await api.get('/api/retail/admin/pricing/group-bindings', { signal })).data
  ).data
}

/** Save explicit mappings; the server obtains trusted multipliers itself. */
export async function saveRetailGroupBindings(
  version: number,
  bindings: RetailGroupBinding[],
  enabled: boolean,
  salePolicy: RetailSalePolicy,
  supplies?: RetailSupplyEdit[]
): Promise<void> {
  try {
    requireServerSuccess(
      (
        await api.put('/api/retail/admin/pricing/group-bindings', {
          expected_version: version,
          bindings,
          enabled,
          sale_policy: salePolicy,
          ...(supplies?.length ? { supplies } : {}),
        })
      ).data
    )
  } catch (error) {
    // Axios errors retain request bodies. Expose only the safe server message so
    // credential edits cannot enter mutation caches through error.config/cause.
    throw new Error(getServerErrorMessage(error))
  }
}

/** Refresh the committed bindings without publishing any unsaved form changes. */
export async function syncRetailGroupBindings(version: number): Promise<void> {
  requireServerSuccess(
    (
      await api.post('/api/retail/admin/pricing/group-bindings/sync', {
        expected_version: version,
      })
    ).data
  )
}
export type RetailPricePreview = {
  product: string
  model: string
  available: boolean
  tiers?: RetailTier[]
  video?: { max_duration: number; prices: Record<string, string> }
  valid_until?: number
}
export type RetailCatalog = {
  server_time?: number
  enabled: boolean
  version: number
  display_order_applied?: boolean
  products: Array<{
    id: string
    name: string
    icon?: string
    probe_concurrency?: number
    models: Array<{
      id: string
      kind?: 'text' | 'image' | 'video' | ''
      official_model: string
      currency: 'CNY'
      tiers: RetailTier[]
      video?: { max_duration: number; prices: Record<string, string> }
      base_price?: {
        currency: 'USD' | 'CNY'
        tiers: RetailTier[]
        video?: { max_duration: number; prices: Record<string, string> }
        official: boolean
      }
      periods?: {
        is_peak: boolean
        hours: [number, number, number, number]
        holidays: [number, number, number][] | null
        next_change: number
        peak: RetailPrices
        off_peak: RetailPrices
      }
      sale_factor?: string
      valid_until: number
      reference_image?: boolean
      chat_image_input?: 'supported' | 'partial' | 'unsupported'
      max_input?: number
      max_output: number
    }>
  }>
}
export type RetailModelMapping = { source: string; target: string }

export type RetailKeyPolicy = {
  group_current?: boolean
  model_mappings?: RetailModelMapping[]
  studio_current?: boolean
  product_id: string
  accept_floating: boolean
  caps: Record<string, RetailPrices>
  max_request_cny: string
  daily_budget_cny: string
}

export const money = z.string().regex(/^(0|[1-9][0-9]{0,8})(\.[0-9]{1,8})?$/)
const priceFields = z.object({
  input: money,
  output: money,
  cache_read: money,
  cache_write: money,
  cache_write_1h: money,
})
export const retailKeyPolicySchema = z
  .object({
    studio_current: z.boolean().optional(),
    product_id: z.string().min(1),
    accept_floating: z.boolean().refine((value) => value),
    caps: z.record(z.string(), priceFields),
    max_request_cny: money.refine((value) => Number(value) > 0),
    daily_budget_cny: money.refine((value) => Number(value) > 0),
  })
  .refine((value) => value.studio_current || Object.keys(value.caps).length > 0)

const jsonArray = z.string().refine((value) => {
  try {
    return Array.isArray(JSON.parse(value))
  } catch {
    return false
  }
})
export const retailPricingDraftSchema = z.object({
  book: z.custom<RetailPriceBook>(),
  models: jsonArray,
  products: jsonArray,
  rates: jsonArray,
})

/** Load the current version without placing procurement data in shared/public caches. */
export async function getRetailPricing(
  signal: AbortSignal
): Promise<RetailPricingState> {
  const response = await api.get('/api/retail/admin/pricing', { signal })
  const state: RetailPricingState = requireServerSuccess(response.data).data
  // 首次配置时 Go 的空切片序列化为 null。所有管理视图共享同一份可遍历的目录。
  const { book } = state
  return {
    ...state,
    book: {
      ...book,
      products: book.products ?? [],
      models: book.models ?? [],
      rates: book.rates ?? [],
    },
  }
}

/** 只重排展示副本，保持原价表中产品、线路及编辑器 JSON 的顺序不变。 */
export function displayProducts(state: RetailPricingState) {
  const products = state.book?.products ?? []
  const ids = state.display_product_ids
  if (!ids) return products
  const rank = new Map(ids.map((id, index) => [id, index]))
  return [...products].sort(
    (a, b) => (rank.get(a.id) ?? ids.length) - (rank.get(b.id) ?? ids.length)
  )
}

/** 仅提交当前版本的产品 ID 排列。空数组让后续新增分组继续使用默认规则。 */
export async function saveGroupDisplayOrder(version: number, ids: string[]) {
  const response = await api.put('/api/retail/admin/pricing/group-order', {
    expected_version: version,
    group_display_order: ids,
  })
  requireServerSuccess(response.data)
}

/** 按确认时的价表版本提交单组模型，不回写渠道、采购价或同步开关。 */
export async function saveModelListing(input: {
  expected_version: number
  product_id: string
  models: string[]
  withdrawn: boolean
}): Promise<void> {
  const response = await api.put(
    '/api/retail/admin/pricing/model-listing',
    input
  )
  requireServerSuccess(response.data)
}

/** 只保存当前分组的并发数，旧版页面发生冲突时必须重新读取。
 * @param input 管理员编辑时的版本、稳定商品 ID 和并发数。
 * @return 保存成功后完成，版本冲突或无权限时抛出服务端错误。
 */
export async function saveProbeConcurrency(input: {
  expected_version: number
  product_id: string
  probe_concurrency: number
}): Promise<void> {
  const response = await api.put(
    '/api/retail/admin/pricing/probe-concurrency',
    input
  )
  requireServerSuccess(response.data)
}

/**
 * 用当前登录账号的 Studio 会话测试一次文本调用，已计费的请求不得自动重放。
 * @param productId 当前分组公开标识，服务端据此验证调用权限和报价。
 * @param model 分组公开模型名，不能使用供应商别名绕过分组约束。
 * @return 有非空文本才为 true；空回复为 false，业务失败保留错误来源并抛出。
 */
export async function testGroupTextModel(
  productId: string,
  model: string
): Promise<boolean> {
  const response = await api.post<{
    error?: unknown
    success?: boolean
    choices?: { message?: { content?: unknown } }[]
  }>(
    '/api/retail/studio/probe',
    { model },
    {
      timeout: 180000,
      singleUseAuthorization: true,
      skipErrorHandler: true,
      headers: { 'X-Retail-Product': productId },
    }
  )
  // 一些兼容网关用 HTTP 200 包裹错误。余额/限流错误不能被误记为空回复后批量下架。
  requireServerSuccess(response.data)
  if (response.data?.error) throw createServerError(response.data)
  // 部分上游即使中途中断也会返回 200，必须有实际可见的文字。
  const content = response.data?.choices?.[0]?.message?.content
  return typeof content === 'string' && content.trim().length > 0
}

/** Preview the same server-side arithmetic that will enforce the published book. */
export async function previewRetailPricing(
  book: RetailPriceBook
): Promise<RetailPricePreview[]> {
  const response = await api.post('/api/retail/admin/pricing/preview', {
    book,
  })
  return requireServerSuccess(response.data).data
}

/** Publish with compare-and-swap; a stale editor cannot overwrite another operator's price update. */
export async function publishRetailPricing(
  version: number,
  book: RetailPriceBook
): Promise<void> {
  requireServerSuccess(
    (
      await api.put('/api/retail/admin/pricing', {
        expected_version: version,
        book,
      })
    ).data
  )
}

/** Import only group multipliers; this endpoint cannot rewrite official tariffs or wallet conversion. */
export async function importRetailRates(
  version: number,
  rates: RetailRate[]
): Promise<void> {
  requireServerSuccess(
    (
      await api.post('/api/retail/admin/pricing/rates', {
        expected_version: version,
        rates,
      })
    ).data
  )
}

/** Read only the signed-in user's authorized products and public selling prices. */
export async function getRetailCatalog(
  signal: AbortSignal
): Promise<RetailCatalog> {
  return requireServerSuccess(
    // 不同视图有独立的取消信号；共享 HTTP Promise 会让已卸载视图取消其他读者的请求。
    (await api.get('/api/retail/catalog', { signal, disableDuplicate: true }))
      .data
  ).data
}

/** Load selling prices for the default account group on the public model catalog.
 * @param signal Cancels the page's own request when the visitor leaves.
 * @return Published sales offers available to the default group.
 */
export async function getPublicRetailCatalog(
  signal: AbortSignal
): Promise<RetailCatalog> {
  return requireServerSuccess(
    (
      await api.get('/api/retail/public/catalog', {
        signal,
        disableDuplicate: true,
      })
    ).data
  ).data
}

/** Ownership is revalidated server-side even when a key has no price policy yet. */
export async function getRetailKeyPolicy(
  id: number,
  signal: AbortSignal
): Promise<{ revision: number; policy: RetailKeyPolicy }> {
  return requireServerSuccess(
    (
      await api.get(`/api/retail/keys/${id}/pricing`, {
        signal,
        disableDuplicate: true,
      })
    ).data
  ).data
}

/** Save explicit floating-price consent and absolute ceilings; expected revision protects concurrent edits. */
export async function putRetailKeyPolicy(
  id: number,
  revision: number,
  policy: RetailKeyPolicy
): Promise<void> {
  requireServerSuccess(
    (
      await api.put(`/api/retail/keys/${id}/pricing`, {
        expected_revision: revision,
        policy,
      })
    ).data
  )
}

/** 新建和编辑 Key 共用同一份分组现价策略，旧限价策略单独保存。
 * @param productId 用户为本 Key 选择的调用分组。
 * @param mappings 当前分组下已校验的完整映射列表。
 * @return 附带映射的分组策略。
 */
export function retailMappingPolicy(
  productId: string,
  mappings: RetailModelMapping[]
) {
  return {
    product_id: productId,
    group_current: true,
    model_mappings: mappings,
  } as const
}

/** 仅在确认切组时替换整份策略，不能用来保存当前分组的映射。
 * @param id 当前用户的密钥 ID。
 * @param revision 打开分组弹窗时读取的版本，防止覆盖并发编辑。
 * @param productId 新的调用分组，原分组的映射不随组迁移。
 */
export async function putRetailKeyGroup(
  id: number,
  revision: number,
  productId: string
): Promise<void> {
  requireServerSuccess(
    (
      await api.put(`/api/retail/keys/${id}/pricing`, {
        expected_revision: revision,
        product_id: productId,
      })
    ).data
  )
}

export type RetailLaunchRoute = {
  channel_id: number
  upstream_group: string
  rate_id: string
}

export type RetailLaunchInput = {
  fixed_sale_multiplier?: string
  icon?: string
  library_id?: number
  additional_key_ids?: number[]
  apply?: boolean
  expected_version: number
  product_id?: string
  additional_routes?: RetailLaunchRoute[]
  pricing_only?: boolean
  site_id?: number
  channel_id?: number
  local_group: string
  upstream_group?: string
  margin_bps?: number
  key?: string
  models?: string[]
}
export type RetailLaunchReview = {
  applied?: boolean
  unavailable_channels?: number[]
  rows: Array<{
    model: string
    tiers?: RetailTier[]
    video?: RetailPricePreview['video']
    reason?: string
    channels?: number[]
  }>
  sale_multiplier?: string
  review: string
  version: number
}

/** 空 review 只预览，发布时使用同一版本和报价。丢弃 Axios 对请求体的引用，避免错误状态保留 Key。 */
export async function launchRetailGroup(
  input: RetailLaunchInput,
  review = ''
): Promise<RetailLaunchReview> {
  try {
    return requireServerSuccess(
      (
        await api.post('/api/retail/admin/pricing/group-launch', {
          ...input,
          review,
        })
      ).data
    ).data
  } catch (error) {
    throw new Error(getServerErrorMessage(error))
  }
}

/** Preview the affected Key count or confirm listing against the reviewed version and count.
 * @param input Current product, target state, and optional count from the server's preview.
 * @return The affected Key count and price book version.
 */
export async function reviewRetailGroupListing(input: {
  product_id: string
  expected_version: number
  withdrawn: boolean
  reviewed_keys?: number
}): Promise<{ keys: number; version: number }> {
  return requireServerSuccess(
    (await api.post('/api/retail/admin/pricing/group-listing', input)).data
  ).data
}

/** 预览现存 Key 数；确认时提交同一版的预览结果以删除分组。 */
export async function reviewRetailGroupDeletion(input: {
  product_id: string
  expected_version: number
  reviewed_keys?: number
}): Promise<{ keys: number; version: number }> {
  return requireServerSuccess(
    (await api.post('/api/retail/admin/pricing/group-deletion', input)).data
  ).data
}

/** Summarize the effective sale factors across all offers visible to the caller.
 * @param product Complete catalog group, before any model or modality filter.
 * @return A multiplier or range, or undefined when a quote is missing.
 */
export function groupSaleFactor(product: RetailCatalog['products'][number]) {
  let min = Infinity
  let max = 0
  // A partial set of prices cannot establish the bounds for the whole group.
  for (const model of product.models) {
    const factor = Number(model.sale_factor)
    if (!Number.isFinite(factor) || factor <= 0) return undefined
    min = Math.min(min, factor)
    max = Math.max(max, factor)
  }
  if (max === 0) return undefined
  const low = Number(min.toPrecision(5))
  const high = Number(max.toPrecision(5))
  const estimate = low !== min || high !== max ? '≈' : ''
  return low === high ? `${estimate}×${low}` : `${estimate}×${low}–×${high}`
}

/** Format the visible choice while keeping the product ID independent of price.
 * @param product Group from the customer's catalog.
 * @return Group name with its current effective multiplier when available.
 */
export function retailGroupLabel(product: RetailCatalog['products'][number]) {
  const factor = groupSaleFactor(product)
  return factor ? `${product.name} · ${factor}` : product.name
}

/** 单独保存公开名称，版本过期由服务端拒绝，不重新发布线路或请求上游。
 * @param productId 用户 API Key 已绑定的固定商品编号。
 * @param version 打开改名表单时读到的价表版本。
 * @param name 管理员输入的新名称。
 * @return 服务端确认的价表版本。
 */
export async function renameRetailGroup(
  productId: string,
  version: number,
  name: string
): Promise<{ version: number }> {
  return requireServerSuccess(
    (
      await api.put('/api/retail/admin/pricing/group-name', {
        product_id: productId,
        expected_version: version,
        name,
      })
    ).data
  ).data
}

/** 单独修改已发布分组的售价。版本来自用户打开的价表，空字符串显式恢复自动定价。
 * @param productId 已发布分组的稳定编号。
 * @param version 打开分组时的价表版本。
 * @param factor 用户确认的十进制倍率，保留输入精度。
 * @param follow 跟随模式的已绑定库存来源与分组毛利。
 * @return 保存后的价表版本。
 */
export async function saveRetailGroupFactor(
  productId: string,
  version: number,
  factor: string,
  follow?: { key_id: number; margin_bps?: number }
): Promise<{ version: number }> {
  return requireServerSuccess(
    (
      await api.put('/api/retail/admin/pricing/group-factor', {
        product_id: productId,
        expected_version: version,
        fixed_sale_multiplier: factor,
        follow_upstream: follow,
      })
    ).data
  ).data
}
