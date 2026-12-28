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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { Route as ChannelsRoute } from '@/routes/_authenticated/channels'
import { Route as ModelsIndex } from '@/routes/_authenticated/models'
import { Route as ModelsSection } from '@/routes/_authenticated/models/$section'
import { Route as SubscriptionsRoute } from '@/routes/_authenticated/subscriptions'
import { Route as UsersRoute } from '@/routes/_authenticated/users'
import { useAuthStore } from '@/stores/auth-store'
import { useUserPreviewStore } from '@/stores/user-preview-store'

import type { Channel } from '../../types'
import { ChannelsPrimaryButtons } from '../channels-primary-buttons'
import { ChannelsProvider } from '../channels-provider'
import { ChannelsTable } from '../channels-table'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []

function channel(name: string): Channel {
  return {
    id: 3,
    type: 1,
    key: '',
    status: 1,
    name,
    icon: '',
    created_time: 0,
    test_time: 0,
    response_time: 0,
    other: '',
    balance: 0,
    balance_updated_time: 0,
    models: 'gpt-4o',
    group: 'vip',
    used_quota: 0,
    other_info: '',
    remark: '',
    max_input_tokens: 0,
    channel_info: {
      is_multi_key: false,
      multi_key_size: 0,
      multi_key_polling_index: 0,
      multi_key_mode: 'random',
    },
    settings: '{}',
  }
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
})

afterEach(() => {
  cleanup()
  localStorage.clear()
  useAuthStore.getState().auth.reset()
  useUserPreviewStore.getState().clear()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
})

async function renderChannelsPage(searchGate: () => Promise<void>) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/channel/search') {
      await searchGate()
      return {
        data: {
          success: true,
          data: { items: [channel('prod')], total: 1, type_counts: {} },
        },
      }
    }
    if (url === '/api/system-info/sync') {
      return { data: { success: true, data: { nodes: [], topics: [] } } }
    }
    return { data: { success: true, data: ['vip'] } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const channelsRoute = createRoute({
    getParentRoute: () => auth,
    path: 'channels/',
    component: () => (
      <ChannelsProvider>
        <ChannelsPrimaryButtons />
        <ChannelsTable />
      </ChannelsProvider>
    ),
  })
  const initialEntry =
    '/channels/?filter=prod&group=%5B%22vip%22%5D&status=%5B%22enabled%22%5D&model=gpt-4o'
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([channelsRoute])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  expect((await screen.findAllByText('prod')).length).toBeGreaterThan(0)
  return get
}

it('refetches the channel list with the current filters and marks Refresh busy while it runs', async () => {
  let gate = Promise.resolve()
  const get = await renderChannelsPage(() => gate)
  const searchCalls = () =>
    get.mock.calls.filter(([url]) => url === '/api/channel/search')
  const refresh = screen.getByRole('button', { name: 'Refresh' })
  expect(searchCalls()).toHaveLength(1)
  expect(refresh).toHaveAttribute('aria-busy', 'false')

  let release!: () => void
  gate = new Promise((resolve) => {
    release = resolve
  })
  refresh.focus()
  await userEvent.setup().keyboard('{Enter}')

  await waitFor(() => expect(searchCalls()).toHaveLength(2))
  expect(searchCalls()[1][1]?.params).toEqual(searchCalls()[0][1]?.params)
  expect(refresh).toHaveAttribute('aria-busy', 'true')
  release()
  await waitFor(() => expect(refresh).toHaveAttribute('aria-busy', 'false'))
})

