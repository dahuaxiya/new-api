import type {
  RetailCatalog,
  RetailPricingState,
} from '@/features/channels/retail-pricing-api'

/** 仅用于在当前会话定位正式配置。分组名可重命名，匹配必须使用原始绑定和渠道。 */
export type GroupReview = {
  productId?: string
  model: string
  name: string
  binding?: string
  channels: number[]
}
export type ReviewHandler = (
  section: 'pricing' | 'routes' | 'supply',
  target: GroupReview
) => void

export type QuoteCoverage = {
  allWithdrawn?: boolean
  quoted: number
  total: number
  missing: {
    id: string
    reason: 'expired' | 'paused' | 'check' | 'tariff'
    alsoPaused?: boolean
  }[]
}

/** 用广场实际报价核对路由配置，只解释可从同版快照确定的缺价原因。
 * @param state 管理员正式价表；不读取未发布的编辑草稿。
 * @param catalog 广场默认账号组的公开报价。版本不符或数据缺失时不做告警。
 * @return 商品 ID 到模型覆盖情况的映射；未能核对返回 undefined。
 */
export function quoteCoverage(
  state?: RetailPricingState,
  catalog?: RetailCatalog
): Map<string, QuoteCoverage> | undefined {
  if (
    !state?.book.enabled ||
    !catalog?.enabled ||
    !state.version ||
    state.version !== catalog.version ||
    !Array.isArray(catalog.products)
  ) {
    return
  }
  const { book } = state
  const offers = new Map(catalog.products.map((p) => [p.id, p.models]))
  const prices = new Map(book.models.map((m) => [m.id, m]))
  const pauses = new Map(
    book.group_bindings
      ?.filter((b) => b.follow_models)
      .map((b) => {
        const key = `${b.channel_id}:${b.local_group}`
        return [key, new Set(book.model_sync?.[key]?.paused)]
      })
  )
  const result = new Map<string, QuoteCoverage>()
  for (const product of book.products) {
    if (!product.public || product.withdrawn) continue
    const models = offers.get(product.id)
    if (!Array.isArray(models)) return
    const quoted = new Set(models.map((m) => m.id))
    const configured = new Set(
      product.routes.flatMap((r) => Object.keys(r.models))
    )
    // 手动下架是预期行为，不能在报价诊断里误报为线路故障。
    const hadRoutes = configured.size > 0
    for (const id of product.withdrawn_models ?? []) configured.delete(id)
    // 报价必须属于当前商品。目录不完整或混入另一份配置时，禁止把未知状态渲染成零。
    if ([...quoted].some((id) => !configured.has(id))) return
    const missing: QuoteCoverage['missing'] = []
    for (const id of [...configured].sort()) {
      if (quoted.has(id)) continue
      const model = prices.get(id)
      // 跟价按渠道核验。新模型的全局目录项只保存初始信息，不代表任一线路的当前有效期。
      const deadlines = product.routes
        .filter((r) => r.models[id])
        .map((r) => {
          const snapshot =
            book.model_sync?.[`${r.channel_id}:${product.binding_group}`]
              ?.prices?.[id]
          if (snapshot) return snapshot.checked ? snapshot.checked + 1800 : 0
          return model?.price_mode === 'upstream' ? 0 : model?.valid_until
        })
      const tariff = book.xing_model_tariffs?.[product.id]?.[id]
      const now = catalog.server_time ?? state.server_time
      // 分时跟价可能覆盖基础有效期。只有所有候选都明确暂停，才能将整项归因为同步暂停。
      const expired =
        !tariff &&
        deadlines.every((expiry) => expiry !== undefined && expiry <= now)
      const candidates = product.routes.filter((r) => r.models[id])
      // 视频跟价以 xAI 合同为准，启用后旧目录暂停记录不再阻断。
      const paused =
        !tariff?.video_prices &&
        candidates.length > 0 &&
        candidates.every((r) =>
          pauses
            .get(`${r.channel_id}:${product.binding_group}`)
            ?.has(r.models[id])
        )
      let reason: QuoteCoverage['missing'][number]['reason'] = 'check'
      if (
        tariff?.checked !== undefined &&
        (!tariff.checked || now - tariff.checked >= 900)
      ) {
        reason = 'tariff'
      } else if (expired) reason = 'expired'
      else if (paused) reason = 'paused'
      missing.push({
        id,
        reason,
        ...(paused && reason !== 'paused' && { alsoPaused: true }),
      })
    }
    result.set(product.id, {
      ...(hadRoutes && !configured.size && { allWithdrawn: true }),
      total: configured.size,
      quoted: quoted.size,
      missing,
    })
  }
  return result
}
