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
import type { AxiosAdapter } from 'axios'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { getAllLogs } from '../api'

const originalAdapter = api.defaults.adapter

afterEach(() => {
  api.defaults.adapter = originalAdapter
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

it('keeps concurrent global usage log requests isolated across permission changes', async () => {
  const adapter = vi
    .fn<AxiosAdapter>()
    .mockImplementationOnce(async (config) => ({
      data: {
        success: true,
        data: {
          items: [{ actual_model_name: 'private-upstream-model' }],
          total: 1,
        },
      },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }))
    .mockImplementationOnce(async (config) => ({
      data: { success: true, data: { items: [{}], total: 1 } },
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
    }))
  api.defaults.adapter = adapter

  const operator = { id: 12, username: 'operator', role: ROLE.ADMIN }
  const setActualModelPermission = (actualModelView: boolean) => {
    useAuthStore.getState().auth.setUser({
      ...operator,
      permissions: {
        admin_permissions: {
          usage_log: { read: true, actual_model_view: actualModelView },
        },
      },
    })
  }

  setActualModelPermission(true)
  const permittedResponse = getAllLogs({ p: 1 })
  setActualModelPermission(false)
  const restrictedResponse = getAllLogs({ p: 1 })
  const [permitted, restricted] = await Promise.all([
    permittedResponse,
    restrictedResponse,
  ])

  expect(adapter).toHaveBeenCalledTimes(2)
  expect(permitted.data?.items[0]).toMatchObject({
    actual_model_name: 'private-upstream-model',
  })
  expect(restricted).toEqual({
    success: true,
    data: { items: [{}], total: 1 },
  })
})
