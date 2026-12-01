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
import type { ColumnDef } from '@tanstack/react-table'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Checkbox } from '@/components/ui/checkbox'
import { useMediaQuery } from '@/hooks'
import { toIntlLocale } from '@/i18n/languages'
import { getUserGroups } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { API_KEY_STATUSES } from '../constants'
import type { ApiKey } from '../types'
import { ApiKeyDetails } from './api-key-details'
import { ApiKeyGroupCell } from './api-key-group-cell'
import { ApiKeyUsedAmount } from './api-key-quota-cell'
import { ApiKeyTimestampCell } from './api-key-timestamp-cell'
import { ApiKeyCell } from './api-keys-cells'
import { DataTableRowActions } from './data-table-row-actions'
import { RetailKeyGroupCell } from './retail-key-group-cell'

const EMPTY_GROUP_RATIOS: Record<string, number | string> = {}

function useGroupRatios(): Record<string, number | string> {
  const { data } = useQuery({
    queryKey: ['user-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    staleTime: 0,
    select: (res) => {
      if (!res.success || !res.data) return {}
      const ratios: Record<string, number | string> = {}
      for (const [group, info] of Object.entries(res.data)) {
        if (typeof info.ratio === 'number' || typeof info.ratio === 'string') {
          ratios[group] = info.ratio
        }
      }
      return ratios
    },
  })

  return data ?? EMPTY_GROUP_RATIOS
}

/** 桌面单行显示密钥及其调用分组，密钥列复用按需查看、复制的控件。
 * @param now 用于格式化最后使用时间的当前时间戳（毫秒）。
 * @return 密钥列表的列定义。
 */
export function useApiKeysColumns(now: number): ColumnDef<ApiKey>[] {
  const { t, i18n } = useTranslation()
  const groupRatios = useGroupRatios()
  const shouldReduceMotion = useMediaQuery('(prefers-reduced-motion: reduce)')
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const justNowLabel = t('Just now')
  const collator = useMemo(
    () => new Intl.Collator(locale, { numeric: true, sensitivity: 'base' }),
    [locale]
  )
  return useMemo<ColumnDef<ApiKey>[]>(
    () => [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={table.getIsAllPageRowsSelected()}
            indeterminate={table.getIsSomePageRowsSelected()}
            onCheckedChange={(value) =>
              table.toggleAllPageRowsSelected(!!value)
            }
            aria-label={t('Select all')}
            className='translate-y-[2px]'
          />
        ),
        cell: ({ row }) => (
          <Checkbox
            checked={row.getIsSelected()}
            onCheckedChange={(value) => row.toggleSelected(!!value)}
            aria-label={t('Select row')}
            className='translate-y-[2px]'
          />
        ),
        enableSorting: false,
        enableHiding: false,
        size: 30,
      },
      {
        accessorKey: 'name',
        header: t('Name'),
        cell: ({ row }) => (
          <div className='truncate font-medium' title={row.original.name}>
            {row.original.name}
          </div>
        ),
        size: 140,
        enableHiding: false,
        sortDescFirst: false,
        sortingFn: (a, b) => collator.compare(a.original.name, b.original.name),
        meta: { mobileTitle: true, directSort: true },
      },
      {
        id: 'masked_key',
        header: t('API Key'),
        cell: ({ row }) => <ApiKeyCell apiKey={row.original} />,
        size: 196,
        enableSorting: false,
        meta: { mobileHidden: true },
      },
      {
        accessorKey: 'group',
        enableSorting: false,
        header: `${t('Group')} / ${t('Multiplier')}`,
        cell: ({ row }) => {
          const apiKey = row.original
          if (apiKey.service_mode === 'retail') {
            return <RetailKeyGroupCell apiKey={apiKey} />
          }
          const group = row.getValue('group') as string
          return (
            <ApiKeyGroupCell
              group={group}
              ratio={groupRatios[group]}
              crossGroupRetry={apiKey.cross_group_retry}
              shouldReduceMotion={shouldReduceMotion}
            />
          )
        },
        // 给厂商标志留出固定位置，长分组名与倍率仍能同行显示。
        size: 208,
        meta: { mobileHidden: true },
      },
      {
        accessorKey: 'used_quota',
        sortDescFirst: true,
        meta: { directSort: true },
        header: t('Total usage'),
        cell: ({ row }) => <ApiKeyUsedAmount apiKey={row.original} />,
        size: 84,
      },
      {
        accessorKey: 'status',
        enableSorting: false,
        header: t('Status'),
        cell: ({ row }) => {
          const statusConfig =
            API_KEY_STATUSES[row.getValue('status') as number]
          if (!statusConfig) return null
          return (
            <StatusBadge
              label={t(statusConfig.label)}
              variant={statusConfig.variant}
              copyable={false}
              className='-ml-1.5'
            />
          )
        },
        filterFn: (row, id, value) => value.includes(String(row.getValue(id))),
        size: 86,
        meta: { mobileBadge: true },
      },
      {
        // 未用过的密钥不参与早晚比较，升降序均放在有记录的密钥之后。
        accessorFn: (row) =>
          row.accessed_time > 0 ? row.accessed_time : undefined,
        sortUndefined: 'last',
        sortDescFirst: true,
        meta: { directSort: true },
        id: 'last_used',
        header: t('Last Used'),
        cell: ({ row }) => (
          <div className='text-xs'>
            <ApiKeyTimestampCell
              timestamp={row.original.accessed_time}
              now={now}
              locale={locale}
              justNowLabel={justNowLabel}
            />
          </div>
        ),
        enableHiding: false,
        size: 110,
      },
      {
        // 新列使用独立标识，旧版默认隐藏 created_time 的偏好不会遮住它。
        id: 'created_at',
        accessorFn: (row) =>
          row.created_time > 0 ? row.created_time : undefined,
        header: t('Created'),
        sortingFn: 'basic',
        sortDescFirst: true,
        sortUndefined: 'last',
        meta: { directSort: true },
        cell: ({ getValue }) => (
          <ApiKeyTimestampCell
            timestamp={getValue<number | undefined>() ?? 0}
            format='absolute'
            justNowLabel={justNowLabel}
          />
        ),
        size: 158,
      },
      {
        id: 'actions',
        header: () => t('Actions'),
        cell: ({ row }) => (
          <div className='flex items-center gap-2'>
            <ApiKeyDetails apiKey={row.original} now={now} />
            <DataTableRowActions row={row} />
          </div>
        ),
        meta: { pinned: 'right' as const },
      },
    ],
    [t, now, groupRatios, shouldReduceMotion, locale, justNowLabel, collator]
  )
}
