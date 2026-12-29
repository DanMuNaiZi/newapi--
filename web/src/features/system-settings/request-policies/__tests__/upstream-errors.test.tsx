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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type {
  UpstreamErrorDisplayRule,
  UpstreamErrorGroup,
} from '../upstream-errors-api'
import { UpstreamErrorsSection } from '../upstream-errors-section'

const catalogPath = '/api/option/upstream_errors'
const fallback = { status_code: 503, message: 'Original channel message' }
const streamingNote =
  'Task queries and streams that have already started only update the error message and keep the original response status.'
const group: UpstreamErrorGroup = {
  group_key: 'content-blocked',
  original_status_code: 400,
  error_type: 'openai_error',
  error_code: 'content_policy_violation',
  occurrence_count: 30,
  channel_count: 3,
  model_count: 2,
  variant_count: 4,
  first_seen_time: 1780000000,
  last_seen_time: 1780001000,
  sample_message: 'The provider blocked this request.',
  by_message: false,
  configurable: true,
  fallback,
  rule: { mode: 'inherit' },
}
let groups: UpstreamErrorGroup[]
let client: QueryClient

function grantPermissions(readDiagnostics: boolean, write: boolean) {
  useAuthStore.getState().auth.setUser({
    id: 9,
    username: 'operator',
    role: 10,
    permissions: {
      admin_permissions: {
        system_settings: { read: true, write },
        usage_log: { upstream_error_view: readDiagnostics },
      },
    },
  })
}

function show() {
  render(
    <QueryClientProvider client={client}>
      <UpstreamErrorsSection />
    </QueryClientProvider>
  )
}

async function selectError(name = group.error_code) {
  await userEvent.click(await screen.findByRole('button', { name }))
  return screen.findByRole('combobox', { name: 'Display mode' })
}

async function confirmRule(title: string) {
  const dialog = await screen.findByRole('alertdialog', { name: title })
  await userEvent.click(within(dialog).getByRole('button', { name: 'Confirm' }))
}

beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  groups = [group]
  grantPermissions(true, true)
  vi.spyOn(api, 'get').mockImplementation(async () => ({
    data: { success: true, data: { items: groups, total: groups.length } },
  }))
  vi.spyOn(api, 'put').mockImplementation(async (url, rule) => {
    groups = groups.map((item) =>
      url === `${catalogPath}/${item.group_key}`
        ? { ...item, rule: rule as UpstreamErrorDisplayRule }
        : item
    )
    return { data: { success: true, data: null } }
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

describe('global upstream error display', () => {
  it('fetches no diagnostics when the upstream-error permission is missing', () => {
    grantPermissions(false, true)
    show()
    expect(
      screen.getByText('You do not have permission to view upstream errors.')
    ).toBeVisible()
    expect(api.get).not.toHaveBeenCalled()
  })

  it('lets a read-only administrator preview without offering an editor', async () => {
    grantPermissions(true, false)
    show()
    await userEvent.click(
      await screen.findByRole('button', { name: group.error_code })
    )
    expect(screen.getByRole('tab', { name: 'Message preview' })).toBeVisible()
    expect(screen.getByRole('region', { name: 'Display mode' })).toHaveFocus()
    expect(screen.queryByRole('combobox', { name: 'Display mode' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Save changes' })).toBeNull()
  })

  it('combines keyword and rule state in the server search', async () => {
    show()
    await screen.findByRole('table')
    await userEvent.type(screen.getByRole('searchbox'), 'content')
    await userEvent.click(screen.getByRole('button', { name: 'Search' }))
    await userEvent.selectOptions(
      screen.getByRole('combobox', { name: 'Filter by display mode' }),
      'enabled'
    )
    await waitFor(() => {
      expect(api.get).toHaveBeenLastCalledWith(catalogPath, {
        params: { p: 1, size: 20, keyword: 'content', filter: 'enabled' },
        signal: expect.any(AbortSignal),
      })
    })
  })

  it('previews a custom public message and saves it after confirmation', async () => {
    show()
    const mode = await selectError()
    await userEvent.selectOptions(mode, 'custom')
    const save = screen.getByRole('button', { name: 'Save changes' })
    expect(save).toBeDisabled()
    const status = screen.getByRole('spinbutton', {
      name: 'Public HTTP status',
    })
    expect(screen.getByText(streamingNote)).toBeVisible()
    await userEvent.clear(status)
    await userEvent.type(status, '200')
    await userEvent.type(
      screen.getByRole('textbox', { name: 'Message' }),
      'Try again after editing your prompt.'
    )
    expect(save).toBeDisabled()
    await userEvent.clear(status)
    await userEvent.type(status, '422')
    await userEvent.click(
      screen.getByRole('tab', { name: 'API example (OpenAI)' })
    )
    expect(screen.getByRole('tabpanel')).toHaveTextContent(
      '"message": "Try again after editing your prompt."'
    )
    await userEvent.click(save)
    expect(api.put).not.toHaveBeenCalled()
    await confirmRule('Enable global error display')
    expect(api.put).toHaveBeenLastCalledWith(
      `${catalogPath}/${group.group_key}`,
      {
        mode: 'custom',
        status_code: 422,
        message: 'Try again after editing your prompt.',
      }
    )
  })

  it.each(['task_failure', 'task_stream_failure'])(
    'edits only the public message for %s with its original response status unchanged',
    async (errorType) => {
      groups = [
        {
          ...group,
          error_code: '',
          error_type: errorType,
          original_status_code: 0,
        },
      ]
      show()
      const mode = await selectError(errorType)
      await userEvent.selectOptions(mode, 'custom')
      await userEvent.type(
        screen.getByRole('textbox', { name: 'Message' }),
        'Check your reference file.'
      )
      const preview = within(
        screen.getByRole('region', { name: 'User preview' })
      )
      expect(preview.getByText('Check your reference file.')).toBeVisible()
      expect(
        preview.queryByRole('tab', { name: 'API example (OpenAI)' })
      ).toBeNull()
      expect(preview.queryByText(/HTTP \d+/)).toBeNull()
      expect(
        screen.queryByRole('spinbutton', { name: 'Public HTTP status' })
      ).toBeNull()
      expect(screen.getByText(streamingNote)).toBeVisible()
      await userEvent.click(
        screen.getByRole('button', { name: 'Save changes' })
      )
      await confirmRule('Enable global error display')
      expect(api.put).toHaveBeenLastCalledWith(
        `${catalogPath}/${group.group_key}`,
        {
          mode: 'custom',
          status_code: 503,
          message: 'Check your reference file.',
        }
      )
    }
  )

  it('requires approval and sends only the fixed sample that was shown', async () => {
    show()
    const mode = await selectError()
    await userEvent.selectOptions(mode, 'sample')
    const save = screen.getByRole('button', { name: 'Save changes' })
    expect(save).toBeDisabled()
    await userEvent.click(
      screen.getByRole('checkbox', {
        name: 'I approve this exact text for all users.',
      })
    )
    await userEvent.click(save)
    await confirmRule('Enable global error display')
    expect(api.put).toHaveBeenLastCalledWith(
      `${catalogPath}/${group.group_key}`,
      {
        mode: 'sample',
        status_code: 400,
        message: group.sample_message,
      }
    )
  })

  it('keeps the rule unpublished when the sample has changed and requires a fresh review', async () => {
    vi.mocked(api.put).mockResolvedValueOnce({
      data: {
        success: false,
        message: 'The error sample has changed. Refresh and review it again.',
      },
    })
    show()
    const mode = await selectError()
    await userEvent.selectOptions(mode, 'sample')
    await userEvent.click(
      screen.getByRole('checkbox', {
        name: 'I approve this exact text for all users.',
      })
    )
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await confirmRule('Enable global error display')
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'The error sample has changed. Refresh and review it again.'
    )
    groups = [{ ...group, sample_message: 'A new diagnostic sample.' }]
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await userEvent.selectOptions(
      await screen.findByRole('combobox', { name: 'Display mode' }),
      'sample'
    )
    expect(
      screen.getByRole('checkbox', {
        name: 'I approve this exact text for all users.',
      })
    ).not.toBeChecked()
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  })

  it('can restore an enabled rule after its diagnostic records disappear', async () => {
    groups = [
      {
        ...group,
        configurable: false,
        sample_message: '',
        occurrence_count: 0,
        rule: {
          mode: 'custom',
          status_code: 429,
          message: 'Published message',
        },
      },
    ]
    show()
    await userEvent.click(
      await screen.findByRole('button', { name: group.error_code })
    )
    expect(screen.queryByRole('combobox', { name: 'Display mode' })).toBeNull()
    await userEvent.click(
      screen.getByRole('button', { name: 'Restore original rules' })
    )
    await confirmRule('Restore original rules')
    expect(api.put).toHaveBeenLastCalledWith(
      `${catalogPath}/${group.group_key}`,
      {
        mode: 'inherit',
      }
    )
    expect(
      await screen.findByText(fallback.message, {
        selector: '[role=tabpanel] p',
      })
    ).toBeVisible()
  })
})
