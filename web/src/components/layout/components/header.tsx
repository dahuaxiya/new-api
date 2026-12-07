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
import { Menu } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { SidebarTrigger, useSidebar } from '@/components/ui/sidebar'
import { cn } from '@/lib/utils'

type HeaderProps = React.HTMLAttributes<HTMLElement>

/** 手机用菜单图标打开导航抽屉；桌面保留侧栏折叠按钮。
 * @param props 顶栏内容与外观。
 * @return 使用当前侧栏状态的导航入口和页面操作。
 */
export function Header({ className, children, ...props }: HeaderProps) {
  const { t } = useTranslation()
  const { phoneHeader, openMobile, toggleSidebar } = useSidebar()
  return (
    <header
      data-phone-header={phoneHeader || undefined}
      className={cn(
        'sticky top-0 z-40 h-[var(--app-header-height,3rem)] w-full shrink-0 bg-transparent',
        className
      )}
      {...props}
    >
      <div className='flex h-full items-center gap-1.5 px-2 sm:gap-2 sm:px-3'>
        {phoneHeader ? (
          <Button
            size='icon'
            variant='ghost'
            className='size-11'
            onClick={toggleSidebar}
            aria-expanded={openMobile}
            aria-label={t('Toggle navigation menu')}
          >
            <Menu />
          </Button>
        ) : (
          <SidebarTrigger variant='ghost' className='size-8' />
        )}
        {children}
      </div>
    </header>
  )
}
