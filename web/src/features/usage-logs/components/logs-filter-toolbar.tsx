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
import type { Table } from '@tanstack/react-table'
import { ChevronDown, ListFilter, Loader2 } from 'lucide-react'
import { useState, type ComponentProps, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  DataTableMobileFilterPanel,
  DataTableViewOptions,
} from '@/components/data-table'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Drawer,
  DrawerContent,
  DrawerDescription,
  DrawerFooter,
  DrawerHeader,
  DrawerTitle,
  DrawerTrigger,
} from '@/components/ui/drawer'
import { Input } from '@/components/ui/input'
import { useMediaQuery } from '@/hooks'
import { cn } from '@/lib/utils'

interface LogsFilterToolbarProps<TData> {
  table: Table<TData>
  primaryFilters: ReactNode
  advancedFilters?: ReactNode
  defaultAdvancedOpen?: boolean
  /** 适用于五个常用筛选项和独立页头统计，宽度不足时将操作整体放到下一行。 */
  inlineActions?: boolean
  compactMobile?: boolean
  mobilePinnedFilters?: ReactNode
  mobileFilters?: ReactNode
  mobileDrawer?: { open: boolean; onOpenChange: (open: boolean) => void }
  mobileFilterCount?: number
  stats?: ReactNode
  actionStart?: ReactNode
  actionEnd?: ReactNode
  hasActiveFilters: boolean
  hasAdvancedActiveFilters?: boolean
  advancedFilterCount?: number
  searchLoading?: boolean
  searchDisabled?: boolean
  onReset: () => void
  onSearch: () => void
  className?: string
}

interface LogsFilterFieldProps {
  children: ReactNode
  wide?: boolean
  className?: string
}

export function LogsFilterField(props: LogsFilterFieldProps) {
  return (
    <div
      className={cn(
        'min-w-0 [&_[data-slot=select-trigger]]:w-full [&_[data-slot=select-trigger]]:text-sm [&_[data-slot=select-value]]:leading-5',
        props.wide && 'sm:col-span-2',
        props.className
      )}
    >
      {props.children}
    </div>
  )
}

export function LogsFilterInput(props: ComponentProps<typeof Input>) {
  return (
    <Input
      {...props}
      autoComplete='off'
      className={cn('h-8 min-w-0 text-sm leading-5', props.className)}
    />
  )
}

/**
 * 桌面按工具栏实际可用宽度排列操作，避免侧栏展开时挤压输入框。手机继续使用受控抽屉。
 * @param props 各日志页面的筛选字段、动作和可选的受控抽屉状态。
 * @return 桌面工具栏或带快捷操作的移动面板。
 */
