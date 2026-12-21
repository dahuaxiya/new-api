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
import { ArrowDown01Icon, GridViewIcon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useQuery } from '@tanstack/react-query'
import { RotateCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import {
  getRetailCatalog,
  groupSaleFactor,
  getRetailKeyPolicy,
  type RetailCatalog,
} from '@/features/channels/retail-pricing-api'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import { useAuthStore } from '@/stores/auth-store'

import type { ApiKey } from '../types'
import { useApiKeys } from './api-keys-provider'

/** 根据目录中的模型识别分组厂商；改组名不会更换已有模型的标志。
 * @param product 当前可见的调用分组及其模型列表。
 * @return 单一厂商的信息；混合分组或无法确认时返回 null。
 */
function groupProvider(
  product: Pick<RetailCatalog['products'][number], 'name' | 'models'>
) {
  // 空分组没有模型可供核对，只接受明确的品牌前缀，不根据任意自定义名称猜测。
  if (!product.models?.length) {
    const family = product.name
      .trim()
      .match(
        /^(gpt|codex|claude|deepseek|grok|gemini|glm|kimi)(?:[-_ ]|$)/i
      )?.[1]
    return family ? resolveModelProvider(`${family}-`) : null
  }
  const providers = product.models.map((model) =>
    resolveModelProvider(model.official_model || model.id)
  )
  const first = providers[0]
  return first && providers.every((provider) => provider?.name === first.name)
    ? first
    : null
}

/** 在同一个按钮中展示分组名和售价倍率，映射摘要另起一行，避免窄列挤掉分组名。
 * @param props 当前列表行的密钥，用于读取并编辑它已保存的路由。
 * @return 保留键盘焦点和按下反馈的分组按钮。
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
  const mappings = policy.data?.policy.model_mappings ?? []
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
  const label = !id
    ? t('Set call group')
    : (product?.name ?? (catalog.data ? t('Call group unavailable') : id))
  const factor = product && groupSaleFactor(product)
  const missingFactor = Boolean(product && !factor)
  return (
    <div className='flex min-w-0 items-center'>
      <Button
        type='button'
        variant='ghost'
        size='sm'
        aria-haspopup='dialog'
        className='active:bg-muted -ms-1.5 h-9 max-w-full min-w-0 shrink justify-start gap-1.5 rounded-md border-0 px-1.5 text-start font-normal motion-reduce:transition-none md:h-8'
        onClick={() => {
          setCurrentRow(props.apiKey)
          setOpen('price-limits')
        }}
      >
        {product && <RetailGroupIcon product={product} />}
        <span className='flex min-w-0 flex-col items-start'>
          <span className='max-w-full truncate' title={label}>
            {label}
          </span>
          {mappings.length > 0 && (
            <span
              className='text-muted-foreground text-[11px] leading-none'
              title={mappings
                .map((rule) => `${rule.source} → ${rule.target}`)
                .join('\n')}
            >
              {t('{{count}} model mapping(s)', { count: mappings.length })}
            </span>
          )}
        </span>
        {(factor || missingFactor) && <RetailFactorBadge factor={factor} />}
        <HugeiconsIcon
          icon={ArrowDown01Icon}
          strokeWidth={2}
          aria-hidden='true'
          data-icon='inline-end'
          className='text-muted-foreground'
        />
      </Button>
    </div>
  )
}

/** 显示目录计算出的售价倍率；直接沿用展示值，避免二次舍入或截断范围。
 * @param props 已格式化的倍率；没有报价时只显示占位符，不暗示按一倍计费。
 * @return 与分组名同行、支持读屏的紧凑标签。
 */
export function RetailFactorBadge({ factor }: { factor?: string }) {
  const { t } = useTranslation()
  if (!factor) {
    return (
      <span
        className='text-muted-foreground'
        title={t('Rate unavailable')}
        aria-label={t('Rate unavailable')}
      >
        —
      </span>
    )
  }
  return (
    <Badge
      variant='secondary'
      data-table-text='secondary'
      title={`${t('Effective sale factor')}: ${factor}`}
      className='h-5 rounded-md px-1.5 py-0 text-[11px] leading-none font-normal tabular-nums'
    >
      {factor}
    </Badge>
  )
}

/** 列表与分组选择器共用厂商标志，混合分组沿用通用图标。
 * @param props 当前目录中的分组。
 * @return 装饰性图标，不改变选项的可访问名称。
 */
export function RetailGroupIcon({
  product,
}: {
  product: Pick<RetailCatalog['products'][number], 'name' | 'models'>
}) {
  const provider = groupProvider(product)
  return (
    <span
      aria-hidden='true'
      title={provider?.name}
      className='inline-flex size-4 shrink-0 items-center justify-center'
    >
      {provider ? (
        getLobeIcon(provider.icon, 16)
      ) : (
        <HugeiconsIcon
          icon={GridViewIcon}
          strokeWidth={2}
          className='text-muted-foreground size-4'
        />
      )}
    </span>
  )
}
