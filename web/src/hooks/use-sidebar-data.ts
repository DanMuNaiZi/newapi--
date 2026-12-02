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
  ClipboardList,
  CreditCard,
  FileText,
  FlaskConical,
  Key,
  LayoutDashboard,
  ListTodo,
  Medal,
  HandCoins,
  MessageSquare,
  PlugZap,
  Radio,
  ServerCog,
  Settings,
  ShieldCheck,
  Ticket,
  Trophy,
  User,
  Users,
  Wallet,
  Globe2,
  Gift,
  Workflow,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type {
  NavItem,
  SidebarBadges,
  SidebarData,
} from '@/components/layout/types'
import { getReadableModelSections } from '@/features/models/lib/section-access'
import {
  getSystemSettingsAccess,
  getSystemSettingsLandingPath,
} from '@/features/system-settings/utils/access'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import { useUserPreviewStore } from '@/stores/user-preview-store'

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(badges: SidebarBadges = {}): SidebarData {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const previewToken = useUserPreviewStore((state) => state.token)
  const isRoot = user?.role === ROLE.SUPER_ADMIN
  const can = (resource: string, action = ADMIN_PERMISSION_ACTIONS.READ) =>
    isRoot || hasPermission(user, resource, action)
  const systemSettingsAccess = getSystemSettingsAccess(user)

  const adminItems: NavItem[] = []
  if (can(ADMIN_PERMISSION_RESOURCES.CHANNEL)) {
    adminItems.push({
      title: t('Channels'),
      url: '/channels',
      icon: Radio,
    })
  }
  const modelLanding = getReadableModelSections(user)[0]
  if (modelLanding) {
    adminItems.push({
      title: t('Models'),
      url: `/models/${modelLanding}`,
      activeUrls: ['/models'],
      configUrls: ['/models'],
      icon: Box,
    })
  }
  if (can(ADMIN_PERMISSION_RESOURCES.USER)) {
    adminItems.push({
      title: t('Users'),
      url: '/users',
      icon: Users,
    })
  }
  if (can(ADMIN_PERMISSION_RESOURCES.REDEMPTION)) {
    adminItems.push({
      title: t('Redemption Codes'),
      url: '/redemption-codes',
      icon: Ticket,
    })
  }
  if (can(ADMIN_PERMISSION_RESOURCES.LOTTERY)) {
    adminItems.push({
      title: t('Lottery Management'),
      url: '/lotteries/admin',
      icon: Trophy,
    })
  }
  if (can(ADMIN_PERMISSION_RESOURCES.SUBSCRIPTION)) {
    adminItems.push({
      title: t('Subscriptions'),
      url: '/subscriptions',
      icon: CreditCard,
    })
  }
  if (can(ADMIN_PERMISSION_RESOURCES.PUBLIC_POOL)) {
    adminItems.push({
      title: t('Public Pool Management'),
      url: '/public-pool/admin',
      icon: Globe2,
    })
  }
  if (can(ADMIN_PERMISSION_RESOURCES.REFERRAL_CAMPAIGN)) {
    adminItems.push({
      title: t('Referral Campaign Management'),
      url: '/referral-campaigns/admin',
      icon: Gift,
    })
  }
  if (
    can(ADMIN_PERMISSION_RESOURCES.USER) ||
    can(ADMIN_PERMISSION_RESOURCES.SUBSCRIPTION)
  ) {
    adminItems.push({
      title: t('admin.manualPayments.title'),
      url: '/manual-payments',
      icon: HandCoins,
    })
  }
  if (can(ADMIN_PERMISSION_RESOURCES.SYSTEM_INFO)) {
    adminItems.push({
      title: t('System Info'),
      url: '/system-info',
      icon: ServerCog,
    })
  }
  if (isRoot) {
    adminItems.push(
      {
        title: t('Plugins'),
        url: '/task-plugins',
        icon: PlugZap,
      },
      {
        title: t('Request processing'),
        url: '/request-processing',
        icon: Workflow,
      }
    )
  }
  const systemSettingsLandingPath = getSystemSettingsLandingPath(user)
  if (systemSettingsLandingPath) {
    adminItems.push({
      title: t('System Settings'),
      url: systemSettingsLandingPath,
      activeUrls: ['/system-settings'],
      icon: Settings,
      badge: badges.modelPricing,
    })
  }

  const generalItems: NavItem[] = [
    {
      title: t('Overview'),
      url: '/dashboard/overview',
      icon: Activity,
    },
    {
      title: t('Dashboard'),
      url: '/dashboard/models',
      icon: LayoutDashboard,
    },
    {
      title: t('API Keys'),
      url: '/keys',
      icon: Key,
    },
    {
      title: t('Usage Logs'),
      url: '/usage-logs/common',
      icon: FileText,
    },
    {
      title: t('Audit Logs'),
      url: '/usage-logs/audit',
      icon: ClipboardList,
    },
    {
      title: t('Usage Rankings'),
      url: '/usage-rankings',
      icon: Medal,
    },
  ]
  if (
    isRoot ||
    user?.role === ROLE.ADMIN ||
    can(ADMIN_PERMISSION_RESOURCES.TASK_LOG)
  ) {
    generalItems.push({
      title: t('Task Logs'),
      url: '/usage-logs/task',
      activeUrls: ['/usage-logs/drawing'],
      configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
      icon: ListTodo,
    })
  }

  const data: SidebarData = {
    systemSettingsAccess,
    navGroups: [
      {
        id: 'chat',
        title: t('Chat'),
        items: [
          {
            title: t('Playground'),
            url: '/playground',
            icon: FlaskConical,
          },
          {
            title: t('Chat'),
            icon: MessageSquare,
            type: 'chat-presets',
          },
        ],
      },
      {
        id: 'general',
        title: t('General'),
        items: generalItems,
      },
      {
        id: 'personal',
        title: t('Personal'),
        items: [
          {
            title: t('Wallet'),
            url: '/wallet',
            icon: Wallet,
          },
          {
            title: t('Profile'),
            url: '/profile',
            icon: User,
          },
          {
            title: t('Security & Access'),
            url: '/security',
            icon: ShieldCheck,
          },
          {
            title: t('Public Pool'),
            url: '/public-pool',
            icon: Globe2,
          },
          {
            title: t('Referral Program'),
            url: '/referral-campaigns',
            icon: Gift,
          },
        ],
      },
      {
        id: 'admin',
        title: t('Admin'),
        items: adminItems,
      },
    ],
  }
  if (!previewToken) return data
  const previewPaths = new Set([
    '/dashboard/overview',
    '/dashboard/models',
    '/usage-logs/common',
    '/usage-logs/task',
    '/profile',
    '/wallet',
  ])
  return {
    systemSettingsAccess: getSystemSettingsAccess(null),
    navGroups: data.navGroups
      .map((group) => ({
        ...group,
        items: group.items.filter(
          (item) =>
            'url' in item &&
            typeof item.url === 'string' &&
            previewPaths.has(item.url)
        ),
      }))
      .filter((group) => group.items.length > 0),
  }
}
