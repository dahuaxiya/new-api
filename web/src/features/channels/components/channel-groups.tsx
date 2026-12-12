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
import { useContext } from 'react'
import { useTranslation } from 'react-i18next'

import { BadgeListCell } from '@/components/data-table'
import { GroupBadge } from '@/components/group-badge'
import { ChannelRouteGroups } from '@/features/group-management/group-context'
import { cn } from '@/lib/utils'

import { splitChannelGroups } from '../lib'

/** 按渠道展示正式请求线路和原始配置标签。折叠态不向组件传入未遮罩的组名。
 * @param props 当前渠道行、遮罩及卡片或表格布局。
 * @return 原始标签与正式分组分开展示；非零售站保持通用行为。
 */
export function ChannelGroups(props: {
  channelId?: number
  groups: string
  sensitiveVisible: boolean
  maskedLabel: string
  variant: 'card' | 'table'
}) {
  const { t } = useTranslation()
  const routes = useContext(ChannelRouteGroups)
  const names = routes?.get(props.channelId ?? 0) ?? []
  const { productGroups, routingGroups } = splitChannelGroups(props.groups)

  if (
    routes === undefined &&
    productGroups.length === 0 &&
    routingGroups.length === 0
  ) {
    return <span className='text-muted-foreground text-sm'>-</span>
  }

  let routeBadges = <div>—</div>
  if (!props.sensitiveVisible) routeBadges = <div>{props.maskedLabel}</div>
  else if (routes === null) routeBadges = <div>{t('Unavailable')}</div>
  else if (names.length) {
    routeBadges = (
      <BadgeListCell
        expandable
        items={[...new Set(names)].map((name) => (
          <GroupBadge key={name} group={name} size='sm' />
        ))}
      />
    )
  }

  const productBadges = productGroups.map((group) => (
    <GroupBadge
      key={group}
      group={group}
      label={props.sensitiveVisible ? undefined : props.maskedLabel}
      size='sm'
    />
  ))

  return (
    <div
      className={cn(
        'flex min-w-0 flex-col',
        props.variant === 'card' ? 'gap-1.5' : 'gap-1'
      )}
    >
      {routes !== undefined && (
        <div className='space-y-1 text-xs'>
          <span className='text-muted-foreground'>
            {t('Call group routes')}
          </span>
          {routeBadges}
        </div>
      )}
      {routes !== undefined && productGroups.length > 0 && (
        <span className='text-muted-foreground text-xs'>
          {t('Channel tags')}
        </span>
      )}
      {productGroups.length > 0 &&
        (props.variant === 'card' ? (
          <div
            role='group'
            aria-label={t('Groups')}
            className='-ml-1.5 flex min-w-0 flex-wrap gap-1'
          >
            {productBadges}
          </div>
        ) : (
          <div role='group' aria-label={t('Groups')}>
            <BadgeListCell items={productBadges} />
          </div>
        ))}
      {routingGroups.length > 0 && (
        <div
          role='group'
          aria-label={t('Internal routing')}
          className={cn(
            'flex min-w-0 flex-wrap items-center',
            props.variant === 'card'
              ? 'gap-1.5 text-[11px]'
              : 'gap-1 text-[10px] leading-4'
          )}
        >
          <span className='text-muted-foreground/80'>
            {t('Internal routing')}
          </span>
          <span
            className={cn(
              'bg-muted/70 text-muted-foreground rounded font-mono',
              props.variant === 'card'
                ? 'rounded-md px-1.5 py-0.5 text-[10px]'
                : 'px-1 py-0.5'
            )}
          >
            {props.sensitiveVisible
              ? routingGroups.join(' · ')
              : props.maskedLabel}
          </span>
        </div>
      )}
    </div>
  )
}
