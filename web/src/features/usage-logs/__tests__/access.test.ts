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
import assert from 'node:assert/strict'

import { act, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import { useUserPreviewStore } from '@/stores/user-preview-store'

import {
  resolveLogsViewAccess,
  UsageLogsProvider,
  useLogsViewScope,
} from '../components/usage-logs-provider'
import { useUsageLogAccess } from '../hooks/use-usage-log-access'

afterEach(() => {
  useUserPreviewStore.getState().clear()
  useAuthStore.getState().auth.reset()
})

describe('usage log access tier', () => {
  test('switching to personal logs hides diagnostics even for root', () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const { result } = renderHook(useLogsViewScope, {
      wrapper: UsageLogsProvider,
    })
    expect(result.current.canViewActualModel).toBe(true)
    expect(result.current.canViewUpstreamError).toBe(true)
    act(() => result.current.setViewScope('self'))
    expect(result.current.canViewActualModel).toBe(false)
    expect(result.current.canViewUpstreamError).toBe(false)
  })

  test('error diagnostics require a separate grant from real model diagnostics and global log access', () => {
    const operator = { id: 12, username: 'legacy-admin', role: ROLE.ADMIN }
    const setGrants = (read: boolean, actual: boolean, error = false) => {
      useAuthStore.getState().auth.setUser({
        ...operator,
        permissions: {
          admin_permissions: {
            usage_log: {
              read,
              actual_model_view: actual,
              upstream_error_view: error,
            },
          },
        },
      })
    }
    setGrants(true, true)
    const { result } = renderHook(useLogsViewScope, {
      wrapper: UsageLogsProvider,
    })
    expect(result.current).toMatchObject({
      canManageScope: true,
      canViewActualModel: true,
      canViewUpstreamError: false,
    })
    act(() => setGrants(true, false, true))
    expect(result.current).toMatchObject({
      canManageScope: true,
      canViewActualModel: false,
      canViewUpstreamError: true,
    })
    act(() => setGrants(true, false))
    expect(result.current).toMatchObject({
      canManageScope: true,
      canViewActualModel: false,
      canViewUpstreamError: false,
    })
    act(() => setGrants(false, false, true))
    expect(result.current).toMatchObject({
      canManageScope: false,
      canViewActualModel: false,
      canViewUpstreamError: false,
    })
  })

  test('preview reads the member log view even while the operator is Root', () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    const { result } = renderHook(useUsageLogAccess)
    act(() =>
      useUserPreviewStore
        .getState()
        .start('test-preview', 2_000_000_000, { id: 2, username: 'member' })
    )
    expect(result.current).toEqual({
      canViewGlobalLogs: false,
      canViewActualModel: false,
      canViewUpstreamError: false,
    })
    act(() => useUserPreviewStore.getState().clear())
    expect(result.current).toEqual({
      canViewGlobalLogs: true,
      canViewActualModel: true,
      canViewUpstreamError: true,
    })
  })

  test('keeps users and elevated self views on the self tier', () => {
    assert.equal(resolveLogsViewAccess(ROLE.USER, 'all'), 'self')
    assert.equal(resolveLogsViewAccess(ROLE.ADMIN, 'self'), 'self')
    assert.equal(resolveLogsViewAccess(ROLE.SUPER_ADMIN, 'self'), 'self')
  })

  test('distinguishes admin and root while viewing all logs', () => {
    assert.equal(resolveLogsViewAccess(ROLE.ADMIN, 'all'), 'admin')
    assert.equal(resolveLogsViewAccess(ROLE.SUPER_ADMIN, 'all'), 'root')
  })

  test('allows a delegated administrator with permission to use admin scope', () => {
    assert.equal(
      resolveLogsViewAccess(ROLE.AUTHORIZED_ADMIN, 'all', true),
      'admin'
    )
    assert.equal(
      resolveLogsViewAccess(ROLE.AUTHORIZED_ADMIN, 'all', false),
      'self'
    )
  })
})
