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
import {
  Activity,
  Box,
  ChartColumn,
  ClipboardList,
  FileWarning,
  CreditCard,
  FileText,
  Layers3,
  LayoutDashboard,
  PlugZap,
  Radio,
  ServerCog,
  Settings,
  Ticket,
  Users,
} from 'lucide-react'

import { retailOrigin } from '@/lib/retail-search'
import { ROLE } from '@/lib/roles'

import type { SidebarView } from '../types'

/** 管理工作区沿用既有受保护路由，导航切换不替代服务端的角色检查。 */
export const ADMIN_VIEW: SidebarView = {
  id: 'administration',
  pathPattern:
    /^\/(?:failure-logs|user-usage|users|channels|upstream-keys|models|groups|redemption-codes|subscriptions|system-info|request-processing|task-plugins|usage-logs|dashboard\/(?:models|flow|users))(?:\/|$)/,
  parent: { to: '/dashboard/overview', label: 'Back to user center' },
  getNavGroups: (t) => [
    {
      id: 'admin',
      title: t('Administration'),
      items: [
        {
          title: t('Request and response logs'),
          url: '/failure-logs',
          icon: FileWarning,
        },
        { title: t('Usage Logs'), url: '/usage-logs/common', icon: FileText },
        {
          title: t('Audit Logs'),
          url: '/usage-logs/audit',
          icon: ClipboardList,
        },
        {
          title: t('Model Call Analytics'),
          url: '/dashboard/models',
          icon: LayoutDashboard,
        },
        {
          title: t('Website Analytics (Umami)'),
          url: 'https://cloud.umami.is/analytics/us/websites/d0833c68-f65a-41de-8ad5-10a7c4f989f4',
          icon: Activity,
          external: true,
        },
        // 仅萝卜正式站展示这个固定站点的报表。百度仍会校验登录账号的查看权限。
        ...(location.origin === retailOrigin
          ? [
              {
                title: t('Baidu Analytics'),
                url: 'https://tongji.baidu.com/main/overview/10000748572/overview/index?siteId=23793825',
                icon: ChartColumn,
                external: true,
              },
            ]
          : []),
        {
          title: t('Channels'),
          url: '/channels',
          icon: Radio,
        },
        {
          title: t('Models'),
          url: '/models/metadata',
          icon: Box,
        },
        {
          title: t('Group Management'),
          url: '/groups',
          configUrls: ['/groups'],
          icon: Layers3,
          requiredRole: ROLE.SUPER_ADMIN,
        },
        {
          title: t('Users'),
          url: '/users',
          icon: Users,
        },
        {
          title: t('Redemption Codes'),
          url: '/redemption-codes',
          icon: Ticket,
        },
        {
          title: t('Subscriptions'),
          url: '/subscriptions',
          icon: CreditCard,
        },
        {
          title: t('System Info'),
          url: '/system-info',
          icon: ServerCog,
          requiredRole: ROLE.SUPER_ADMIN,
        },
        {
          title: t('Task Plugins'),
          url: '/task-plugins',
          icon: PlugZap,
          requiredRole: ROLE.SUPER_ADMIN,
        },
        {
          title: t('Request processing'),
          url: '/request-processing',
          icon: PlugZap,
          requiredRole: ROLE.SUPER_ADMIN,
        },
        {
          title: t('System Settings'),
          url: '/system-settings/site',
          activeUrls: ['/system-settings'],
          icon: Settings,
          requiredRole: ROLE.SUPER_ADMIN,
        },
      ],
    },
  ],
}
