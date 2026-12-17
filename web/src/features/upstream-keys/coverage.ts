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
import {
  displayProducts,
  type RetailBindingChannel,
  type RetailGroupBinding,
  type RetailPriceBook,
  type RetailPricingState,
} from '@/features/channels/retail-pricing-api'

export type Inventory = {
  version: number
  targets: Record<string, Record<number, string>>
  stamp: string
  channels: RetailBindingChannel[] | null
  groups: Record<number, string>
  products: RetailPriceBook['products'] | null
  bindings: RetailGroupBinding[] | null
}

/** 按服务端消费者名称归类正式商品，保留每个商品按其 ID 查得的独立售价。
 * @param state 同一已发布版本的价表与倍率。
 * @return 分组到候选商品的索引，同名商品需继续按该 Key 的线路匹配。
 */
export function indexConsumerPrices(state: RetailPricingState) {
  const grouped = new Map<
    string,
    { product: RetailPriceBook['products'][number]; multiplier?: string }[]
  >()
  for (const product of displayProducts(state)) {
    // 旧版库存接口按绑定标识返回引用；滚动升级时两种名称都必须找到同一商品的售价。
    for (const name of new Set([product.name, product.binding_group])) {
      if (!name) continue
      const rows = grouped.get(name) ?? []
      rows.push({ product, multiplier: state.sale_multipliers?.[product.id] })
      grouped.set(name, rows)
    }
  }
  return grouped
}

/** 从正式商品计算引用；尚未上架的绑定也单独列出，避免掩盖停用影响。 */
export function credentialUses(data: Inventory, id: number) {
  const bindings = (data.bindings ?? []).filter((b) => b.channel_id === id)
  const products = (data.products ?? []).filter(
    (p) =>
      p.rate_source_channel_id === id ||
      (p.routes ?? []).some((r) => r.channel_id === id)
  )
  return {
    products,
    bindings: bindings.filter(
      (b) => !products.some((p) => p.binding_group === b.local_group)
    ),
  }
}

/** 按本线路提供的模型计算其他已启用线路的覆盖；这是配置检查，上游健康和请求预算只在调用时确定。 */
export function credentialCoverage(
  p: RetailPriceBook['products'][number],
  id: number,
  channels: RetailBindingChannel[],
  targets: Inventory['targets']
) {
  const rows = routeReport(p, id, channels, targets)
  const candidates: string[] = []
  for (const route of p.routes ?? []) {
    const count = rows.filter((r) =>
      r.alternatives.includes(route.channel_id)
    ).length
    const channel = channels.find((c) => c.id === route.channel_id)
    if (count && channel) {
      candidates.push(
        `${channel.name} #${channel.id} (${count}/${rows.length})`
      )
    }
  }
  return {
    candidates,
    unknown: rows.filter((r) => r.uncertain).map((r) => r.model),
    missing: rows
      .filter((r) => !r.alternatives.length && !r.uncertain)
      .map((r) => r.model),
  }
}

type Product = NonNullable<Inventory['products']>[number]

/** 仅核对配置和出站模型，不推断价格、剩余额度或请求成功率。缺失的渠道不能充当备份。 */
function mappingState(
  channel: RetailBindingChannel | undefined,
  expected: string,
  actual: string | undefined
) {
  if (!channel || ![1, 2, 3].includes(channel.status)) return 'unknown'
  if (channel.status !== 1) return 'disabled'
  if (!channel.has_key) return 'key'
  if (!actual) return 'absent'
  return actual === expected ? 'matched' : 'mismatch'
}

/** 对每个商品单独核对本站模型与出站映射。同名模型在其他分组可用，不能替本分组承接流量。 */
export function routeReport(
  product: Product,
  id: number,
  channels: RetailBindingChannel[],
  targets: Inventory['targets']
) {
  const route = product.routes?.find((r) => r.channel_id === id)
  const byId = new Map(channels.map((c) => [c.id, c]))
  return Object.entries(route?.models ?? {}).map(([model, expected]) => {
    const actual = targets[model]?.[id]
    const state = mappingState(byId.get(id), expected, actual)
    const alternatives: number[] = []
    let uncertain = false
    for (const other of product.routes) {
      if (other.channel_id === id || !Object.hasOwn(other.models, model)) {
        continue
      }
      const status = mappingState(
        byId.get(other.channel_id),
        other.models[model],
        targets[model]?.[other.channel_id]
      )
      if (status === 'matched') alternatives.push(other.channel_id)
      if (status === 'unknown') uncertain = true
    }
    return {
      model,
      expected,
      actual,
      state,
      alternatives,
      uncertain: uncertain && !alternatives.length,
    } as const
  })
}
