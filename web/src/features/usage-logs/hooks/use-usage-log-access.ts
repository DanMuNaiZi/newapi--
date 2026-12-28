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
import { useManagedAdminUser } from '@/hooks/use-managed-admin-user'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'

export function useUsageLogAccess() {
  const user = useManagedAdminUser()
  const canViewGlobalLogs = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.USAGE_LOG,
    ADMIN_PERMISSION_ACTIONS.READ
  )
  const canViewActualModel = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.USAGE_LOG,
    'actual_model_view'
  )

  const canViewUpstreamError = hasPermission(
    user,
    ADMIN_PERMISSION_RESOURCES.USAGE_LOG,
    'upstream_error_view'
  )

  return { canViewGlobalLogs, canViewActualModel, canViewUpstreamError }
}
