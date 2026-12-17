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
import { getRouteApi } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { Skeleton } from '@/components/ui/skeleton'
import { formatUsageLogQuota } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getLogStats, getUserLogStats } from '../api'
import { DEFAULT_LOG_STATS } from '../constants'
import { buildApiParams } from '../lib/utils'
import { useLogsViewScope, useUsageLogsContext } from './usage-logs-provider'

const route = getRouteApi('/_authenticated/usage-logs/$section')

/** 并排显示同一查询口径的指标，用分隔线区分数值，不与筛选按钮争夺视觉焦点。 */
function StatBadge(props: { label: string; value: string | number }) {
  return (
    <span className='inline-flex items-baseline gap-1.5 px-3 text-xs first:ps-0 last:pe-0'>
      <span className='text-muted-foreground'>{props.label}</span>
      <span className='text-foreground/85 font-mono font-semibold tabular-nums'>
        {props.value}
      </span>
    </span>
  )
}

/** 显示支持当前筛选条件的用量汇总；无法按请求 ID 汇总时不展示其他请求的费用。 */
export function CommonLogsStats() {
  const { t } = useTranslation()
  const { isAdminView: isAdmin } = useLogsViewScope()
  const searchParams = route.useSearch()
  const { sensitiveVisible } = useUsageLogsContext()

  // 汇总接口不按请求 ID 筛选；精确定位时不能发起无日期限制的全站汇总。
  const exactRequest = !!(
    searchParams.requestId || searchParams.upstreamRequestId
  )
  const { data: stats, isLoading } = useQuery({
    enabled: !exactRequest,
    queryKey: ['usage-logs-stats', isAdmin, searchParams],
    queryFn: async () => {
      const params = buildApiParams({
        page: 1,
        pageSize: 1,
        searchParams,
        columnFilters: [],
        isAdmin,
      })

      const result = isAdmin
        ? requireServerSuccess(await getLogStats(params))
        : requireServerSuccess(await getUserLogStats(params))

      return result.success
        ? result.data || DEFAULT_LOG_STATS
        : DEFAULT_LOG_STATS
    },
    placeholderData: (previousData) => previousData,
  })

  if (exactRequest) return null
  if (isLoading) {
    return (
      <div className='flex h-7 max-w-full items-center gap-2'>
        <Skeleton className='h-4 w-24' />
        <Skeleton className='h-4 w-16' />
        <Skeleton className='h-4 w-16' />
      </div>
    )
  }

  return (
    <div className='flex min-h-7 flex-wrap items-center divide-x'>
      <StatBadge
        label={t('Usage')}
        value={
          sensitiveVisible ? formatUsageLogQuota(stats?.quota || 0) : '••••'
        }
      />
      <StatBadge label={t('RPM')} value={stats?.rpm || 0} />
      <StatBadge label={t('TPM')} value={stats?.tpm || 0} />
    </div>
  )
}
