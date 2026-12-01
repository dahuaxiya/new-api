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
import { useQuery } from '@tanstack/react-query'
import { Pencil, Plus, RotateCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { GroupBadge } from '@/components/group-badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import {
  getRetailCatalog,
  getRetailKeyPolicy,
} from '@/features/channels/retail-pricing-api'
import { useAuthStore } from '@/stores/auth-store'

import type { ApiKey } from '../types'
import { useApiKeys } from './api-keys-provider'

/** 展示当前密钥保存的分组；目录只用于把 ID 换成显示名，不决定密钥是否配置。
 * @param props 当前登录用户列表中的密钥。
 * @return 分组编辑入口；策略读取失败时允许单独重试。
 */
export function RetailKeyGroupCell(props: { apiKey: ApiKey }) {
  const { t } = useTranslation()
  const viewer = useAuthStore((s) => s.auth.user?.id)
  const sid = useAuthStore((s) => s.auth.session?.sid)
  const { setCurrentRow, setOpen } = useApiKeys()
  const policy = useQuery({
    // 编辑器保存后按此前缀失效；后缀区分策略与编辑器的组合返回值。
    queryKey: [
      'retail-key-pricing',
      `${viewer}:${sid}`,
      props.apiKey.id,
      'policy',
    ],
    queryFn: ({ signal }) => getRetailKeyPolicy(props.apiKey.id, signal),
    retry: false,
    staleTime: 30_000,
    meta: { errorToast: false },
  })
  const id = policy.data?.policy.product_id
  const catalog = useQuery({
    queryKey: ['retail-catalog', viewer, sid],
    queryFn: ({ signal }) => getRetailCatalog(signal),
    staleTime: 30_000,
    retry: false,
    meta: { errorToast: false },
  })
  if (policy.isPending) {
    return (
      <Skeleton
        role='status'
        aria-label={t('Loading...')}
        className='h-5 w-20 rounded-full motion-reduce:animate-none'
      />
    )
  }
  if (policy.isError && !policy.data) {
    return (
      <Button
        type='button'
        variant='ghost'
        size='sm'
        className='text-muted-foreground'
        aria-label={`${t('Unable to load groups')} · ${t('Retry')}`}
        title={t('Unable to load groups')}
        onClick={() => void policy.refetch()}
      >
        <RotateCw aria-hidden='true' />
        {t('Retry')}
      </Button>
    )
  }
  // 目录不可读时仍能确认保存的 ID。只有成功读取目录才能判定分组已不可用。
  const product = catalog.data?.products.find((entry) => entry.id === id)
  const label =
    product?.name ?? (catalog.data ? t('Call group unavailable') : id)
  return (
    <Button
      type='button'
      variant='ghost'
      size='sm'
      className='group text-muted-foreground max-w-full gap-1.5 px-1.5'
      onClick={() => {
        setCurrentRow(props.apiKey)
        setOpen('price-limits')
      }}
    >
      {id ? (
        <>
          <GroupBadge
            group={product?.id}
            label={label}
            type='text'
            showDot={false}
          />
          <Pencil
            className='size-3 shrink-0 opacity-50 group-hover:opacity-100'
            aria-hidden='true'
          />
        </>
      ) : (
        <>
          <Plus className='size-3.5' aria-hidden='true' />
          {t('Set call group')}
        </>
      )}
    </Button>
  )
}
