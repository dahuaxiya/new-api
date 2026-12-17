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
import { getRouteApi, useNavigate } from '@tanstack/react-router'
import { lazy, Suspense, useCallback, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import type { NavGroup } from '@/components/layout/types'
import { LoadingState } from '@/components/loading-state'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { CacheStatsDialog } from '@/features/system-settings/general/channel-affinity/cache-stats-dialog'
import { useMediaQuery } from '@/hooks'
import { useSidebarConfig } from '@/hooks/use-sidebar-config'
import { useStatus } from '@/hooks/use-status'
import { useAuthStore } from '@/stores/auth-store'

import { CommonLogsStats } from './components/common-logs-stats'
import { UserInfoDialog } from './components/dialogs/user-info-dialog'
import { RetailLogCatalogProvider } from './components/retail-log-group'
import {
  type LogsViewScope,
  UsageLogsProvider,
  useLogsViewScope,
  useUsageLogsContext,
} from './components/usage-logs-provider'
import { UsageLogsTable } from './components/usage-logs-table'
import {
  isUsageLogsSectionId,
  USAGE_LOGS_DEFAULT_SECTION,
  type UsageLogsSectionId,
} from './section-registry'

const route = getRouteApi('/_authenticated/usage-logs/$section')
const TASK_LOG_SECTIONS = ['drawing', 'task'] as const
const UsageCosts = lazy(() => import('./usage-costs'))

const SECTION_META: Record<UsageLogsSectionId, { titleKey: string }> = {
  common: {
    titleKey: 'Common Logs',
  },
  costs: { titleKey: 'Usage costs' },
  drawing: {
    titleKey: 'Drawing Logs',
  },
  task: {
    titleKey: 'Task Logs',
  },
}

/**
 * 零售站用页签标识当前视图，桌面汇总与范围选择同排。切换账号或范围时重新挂载汇总，避免显示上一身份的占位值。
 * @return 当前路由可用的日志或成本视图。
 */
function UsageLogsContent() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const params = route.useParams()
  const activeCategory: UsageLogsSectionId =
    params.section && isUsageLogsSectionId(params.section)
      ? params.section
      : USAGE_LOGS_DEFAULT_SECTION
  const {
    selectedUserId,
    userInfoDialogOpen,
    setUserInfoDialogOpen,
    affinityTarget,
    affinityDialogOpen,
    setAffinityDialogOpen,
  } = useUsageLogsContext()
  const { canManageScope, viewScope, setViewScope, isAdminView } =
    useLogsViewScope()
  const retail = useStatus().status?.site_mode === 'retail'
  const isMobile = useMediaQuery('(max-width: 640px)')
  const identity = useAuthStore((state) =>
    state.auth.user
      ? `${state.auth.user.id}:${state.auth.session?.sid}:${isAdminView}`
      : ''
  )
  const tabNavGroups = useMemo<NavGroup[]>(
    () => [
      {
        title: 'Task Logs',
        items: TASK_LOG_SECTIONS.map((section) => ({
          title: SECTION_META[section].titleKey,
          url: `/usage-logs/${section}`,
        })),
      },
    ],
    []
  )
  const filteredTabGroups = useSidebarConfig(tabNavGroups)
  const visibleSections = useMemo(
    () =>
      (filteredTabGroups[0]?.items ?? [])
        .map((item) => {
          if (!('url' in item) || typeof item.url !== 'string') return null
          return item.url.split('/').pop() ?? null
        })
        .filter((section): section is UsageLogsSectionId =>
          Boolean(section && isUsageLogsSectionId(section))
        ),
    [filteredTabGroups]
  )

  const handleSectionChange = useCallback(
    (section: string) => {
      void navigate({
        to: '/usage-logs/$section',
        params: { section: section as UsageLogsSectionId },
      })
    },
    [navigate]
  )

  const handleViewScopeChange = useCallback(
    (scope: string) => {
      if (scope === 'all' || scope === 'self') {
        setViewScope(scope as LogsViewScope)
      }
    },
    [setViewScope]
  )

  const isTask = activeCategory === 'drawing' || activeCategory === 'task'
  const useTabHeading = retail && !isTask
  const pageMeta = isTask ? SECTION_META.task : SECTION_META.common
  const sections = isTask ? visibleSections : (['common', 'costs'] as const)
  const sectionTabs = (
    <Tabs value={activeCategory} onValueChange={handleSectionChange}>
      <TabsList
        aria-label={t(isTask ? 'Task Logs' : 'Usage Logs')}
        variant={useTabHeading ? 'line' : 'default'}
        className='max-w-full flex-wrap justify-start group-data-horizontal/tabs:h-auto'
      >
        {sections.map((section) => (
          <TabsTrigger
            key={section}
            value={section}
            className={
              useTabHeading
                ? 'data-active:text-primary after:bg-primary text-base font-semibold max-[360px]:px-1 max-[360px]:text-sm'
                : undefined
            }
          >
            {t(SECTION_META[section].titleKey)}
          </TabsTrigger>
        ))}
      </TabsList>
    </Tabs>
  )

  return (
    <>
      <SectionPageLayout
        fixedContent
        titleNavigation={useTabHeading && sectionTabs}
      >
        <SectionPageLayout.Title>
          {t(
            useTabHeading
              ? SECTION_META[activeCategory].titleKey
              : pageMeta.titleKey
          )}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          {/* 手机保留折叠面板中的汇总，成本页由自身展示对应统计。 */}
          {!isMobile && retail && activeCategory === 'common' && (
            <CommonLogsStats key={identity} />
          )}
          {canManageScope && (
            <Tabs value={viewScope} onValueChange={handleViewScopeChange}>
              <TabsList>
                <TabsTrigger value='all'>{t('All')}</TabsTrigger>
                <TabsTrigger value='self'>{t('Only Mine')}</TabsTrigger>
              </TabsList>
            </Tabs>
          )}
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='flex h-full min-h-0 flex-col gap-4'>
            {isTask && visibleSections.length > 1 && sectionTabs}
            <div className='min-h-0 min-w-0 flex-1'>
              {activeCategory === 'costs' && retail && identity && (
                <div className='h-full overflow-auto'>
                  <Suspense fallback={<LoadingState />}>
                    <UsageCosts
                      key={identity}
                      identity={identity}
                      admin={isAdminView}
                    />
                  </Suspense>
                </div>
              )}
              {(activeCategory === 'common' ||
                (activeCategory === 'costs' && !retail)) && (
                <RetailLogCatalogProvider>
                  <UsageLogsTable logCategory='common' />
                </RetailLogCatalogProvider>
              )}
              {isTask && <UsageLogsTable logCategory={activeCategory} />}
            </div>
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <UserInfoDialog
        userId={selectedUserId}
        open={userInfoDialogOpen}
        onOpenChange={setUserInfoDialogOpen}
      />

      <CacheStatsDialog
        open={affinityDialogOpen}
        onOpenChange={setAffinityDialogOpen}
        target={
          affinityTarget
            ? {
                rule_name: affinityTarget.rule_name || '',
                using_group:
                  affinityTarget.using_group ||
                  affinityTarget.selected_group ||
                  '',
                key_hint: affinityTarget.key_hint || '',
                key_fp: affinityTarget.key_fp || '',
              }
            : null
        }
      />
    </>
  )
}

export function UsageLogs() {
  return (
    <UsageLogsProvider>
      <UsageLogsContent />
    </UsageLogsProvider>
  )
}
