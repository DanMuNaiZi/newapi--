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
import { createFileRoute, redirect } from '@tanstack/react-router'

import { getReadableModelSections } from '@/features/models/lib/section-access'
import { getManagedAdminUser } from '@/hooks/use-managed-admin-user'

export const Route = createFileRoute('/_authenticated/models/')({
  beforeLoad: () => {
    const sections = getReadableModelSections(getManagedAdminUser())
    if (!sections.length) throw redirect({ to: '/403' })
    throw redirect({ to: '/models/$section', params: { section: sections[0] } })
  },
})
