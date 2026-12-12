import { useQuery } from '@tanstack/react-query'

import { useCanEditModelPricing } from '@/features/model-pricing/api'
import { useStatus } from '@/hooks/use-status'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

export type RetailModelTokenLimits = {
  id: string
  default_input: number
  max_input: number
  max_output: number
}

type RetailTokenLimitsState = {
  version: number
  models: RetailModelTokenLimits[]
}

export const retailTokenLimitsQueryKey = ['retail-model-token-limits'] as const

/** 读取零售文本模型限额；缓存按管理员会话隔离。
 * @return 模型限额、默认值及保存时需要的版本。
 */
export function useRetailTokenLimits() {
  const { status } = useStatus()
  const canEdit = useCanEditModelPricing()
  const identity = useAuthStore(
    (s) => `${s.auth.user?.id}:${s.auth.session?.sid}`
  )
  return useQuery({
    queryKey: [...retailTokenLimitsQueryKey, identity],
    enabled: canEdit && status?.site_mode === 'retail',
    queryFn: async ({ signal }): Promise<RetailTokenLimitsState> =>
      requireServerSuccess(
        (await api.get('/api/retail/admin/model-token-limits', { signal })).data
      ).data,
  })
}

/** 只保存一个模型的限额，避免从旧草稿回写整张价表。
 * @param input 模型名、编辑时读取的版本及输入输出上限；输入零恢复默认。
 */
export async function saveRetailTokenLimits(input: {
  model: string
  expected_version: number
  max_input: number
  max_output: number
}) {
  requireServerSuccess(
    (await api.put('/api/retail/admin/model-token-limits', input)).data
  )
}
