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
import { render, screen } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'

import type { UsageLog } from '../../data/schema'
import type { LogOtherData } from '../../types'
import { DetailsDialog } from '../dialogs/details-dialog'

const queryClients: QueryClient[] = []

function makeLog(other: LogOtherData, type: number): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type,
    content: 'request rejected',
    username: 'user',
    token_name: 'token',
    model_name: 'gpt-test',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: 'channel',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: 'req-1',
    upstream_request_id: '',
    actual_model_name: '',
  }
}

function renderDetails(
  other: LogOtherData,
  isAdmin: boolean,
  canSeeUpstreamError: boolean,
  type = 2
): void {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(['status'], {}, { updatedAt: freshAt })
  queryClients.push(queryClient)

  render(
    <QueryClientProvider client={queryClient}>
      <DetailsDialog
        log={makeLog(other, type)}
        isAdmin={isAdmin}
        isRoot={false}
        canSeeUpstreamError={canSeeUpstreamError}
        open
        onOpenChange={() => undefined}
      />
    </QueryClientProvider>
  )
}

afterEach(() => {
  for (const queryClient of queryClients) {
    queryClient.clear()
  }
  queryClients.length = 0
})

describe('usage log reject reason', () => {
  test.each([
    { isAdmin: true, grant: true, visible: true },
    { isAdmin: true, grant: false, visible: false },
    { isAdmin: false, grant: true, visible: false },
  ])(
    'shows an upstream rejection only with admin view and its grant ($isAdmin / $grant)',
    ({ isAdmin, grant, visible }) => {
      const reason = 'gemini_block_reason=private upstream diagnostic'
      renderDetails({ admin_info: { reject_reason: reason } }, isAdmin, grant)

      if (visible) expect(screen.getByText(reason)).toBeVisible()
      else expect(screen.queryByText(reason)).not.toBeInTheDocument()
    }
  )
})

test.each([true, false])(
  'legacy stream logs keep the termination summary and only show the diagnostic with grant=%s',
  (grant) => {
    const endError = 'private stream termination'
    const softError = 'private stream event'
    renderDetails(
      {
        stream_status: {
          status: 'error',
          end_reason: 'scanner_error',
          end_error: endError,
          errors: [softError],
          error_count: 1,
        },
      },
      true,
      grant
    )

    expect(screen.getByText('scanner_error')).toBeVisible()
    expect(screen.getByText('Soft Errors')).toBeVisible()
    if (grant) {
      expect(screen.getByText(endError)).toBeVisible()
      expect(screen.getByText(softError)).toBeVisible()
    } else {
      expect(screen.queryByText(endError)).not.toBeInTheDocument()
      expect(screen.queryByText(softError)).not.toBeInTheDocument()
    }
  }
)

test.each([true, false])(
  'legacy refund logs keep the task ID and only show the upstream failure with grant=%s',
  (grant) => {
    const reason = 'private reason for canceled upstream job'
    renderDetails({ task_id: 'job-123', reason }, true, grant, 6)

    expect(screen.getByText('job-123')).toBeVisible()
    if (grant) expect(screen.getByText(reason)).toBeVisible()
    else expect(screen.queryByText(reason)).not.toBeInTheDocument()
  }
)