it('admits only the assigned management resources and model sections, not role numbers alone', () => {
  const channel = ChannelsRoute.options.beforeLoad as () => void
  const users = UsersRoute.options.beforeLoad as () => void
  const subscriptions = SubscriptionsRoute.options.beforeLoad as () => void
  const models = ModelsIndex.options.beforeLoad as () => void
  const section = ModelsSection.options.beforeLoad as (args: {
    params: { section: string }
  }) => void
  const denied = expect.objectContaining({
    options: expect.objectContaining({ to: '/403' }),
  })
  for (const resource of [
    'channel',
    'user',
    'subscription',
    'model',
    'vendor',
    'deployment',
  ]) {
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'delegated',
      role: 5,
      permissions: { admin_permissions: { [resource]: { read: true } } },
    })
    for (const [key, guard] of [
      ['channel', channel],
      ['user', users],
      ['subscription', subscriptions],
    ] as const) {
      if (resource === key) expect(guard).not.toThrow()
      else expect(guard).toThrow(denied)
    }
    const landing: Record<string, string> = {
      model: 'metadata',
      vendor: 'vendors',
      deployment: 'deployments',
    }
    const allowed = landing[resource]
    for (const name of ['metadata', 'vendors', 'deployments']) {
      const open = () => section({ params: { section: name } })
      if (name === allowed) expect(open).not.toThrow()
      else expect(open).toThrow(denied)
    }
    if (allowed) {
      expect(models).toThrow(
        expect.objectContaining({
          options: expect.objectContaining({
            to: '/models/$section',
            params: { section: allowed },
          }),
        })
      )
    } else expect(models).toThrow(denied)
  }
  useAuthStore.getState().auth.setUser({ id: 8, username: 'admin', role: 10 })
  expect(channel).toThrow(denied)
  useAuthStore.getState().auth.setUser({ id: 8, username: 'root', role: 100 })
  for (const guard of [channel, users, subscriptions]) {
    expect(guard).not.toThrow()
  }
  useUserPreviewStore
    .getState()
    .start('preview', 2_000_000_000, { id: 9, username: 'member' })
  for (const guard of [channel, users, subscriptions, models]) {
    expect(guard).toThrow(denied)
  }
})

it.each([
  {
    role: 5,
    write: false,
    operate: false,
    sensitive: false,
    diagnostics: false,
  },
  {
    role: 5,
    write: true,
    operate: false,
    sensitive: false,
    diagnostics: false,
  },
  {
    role: 5,
    write: false,
    operate: true,
    sensitive: false,
    diagnostics: false,
  },
  {
    role: 5,
    write: false,
    operate: false,
    sensitive: true,
    diagnostics: false,
  },
  {
    role: 5,
    write: false,
    operate: false,
    sensitive: false,
    diagnostics: true,
  },
  { role: 100, write: true, operate: true, sensitive: true, diagnostics: true },
])(
  'channel actions follow grants for role=$role write=$write operate=$operate sensitive=$sensitive diagnostics=$diagnostics',
  async ({ role, write, operate, sensitive, diagnostics }) => {
    useAuthStore.getState().auth.setUser({
      id: 8,
      username: 'manager',
      role,
      permissions:
        role === 100
          ? undefined
          : {
              admin_permissions: {
                channel: {
                  read: true,
                  write,
                  operate,
                  sensitive_write: sensitive,
                },
                usage_log: { upstream_error_view: diagnostics },
              },
            },
    })
    const user = userEvent.setup()
    await renderChannelsPage(() => Promise.resolve())
    const create = screen.getByRole('button', { name: /Create Channel/ })
    if (sensitive) expect(create).toBeEnabled()
    else expect(create).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'More actions' }))
    const actions = within(await screen.findByRole('menu'))
    for (const [name, allowed] of [
      ['Test All Channels', operate],
      ['Update All Balances', operate],
      ['Detect All Upstream Updates', operate],
      ['Repair Channel Consistency', operate],
      ['Apply All Upstream Updates', write],
      ['Delete All Disabled', sensitive],
    ] as const) {
      const item = actions.getByRole('menuitem', { name })
      if (allowed) expect(item).not.toHaveAttribute('aria-disabled', 'true')
      else expect(item).toHaveAttribute('aria-disabled', 'true')
    }
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'Table view' }))
    const row = within(await screen.findByRole('row', { name: /prod/ }))
    for (const [name, allowed] of [
      ['Edit', write],
      ['Test Connection', operate],
      ['Disable', operate],
    ] as const) {
      const btn = row.getByRole('button', { name })
      if (allowed) expect(btn).toBeEnabled()
      else expect(btn).toBeDisabled()
    }
    await user.click(row.getByRole('button', { name: 'Open menu' }))
    const menu = within(await screen.findByRole('menu'))
    expect(
      menu.getByRole('menuitem', { name: 'Usage report' })
    ).not.toHaveAttribute('aria-disabled', 'true')
    const errors = menu.queryByRole('menuitem', { name: 'Error Records' })
    if (diagnostics) expect(errors).toBeVisible()
    else expect(errors).not.toBeInTheDocument()
  }
)
