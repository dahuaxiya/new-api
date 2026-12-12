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
import { Link } from '@tanstack/react-router'
import { Layers3, Settings2 } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { ChannelRouteGroups } from '@/features/group-management/group-context'
import { useStatus } from '@/hooks/use-status'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getChannelOps } from './api'
import { ChannelsDialogs } from './components/channels-dialogs'
import { ChannelsPrimaryButtons } from './components/channels-primary-buttons'
import { ChannelsProvider } from './components/channels-provider'
import { ChannelsTable } from './components/channels-table'
import { RetailAccounting } from './components/retail-accounting'
import { getRetailPricing, getRetailGroupBindings } from './retail-pricing-api'

/** 渠道管理复用原权限和操作；供货总览只在中转站向超级管理员展示。 */
export function Channels() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const identity = useAuthStore(
    (s) => `${s.auth.user?.id}:${s.auth.session?.sid}`
  )
  const retail = isRoot && status?.site_mode === 'retail'
  const prices = useQuery({
    queryKey: ['retail-pricing', identity],
    queryFn: ({ signal }) => getRetailPricing(signal),
    enabled: retail,
    retry: false,
  })
  const supply = useQuery({
    queryKey: ['retail-group-bindings', identity],
    queryFn: ({ signal }) => getRetailGroupBindings(signal),
    enabled: retail,
    retry: false,
  })
  const references = useMemo(() => {
    if (!retail) return undefined
    if (
      prices.isError ||
      supply.isError ||
      !supply.data ||
      !prices.data ||
      prices.data.version !== supply.data.version
    ) {
      return null
    }
    const state = supply.data
    const sites = new Map(
      [
        ...state.channels,
        ...(state.routing_channels ?? []),
        ...(state.rate_channels ?? []),
      ].map((c) => [c.id, c.site_id])
    )
    const result = new Map<number, string[]>()
    // 站点行也列出其下属渠道的请求线路，并标出真实渠道号。定价来源与标签不代表请求路由。
    for (const p of prices.data.book.products ?? []) {
      for (const route of p.routes ?? []) {
        const id = route.channel_id
        const site = sites.get(id)
        const label = p.withdrawn ? `${p.name} (${t('Withdrawn')})` : p.name
        result.set(id, [...(result.get(id) ?? []), label])
        if (site && site !== id) {
          result.set(site, [
            ...(result.get(site) ?? []),
            `${label} · ${t('Channel')} #${id}`,
          ])
        }
      }
    }
    return result
  }, [retail, prices.data, prices.isError, supply.data, supply.isError, t])
  const channelOpsQuery = useQuery({
    queryKey: ['channel-ops'],
    queryFn: async () => requireServerSuccess(await getChannelOps()),
    retry: false,
    staleTime: 5 * 60 * 1000,
  })
  const retryTimes = channelOpsQuery.data?.data?.retry_times
  const retryLabel =
    typeof retryTimes === 'number' ? `${t('Max Retries')}: ${retryTimes}` : null
  let retryBadge = null
  if (retryLabel) {
    retryBadge = isRoot ? (
      <Tooltip>
        <TooltipTrigger
          render={
            <Badge
              variant='outline'
              className='shrink-0 cursor-pointer'
              aria-label={t('Retry Settings')}
              render={
                <Link
                  to='/system-settings/request-policies/$section'
                  params={{ section: 'routing' }}
                />
              }
            />
          }
        >
          <span>{retryLabel}</span>
          <Settings2 data-icon='inline-end' />
        </TooltipTrigger>
        <TooltipContent>
          <p>{t('Retry Settings')}</p>
        </TooltipContent>
      </Tooltip>
    ) : (
      <Badge variant='outline' className='shrink-0'>
        {retryLabel}
      </Badge>
    )
  }

  return (
    <ChannelsProvider>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>
          <span className='flex min-w-0 items-center gap-2'>
            <span className='truncate'>{t('Channels')}</span>
            {retryBadge}
          </span>
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          {isRoot && status?.site_mode === 'retail' && (
            <>
              <Button
                variant='outline'
                render={<Link to='/groups' search={{ tab: 'rates' }} />}
              >
                <Layers3 aria-hidden />
                {t('Rates and sync')}
              </Button>
              <RetailAccounting />
            </>
          )}
          <ChannelsPrimaryButtons />
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <ChannelRouteGroups.Provider value={references}>
            <ChannelsTable />
          </ChannelRouteGroups.Provider>
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <ChannelsDialogs />
    </ChannelsProvider>
  )
}
