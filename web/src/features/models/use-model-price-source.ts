import { useQueryClient } from '@tanstack/react-query'
import { useMemo } from 'react'

import type { RetailCatalog } from '@/features/channels/retail-pricing-api'
import { usePublicRetailCatalog } from '@/features/pricing/hooks/use-public-retail-catalog'
import { useStatus } from '@/hooks/use-status'

type Product = RetailCatalog['products'][number]
export type GroupOffer = {
  group: string
  name: string
  model: Product['models'][number]
}
export type RetailOffers = Map<string, GroupOffer[]>

/** 用调用模型 ID 而非官网名归集各分组报价，避免别名互相覆盖。
 * @param catalog 广场的同一版本目录，未发布价表时版本为零。
 * @return 保持广场分组顺序的报价索引。
 */
function indexOffers(catalog: RetailCatalog): RetailOffers {
  const offers: RetailOffers = new Map()
  for (const product of catalog.products) {
    for (const model of product.models) {
      const rows = offers.get(model.id) ?? []
      rows.push({ group: product.id, name: product.name, model })
      offers.set(model.id, rows)
    }
  }
  return offers
}

/** 统一列表、抽屉和同步入口的定价来源。目录失败或暂停不能解锁另一套定价。
 * @return 只有非零售站和确认尚未发布价表的站点可使用原生编辑器。
 */
export function useModelPriceSource() {
  const client = useQueryClient()
  const { status, error } = useStatus()
  const retail = status?.site_mode === 'retail'
  const catalog = usePublicRetailCatalog(retail)
  const legacy =
    !!status &&
    !error &&
    (!retail || (!catalog.isError && catalog.data?.version === 0))
  const offers = useMemo(() => {
    if (error || !retail || catalog.isError || !catalog.data?.version) {
      return undefined
    }
    return indexOffers(catalog.data)
  }, [error, retail, catalog.data, catalog.isError])
  return {
    retail,
    legacy,
    offers,
    catalog,
    retry: () =>
      error
        ? client.invalidateQueries({ queryKey: ['status'] })
        : catalog.refetch(),
    failed: !!error || (retail && catalog.isError),
  }
}
