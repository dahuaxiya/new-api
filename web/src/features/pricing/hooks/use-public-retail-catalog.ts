import { useQuery } from '@tanstack/react-query'

import { getPublicRetailCatalog } from '@/features/channels/retail-pricing-api'

/** 模型广场与管理页共用公开报价及刷新周期，分时价按服务端返回的当前时段展示。
 * @param enabled 非零售站禁用请求，调用方不能把禁用时的缓存当成本次报价。
 * @return 公开目录查询，包含暂停、加载和失败状态。
 */
export function usePublicRetailCatalog(enabled = true) {
  return useQuery({
    queryKey: ['public-retail-catalog'],
    queryFn: ({ signal }) => getPublicRetailCatalog(signal),
    refetchInterval: 60_000,
    retry: false,
    enabled,
  })
}
