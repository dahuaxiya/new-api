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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { refreshRetailCatalogs } from '@/features/channels/retail-catalog-cache'
import { saveGroupDisplayOrder } from '@/features/channels/retail-pricing-api'

/** 弹窗和表格拖动共用版本校验及缓存刷新，避免保存后各页面顺序不同。 */
export function useSaveGroupOrder() {
  const { t } = useTranslation()
  const cache = useQueryClient()
  return useMutation({
    mutationKey: ['group-display-order'],
    mutationFn: ({ version, ids }: { version: number; ids: string[] }) =>
      saveGroupDisplayOrder(version, ids),
    onSuccess: async () => {
      // 广场使用独立的公开目录缓存，保存后与登录用户目录一起更新。
      await Promise.all([
        refreshRetailCatalogs(cache),
        ...[
          'retail-pricing',
          'retail-group-bindings',
          'retail-model-availability',
          'upstream-keys',
        ].map((key) => cache.invalidateQueries({ queryKey: [key] })),
      ])
      toast.success(t('Display order saved'))
    },
    // 发生版本冲突时重新读取目录，不用过期顺序覆盖新加入的分组。
    onError: () => cache.invalidateQueries({ queryKey: ['retail-pricing'] }),
  })
}
