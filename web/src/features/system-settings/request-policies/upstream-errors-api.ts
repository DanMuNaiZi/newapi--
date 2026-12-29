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
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

export type UpstreamErrorDisplayRule =
  | { mode: 'inherit' }
  | { mode: 'sample' | 'custom'; status_code: number; message: string }

export type UpstreamErrorGroup = {
  group_key: string
  original_status_code: number
  error_type: string
  error_code: string
  occurrence_count: number
  channel_count: number
  model_count: number
  variant_count: number
  first_seen_time: number
  last_seen_time: number
  sample_message: string
  configurable: boolean
  by_message: boolean
  fallback: { status_code: number; message: string }
  rule: UpstreamErrorDisplayRule
}

export type UpstreamErrorFilters = {
  keyword: string
  filter: 'all' | 'enabled' | 'inherit'
}

type UpstreamErrorsPage = {
  items: UpstreamErrorGroup[]
  total: number
}

type Response<T> = { success: boolean; message?: string; data: T }
const upstreamErrorPath = '/api/option/upstream_errors'

export async function listUpstreamErrors(
  filters: UpstreamErrorFilters,
  page: number,
  size: number,
  signal: AbortSignal
): Promise<UpstreamErrorsPage> {
  const response = await api.get<Response<UpstreamErrorsPage>>(
    upstreamErrorPath,
    { params: { ...filters, p: page, size }, signal }
  )
  return requireServerSuccess(response.data).data
}

export async function saveUpstreamErrorRule(
  groupKey: string,
  rule: UpstreamErrorDisplayRule
): Promise<void> {
  const response = await api.put<Response<null>>(
    `${upstreamErrorPath}/${encodeURIComponent(groupKey)}`,
    rule
  )
  requireServerSuccess(response.data)
}
