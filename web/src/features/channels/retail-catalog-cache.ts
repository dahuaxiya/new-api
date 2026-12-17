import type { QueryClient } from '@tanstack/react-query'

/** 线路、库存与价表都会影响广场可报价集合，所有写入口按相同前缀刷新消费者。
 * @param client 当前会话的查询缓存。不会创建新查询，也不触碰未保存的编辑草稿。
 * @return 已挂载目录的回读任务；未挂载目录下次进入时重新读取。
 */
export function refreshRetailCatalogs(client: QueryClient) {
  return Promise.all(
    [
      'public-retail-catalog',
      'retail-catalog',
      'studio',
      'studio-current',
      'retail-key-pricing',
      'retail-model-token-limits',
      'retail-model-capabilities',
    ].map((key) => client.invalidateQueries({ queryKey: [key] }))
  )
}