export function LogsFilterToolbar<TData>(props: LogsFilterToolbarProps<TData>) {
  const { t } = useTranslation()
  // 站点模式可能晚于工具栏加载。手动展开或收起后才固定选择，避免刷新配置打断输入。
  const [advancedOverride, setAdvancedOverride] = useState<boolean>()
  const advancedOpen = advancedOverride ?? props.defaultAdvancedOpen ?? false
  const [localDrawerOpen, setLocalDrawerOpen] = useState(false)
  const mobileFiltersOpen = props.mobileDrawer?.open ?? localDrawerOpen
  const setMobileFiltersOpen =
    props.mobileDrawer?.onOpenChange ?? setLocalDrawerOpen
  const isMobile = useMediaQuery('(max-width: 640px)')

  const hasAdvancedFilters = props.advancedFilters != null
  const activeAdvancedCount =
    props.advancedFilterCount ?? (props.hasAdvancedActiveFilters ? 1 : 0)
  const activeMobileFilterCount = props.mobileFilterCount ?? activeAdvancedCount

  const handleMobileReset = () => {
    props.onReset()
    setMobileFiltersOpen(false)
  }

  const handleMobileSearch = () => {
    props.onSearch()
    setMobileFiltersOpen(false)
  }

  const advancedToggle = hasAdvancedFilters ? (
    <Button
      type='button'
      variant='ghost'
      onClick={() => setAdvancedOverride(!advancedOpen)}
      aria-expanded={advancedOpen}
      className={cn(
        'text-muted-foreground hover:text-foreground gap-1 px-2',
        props.hasAdvancedActiveFilters &&
          !advancedOpen &&
          'text-primary hover:text-primary'
      )}
    >
      {advancedOpen ? t('Collapse') : t('Expand')}
      {activeAdvancedCount > 0 && (
        <Badge className='ml-0.5 size-5 justify-center p-0 text-[10px]'>
          {activeAdvancedCount}
        </Badge>
      )}
      <ChevronDown
        className={cn(
          'size-3.5 transition-transform duration-200',
          advancedOpen && 'rotate-180'
        )}
      />
    </Button>
  ) : null

  if (isMobile && props.mobilePinnedFilters != null) {
    // 通用日志在现有折叠区收纳低频操作，其他日志仍使用原来的常驻按钮。
    const secondaryActions = (
      <>
        {props.actionEnd}
        <DataTableViewOptions table={props.table} />
      </>
    )
    return (
      <Drawer open={mobileFiltersOpen} onOpenChange={setMobileFiltersOpen}>
        <DataTableMobileFilterPanel
          compact={props.compactMobile}
          initiallyCollapsed={props.compactMobile}
          className={props.className}
          actions={
            <>
              {props.actionStart}
              <DrawerTrigger asChild>
                <Button
                  type='button'
                  variant={props.compactMobile ? 'outline' : 'ghost'}
                  aria-label={t('Filter')}
                  className={cn(
                    'text-muted-foreground hover:text-foreground gap-1 px-2',
                    props.compactMobile &&
                      'text-foreground min-h-9 gap-1.5 px-3',
                    activeMobileFilterCount > 0 &&
                      'text-primary hover:text-primary'
                  )}
                >
                  {props.compactMobile && <ListFilter aria-hidden='true' />}
                  {t('Filter')}
                  {activeMobileFilterCount > 0 && (
                    <Badge
                      className={cn(
                        !props.compactMobile &&
                          'ml-0.5 size-5 justify-center p-0 text-[10px]'
                      )}
                    >
                      {activeMobileFilterCount}
                    </Badge>
                  )}
                </Button>
              </DrawerTrigger>
              <Button
                type='button'
                onClick={props.onSearch}
                disabled={props.searchLoading || props.searchDisabled}
                aria-busy={props.searchLoading}
              >
                {props.searchLoading && <Loader2 className='animate-spin' />}
                {t('Search')}
              </Button>
              {!props.compactMobile && secondaryActions}
            </>
          }
        >
          {props.compactMobile ? (
            <div className='flex min-w-0 flex-col gap-2.5'>
              <div className='w-full min-w-0 [&_button]:min-h-9'>
                {props.mobilePinnedFilters}
              </div>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                {props.stats}
                <div className='ms-auto flex items-center gap-2 [&_button]:min-h-9'>
                  {secondaryActions}
                </div>
              </div>
            </div>
          ) : (
            <div className='grid gap-2'>
              <div className='grid gap-2'>{props.mobilePinnedFilters}</div>
              {props.stats}
            </div>
          )}
        </DataTableMobileFilterPanel>

        <DrawerContent className='max-h-[85dvh] p-0'>
          <div className='mx-auto flex w-full max-w-md flex-1 flex-col overflow-hidden'>
            <DrawerHeader className='border-border/70 border-b px-4 py-3 text-left'>
              <DrawerTitle>{t('Filter')}</DrawerTitle>
              <DrawerDescription>
                {t('Adjust filters, then search to refresh the logs.')}
              </DrawerDescription>
            </DrawerHeader>
            <div className='flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-4 py-3'>
              {props.mobileFilters ?? (
                <>
                  {props.primaryFilters}
                  {props.advancedFilters}
                </>
              )}
            </div>
            <DrawerFooter className='border-border/70 grid grid-cols-2 gap-2 border-t px-4 py-3'>
              <Button
                type='button'
                variant='outline'
                onClick={handleMobileReset}
                disabled={!props.hasActiveFilters}
              >
                {t('Reset')}
              </Button>
              <Button
                type='button'
                onClick={handleMobileSearch}
                disabled={props.searchLoading || props.searchDisabled}
              >
                {props.searchLoading && <Loader2 className='animate-spin' />}
                {t('Search')}
              </Button>
            </DrawerFooter>
          </div>
        </DrawerContent>
      </Drawer>
    )
  }

  const actions = (
    <div className='ms-auto flex max-w-full flex-wrap items-center justify-end gap-1.5 sm:gap-2'>
      {props.inlineActions && advancedToggle}
      {props.actionStart}
      <Button
        type='button'
        variant='outline'
        onClick={props.onReset}
        disabled={!props.hasActiveFilters}
      >
        {t('Reset')}
      </Button>
      <Button
        type='button'
        onClick={props.onSearch}
        disabled={props.searchLoading || props.searchDisabled}
      >
        {props.searchLoading && <Loader2 className='animate-spin' />}
        {t('Search')}
      </Button>
      {props.actionEnd}
      <DataTableViewOptions table={props.table} />
    </div>
  )

  return (
    <div
      className={cn(
        props.inlineActions
          ? '@container/log-filters'
          : 'bg-card/50 rounded-lg border p-2.5 sm:p-3',
        props.className
      )}
    >
      <div className='flex flex-wrap items-start gap-2'>
        {/* 主筛选区与操作组各自保持完整，长翻译或较窄容器会自然换行。 */}
        <div
          className={cn(
            'grid min-w-0 flex-1 gap-2',
            props.inlineActions
              ? 'basis-[44rem] grid-cols-3 @min-[44rem]/log-filters:grid-cols-[minmax(15rem,2fr)_1.2fr_1fr_1fr_1.1fr] @min-[44rem]/log-filters:[&>*:first-child]:col-span-1'
              : 'grid-cols-1 sm:grid-cols-[repeat(auto-fit,minmax(10rem,1fr))]'
          )}
        >
          {props.primaryFilters}
        </div>
        {props.inlineActions ? actions : advancedToggle}
      </div>

      {advancedOpen && props.advancedFilters && (
        <div className='mt-2 grid grid-cols-1 gap-2 sm:grid-cols-[repeat(auto-fit,minmax(10rem,1fr))]'>
          {props.advancedFilters}
        </div>
      )}

      {!props.inlineActions && (
        <div className='mt-2 flex flex-wrap items-center gap-2'>
          {props.stats}
          {actions}
        </div>
      )}
    </div>
  )
}
