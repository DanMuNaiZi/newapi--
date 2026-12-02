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
import { Navigate } from '@tanstack/react-router'
import type { ReactNode } from 'react'

import { useManagedAdminUser } from '@/hooks/use-managed-admin-user'
import { hasPermission } from '@/lib/admin-permissions'
import { useUserPreviewStore } from '@/stores/user-preview-store'

/** Recheck a mounted management page when a grant is revoked or preview starts. */
export function ManagedResourcePage(props: {
  resource: string
  children: ReactNode
}) {
  const user = useManagedAdminUser()
  const preview = useUserPreviewStore((state) => Boolean(state.token))
  // The action that enters preview owns navigation to the target profile.
  // Unmount privileged queries immediately without racing it to another page.
  if (preview) return null
  return hasPermission(user, props.resource, 'read') ? (
    props.children
  ) : (
    <Navigate to='/403' replace />
  )
}
