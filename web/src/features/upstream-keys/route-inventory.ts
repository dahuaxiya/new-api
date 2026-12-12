import { queryOptions } from '@tanstack/react-query'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { Inventory } from './coverage'

/** 线路诊断与停用确认共用同一份服务端映射。按登录会话隔离，打开确认时始终重新读取。 */
export function inventoryOptions(identity: string) {
  return queryOptions({
    queryKey: ['upstream-keys', identity],
    retry: false,
    staleTime: 0,
    queryFn: async ({ signal }): Promise<Inventory> => {
      const result = await api.get('/api/retail/admin/credentials', { signal })
      const inventory: Inventory = requireServerSuccess(result.data).data
      // 空映射表示没有匹配能力，缺少整个字段则不能证明任何线路的覆盖情况。
      if (!inventory?.targets || !Number.isInteger(inventory.version)) {
        throw new Error('Could not load status')
      }
      return inventory
    },
  })
}
