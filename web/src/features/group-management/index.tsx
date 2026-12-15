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
import { getRouteApi, useLocation } from '@tanstack/react-router'
import {
  KeyRound,
  Network,
  ReceiptText,
  SlidersHorizontal,
  UsersRound,
} from 'lucide-react'
import { lazy, Suspense, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LoadingState } from '@/components/loading-state'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { RetailPricing } from '@/features/channels/components/retail-pricing'
import { defaultBillingSettings } from '@/features/system-settings/billing/defaults'
import { GroupPricingSection } from '@/features/system-settings/billing/group-pricing-section'
import { SettingsPage } from '@/features/system-settings/components/settings-page'
import { SettingsPageProvider } from '@/features/system-settings/components/settings-page-context'
import type { BillingSettings } from '@/features/system-settings/types'
import { InventoryPanel } from '@/features/upstream-keys'
import { useStatus } from '@/hooks/use-status'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { LinkedAccountGroups } from './linked-group-names'
import type { GroupReview, ReviewHandler } from './quote-coverage'
import { RetailGroupLaunch } from './retail-group-launch'

import './group-management.css'

const route = getRouteApi('/_authenticated/groups/')
const UsageCosts = lazy(() => import('./usage-costs'))
type GroupTab = NonNullable<ReturnType<typeof route.useSearch>['tab']>

/** 在原有管理页保留权限和设置加载流程，中转站才提供库存 Key 路由。
 * @return 当前站点的分组工作区。
 */
export function GroupManagement() {
  const { status } = useStatus()
  const { user, session } = useAuthStore((s) => s.auth)
  const { tab = 'routes' } = route.useSearch()
  const navigate = route.useNavigate()
  const hash = useLocation({ select: (location) => location.hash })
  const hasRouting =
    status?.site_mode === 'retail' && user?.role === ROLE.SUPER_ADMIN
  return (
    <SettingsPage<BillingSettings, 'group-management'>
      routePath='/_authenticated/groups/'
      defaultSettings={defaultBillingSettings}
      defaultSection='group-management'
      getSectionContent={(_section, settings) =>
        hasRouting ? (
          <GroupWorkspace
            key={`${user.id}:${session?.sid}`}
            identity={`${user.id}:${session?.sid}`}
            settings={settings}
            tab={tab}
            section={hash === 'pricing' ? 'pricing' : 'routes'}
            onTabChange={(next, section) =>
              void navigate({
                search: { tab: next },
                hash: section === 'pricing' ? 'pricing' : '',
                resetScroll: false,
              })
            }
          />
        ) : (
          <GroupPricingSection
            settings={settings}
            titleKey='Group Management'
          />
        )
      }
      getSectionMeta={() => ({ titleKey: 'Group Management' })}
    />
  )
}

/** 每个页签首次打开时才读取对应配置；切换或在浏览器中后退时保留当前会话的编辑草稿。
 * @param props 当前价表管理员身份、账号设置，以及由路由控制的页签。
 * @return 本站分组、库存 Key、倍率与成本查询入口。成本页隐藏时保留筛选但不轮询。
 */
export function GroupWorkspace(props: {
  identity: string
  settings: BillingSettings
  tab: GroupTab
  section?: 'pricing' | 'routes'
  onTabChange: (tab: GroupTab, section?: 'pricing' | 'routes') => void
}) {
  const { t } = useTranslation()
  const { tab } = props
  // 定位条件只在当前管理员的工作区内生效，不能通过切换页签销毁编辑器草稿。
  const [supplyReview, setSupplyReview] = useState<GroupReview>()
  const [review, setReview] = useState<GroupReview>()
  /** 线路与价格各自保留上次定位，来回核对不会丢失筛选或编辑草稿。 */
  const openReview: ReviewHandler = (section, target) => {
    if (section === 'supply') {
      setSupplyReview(target)
      props.onTabChange('keys')
      return
    }
    setReview(target)
    props.onTabChange('rates', section)
  }
  const [visited, setVisited] = useState<readonly GroupTab[]>([tab])
  // URL 也能通过旧书签或后退改变，不能只在按钮点击时登记已打开的页签。
  if (!visited.includes(tab)) setVisited([...visited, tab])
  const [accountActions, setAccountActions] = useState<HTMLDivElement | null>(
    null
  )
  // 倍率编辑器按传入的配置对象重置草稿。页签和保存按钮的切换不代表服务端配置变动。
  const accountForm = useMemo(
    () => <GroupPricingSection settings={props.settings} />,
    [props.settings]
  )
  return (
    <Tabs
      className='group-workspace'
      value={tab}
      onValueChange={(value) => props.onTabChange(value as GroupTab)}
    >
      <div className='gm-nav'>
        <TabsList variant='line' aria-label={t('Group Management')}>
          <TabsTrigger value='routes'>
            <Network aria-hidden />
            {t('Call group routes')}
          </TabsTrigger>
          <TabsTrigger value='keys'>
            <KeyRound aria-hidden />
            {t('Upstream Keys')}
          </TabsTrigger>
          <TabsTrigger value='rates'>
            <SlidersHorizontal aria-hidden />
            {t('Rates and sync')}
          </TabsTrigger>
          <TabsTrigger value='costs'>
            <ReceiptText aria-hidden />
            {t('Usage costs')}
          </TabsTrigger>
          <TabsTrigger value='accounts'>
            <UsersRound aria-hidden />
            {t('Account groups')}
          </TabsTrigger>
        </TabsList>
        <div ref={setAccountActions} hidden={tab !== 'accounts'} />
      </div>
      <TabsContent
        value='routes'
        keepMounted
        className='min-w-0 data-hidden:hidden'
      >
        {visited.includes('routes') && (
          <RetailGroupLaunch onReview={openReview} />
        )}
      </TabsContent>
      <TabsContent
        value='keys'
        keepMounted
        className='min-w-0 data-hidden:hidden'
      >
        {visited.includes('keys') && (
          <InventoryPanel
            identity={props.identity}
            review={supplyReview}
            onReview={openReview}
            clearReview={() => setSupplyReview(undefined)}
          />
        )}
      </TabsContent>
      <TabsContent
        value='rates'
        keepMounted
        className='min-w-0 data-hidden:hidden'
      >
        {visited.includes('rates') && (
          <RetailPricing
            review={review}
            onClearReview={() => setReview(undefined)}
            section={props.section}
            onSectionChange={(section) => props.onTabChange('rates', section)}
          />
        )}
      </TabsContent>
      <TabsContent
        value='costs'
        keepMounted
        className='min-w-0 data-hidden:hidden'
      >
        {visited.includes('costs') && (
          <Suspense fallback={<LoadingState />}>
            <UsageCosts identity={props.identity} active={tab === 'costs'} />
          </Suspense>
        )}
      </TabsContent>
      <TabsContent
        value='accounts'
        keepMounted
        className='gm-accounts min-w-0 data-hidden:hidden'
      >
        {visited.includes('accounts') && (
          <SettingsPageProvider actionsContainer={accountActions}>
            <p className='text-muted-foreground mb-3 text-sm'>
              {t(
                'Account groups manage user membership, top-ups, and general billing rules. Retail API Key prices are managed under Call group routes.'
              )}
            </p>
            <LinkedAccountGroups identity={props.identity}>
              {accountForm}
            </LinkedAccountGroups>
          </SettingsPageProvider>
        )}
      </TabsContent>
    </Tabs>
  )
}
