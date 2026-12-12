import type { RetailCatalog } from '@/features/channels/retail-pricing-api'

type RetailOffer = RetailCatalog['products'][number]['models'][number]

/** 只返回输入上限之内可以进入的档位，保留原始上界用于匹配基价。
 * @param model 公开目录中某个分组的模型报价。旧版目录没有输入限制。
 * @return 可选报价档位，未修改服务端原始数据。
 */
export function availableRetailTiers(model: RetailOffer) {
  const limit = model.max_input
  if (!limit || model.kind === 'image') return model.tiers
  return model.tiers.filter(
    (_, index) => index === 0 || model.tiers[index - 1].up_to < limit
  )
}
