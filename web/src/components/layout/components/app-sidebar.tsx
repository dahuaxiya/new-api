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
import '@/styles/workspace-sidebar.css'
import { Link } from '@tanstack/react-router'
import { X } from 'lucide-react'
import { AnimatePresence, motion, useReducedMotion } from 'motion/react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { SignOutDialog } from '@/components/sign-out-dialog'
import { Button } from '@/components/ui/button'
import {
  Sidebar,
  SidebarContent,
  SidebarRail,
  useSidebar,
} from '@/components/ui/sidebar'
import { useLayout } from '@/context/layout-provider'
import { SiteSwitcher } from '@/features/auth/components/unified-account'
import { useSidebarView } from '@/hooks/use-sidebar-view'
import { useStatus } from '@/hooks/use-status'
import { useTopNavLinks } from '@/hooks/use-top-nav-links'
import { MOTION_TRANSITION, MOTION_VARIANTS } from '@/lib/motion'

import { MobilePreferences } from './mobile-preferences'
import { NavGroup } from './nav-group'
import { SidebarPersonalSettings } from './sidebar-personal-settings'
import { SidebarViewHeader } from './sidebar-view-header'

/**
 * 按现有路由和权限渲染导航，并为桌面及手机抽屉提供同一套视觉样式。
 * 样式容器必须放在 Sidebar 内部：手机导航通过 Portal 渲染，外层类名不会传入抽屉。
 * 导航过滤、折叠状态和返回入口继续由现有组件管理。
 */
export function AppSidebar() {
  const { collapsible, variant } = useLayout()
  const { key, view, navGroups } = useSidebarView()
  const { t } = useTranslation()
  const { phoneHeader, setOpenMobile } = useSidebar()
  const { status } = useStatus()
  const siteLinks = useTopNavLinks()
  const mobileRetail = phoneHeader && status?.site_mode === 'retail'
  const shouldReduce = useReducedMotion()
  // 手机抽屉关闭后会卸载底部菜单；确认状态必须留在抽屉外，才能继续取消或退出。
  const [signOutOpen, setSignOutOpen] = useState(false)

  return (
    <>
      <Sidebar
        collapsible={collapsible}
        variant={variant}
        className='workspace-sidebar-container'
      >
        <div className='workspace-sidebar'>
          {mobileRetail && (
            <div className='flex items-center justify-between border-b px-3'>
              <span className='text-sm font-semibold'>{t('Console')}</span>
              <Button
                size='icon'
                variant='ghost'
                className='size-11'
                aria-label={t('Close')}
                onClick={() => setOpenMobile(false)}
              >
                <X />
              </Button>
            </div>
          )}
          {view && <SidebarViewHeader view={view} />}

          <SidebarContent className='py-2'>
            {mobileRetail && (
              <nav
                aria-label={t('Toggle navigation menu')}
                className='flex flex-wrap gap-1 border-b px-2 pb-2'
              >
                {siteLinks.map((link) => (
                  <Link
                    key={link.href}
                    to={link.href}
                    preload={false}
                    onClick={() => setOpenMobile(false)}
                    className='bg-sidebar-accent inline-flex min-h-11 items-center rounded-lg px-2.5 text-sm'
                  >
                    {link.title}
                  </Link>
                ))}
              </nav>
            )}
            <AnimatePresence mode='wait' initial={false}>
              <motion.div
                key={key}
                initial={
                  shouldReduce ? false : MOTION_VARIANTS.sidebarSlide.initial
                }
                animate={MOTION_VARIANTS.sidebarSlide.animate}
                exit={
                  shouldReduce ? undefined : MOTION_VARIANTS.sidebarSlide.exit
                }
                transition={MOTION_TRANSITION.fast}
                className='flex flex-col'
              >
                {navGroups.map((props) => (
                  <NavGroup key={props.id || props.title} {...props} />
                ))}
              </motion.div>
            </AnimatePresence>
            <SiteSwitcher placement='sidebar' />
            {mobileRetail && (
              <div className='mt-auto px-3 py-2'>
                <MobilePreferences />
              </div>
            )}
          </SidebarContent>
          <SidebarPersonalSettings onSignOut={() => setSignOutOpen(true)} />
        </div>
        <SidebarRail />
      </Sidebar>
      <SignOutDialog open={signOutOpen} onOpenChange={setSignOutOpen} />
    </>
  )
}
