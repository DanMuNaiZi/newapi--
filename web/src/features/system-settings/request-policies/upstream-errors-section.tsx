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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  DataTablePagination,
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsCard } from '../components/settings-card'
import { UpstreamErrorRuleEditor } from './upstream-error-rule-editor'
import {
  listUpstreamErrors,
  saveUpstreamErrorRule,
  type UpstreamErrorDisplayRule,
  type UpstreamErrorFilters,
  type UpstreamErrorGroup,
} from './upstream-errors-api'

const emptyErrors: UpstreamErrorGroup[] = []
const defaultPagination = { pageIndex: 0, pageSize: 20 }
const defaultFilters: UpstreamErrorFilters = { keyword: '', filter: 'all' }

export function UpstreamErrorsSection() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canViewDiagnostics = hasPermission(
    user,
    'usage_log',
    'upstream_error_view'
  )
  if (!hasPermission(user, 'system_settings', 'read') || !canViewDiagnostics) {
    return (
      <ErrorState
        title={t('You do not have permission to view upstream errors.')}
      />
    )
  }
  return (
    <UpstreamErrorsWorkspace
      key={user?.id}
      userId={user?.id}
      readOnly={!hasPermission(user, 'system_settings', 'write')}
    />
  )
}

function UpstreamErrorsWorkspace(props: {
  userId?: number
  readOnly: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const [keyword, setKeyword] = useState('')
  const [filters, setFilters] = useState(defaultFilters)
  const [pagination, setPagination] = useState(defaultPagination)
  const [selectedKey, setSelectedKey] = useState<string>()
  const [editorVersion, setEditorVersion] = useState(0)
  const editorRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (selectedKey) editorRef.current?.focus()
  }, [selectedKey])
  const scope = ['upstream-errors', props.userId] as const
  const errorsQuery = useQuery({
    queryKey: [...scope, filters, pagination],
    queryFn: ({ signal }) =>
      listUpstreamErrors(
        filters,
        pagination.pageIndex + 1,
        pagination.pageSize,
        signal
      ),
    gcTime: 0,
    meta: { errorToast: false },
  })
  const items = errorsQuery.data?.items ?? emptyErrors
  const group = items.find((item) => item.group_key === selectedKey)
  const paginationTable = useReactTable({
    data: items,
    columns: [],
    state: { pagination },
    onPaginationChange: setPagination,
    manualPagination: true,
    rowCount: errorsQuery.data?.total ?? 0,
    getCoreRowModel: getCoreRowModel(),
  })
  const save = useMutation({
    mutationFn: (request: { key: string; rule: UpstreamErrorDisplayRule }) =>
      saveUpstreamErrorRule(request.key, request.rule),
    onSuccess: async () => {
      toast.success(t('Display rule updated'))
      await queryClient.invalidateQueries({ queryKey: scope })
      setEditorVersion((version) => version + 1)
    },
    meta: { errorToast: false },
  })

  const columns: StaticDataTableColumn<UpstreamErrorGroup>[] = [
    {
      id: 'error',
      header: t('Error type / code'),
      cellClassName: 'min-w-44 whitespace-normal',
      cell: (item) => (
        <div className='space-y-1'>
          <Button
            variant='link'
            className='h-auto max-w-full justify-start p-0 text-left font-mono [overflow-wrap:anywhere] whitespace-normal'
            aria-pressed={selectedKey === item.group_key}
            onClick={() => setSelectedKey(item.group_key)}
          >
            {item.error_code ||
              item.error_type ||
              `${t('Error')} · ${item.group_key.slice(0, 8)}`}
          </Button>
          <div className='text-muted-foreground text-xs [overflow-wrap:anywhere]'>
            {item.original_status_code || '—'} · {item.error_type || '—'}
          </div>
          {item.by_message && (
            <>
              <Badge variant='outline'>{t('Matched by message')}</Badge>
              <p className='text-muted-foreground line-clamp-2 text-xs [overflow-wrap:anywhere]'>
                {item.sample_message}
              </p>
            </>
          )}
        </div>
      ),
    },
    {
      id: 'count',
      header: t('Occurrences'),
      cellClassName: 'tabular-nums',
      cell: (item) => formatNumber(item.occurrence_count, locale),
    },
    {
      id: 'scope',
      header: t('Channels / models'),
      cellClassName: 'tabular-nums',
      cell: (item) =>
        `${formatNumber(item.channel_count, locale)} / ${formatNumber(item.model_count, locale)}`,
    },
    {
      id: 'recent',
      header: t('Last seen'),
      cellClassName: 'text-xs tabular-nums',
      cell: (item) => formatTimestampToDate(item.last_seen_time),
    },
    {
      id: 'display',
      header: t('Display mode'),
      cell: (item) => {
        if (item.rule.mode === 'sample') {
          return <Badge>{t('Approved sample')}</Badge>
        }
        if (item.rule.mode === 'custom') {
          return <Badge>{t('Custom message')}</Badge>
        }
        return <Badge variant='outline'>{t('Use original rules')}</Badge>
      },
    },
  ]

  function applyFilters(next: UpstreamErrorFilters) {
    setFilters(next)
    setPagination((current) => ({ ...current, pageIndex: 0 }))
    setSelectedKey(undefined)
  }

  return (
    <div className='grid min-w-0 gap-4 xl:grid-cols-[minmax(0,1.35fr)_minmax(0,1fr)]'>
      <SettingsCard
        title={t('Upstream error records')}
        description={t('Counts include failed upstream attempts and retries.')}
        className='min-w-0 self-start'
      >
        <div className='space-y-3'>
          <form
            className='flex flex-wrap items-center gap-2'
            role='search'
            onSubmit={(event) => {
              event.preventDefault()
              applyFilters({ ...filters, keyword: keyword.trim() })
            }}
          >
            <Input
              type='search'
              className='min-w-36 flex-1'
              aria-label={t('Search upstream errors')}
              placeholder={t('Search by error code, type, status, or message')}
              onChange={(event) => setKeyword(event.target.value)}
              value={keyword}
            />
            <NativeSelect
              value={filters.filter}
              aria-label={t('Filter by display mode')}
              onChange={(event) =>
                applyFilters({
                  ...filters,
                  filter: event.target.value as UpstreamErrorFilters['filter'],
                })
              }
            >
              <NativeSelectOption value='all'>{t('All')}</NativeSelectOption>
              <NativeSelectOption value='enabled'>
                {t('Enabled')}
              </NativeSelectOption>
              <NativeSelectOption value='inherit'>
                {t('Use original rules')}
              </NativeSelectOption>
            </NativeSelect>
            <Button type='submit' variant='outline'>
              {t('Search')}
            </Button>
          </form>
          {errorsQuery.isPending && <LoadingState />}
          {errorsQuery.isError && (
            <ErrorState
              title={t('Failed to load error records')}
              description={getServerErrorMessage(errorsQuery.error, '')}
              onRetry={() => void errorsQuery.refetch()}
            />
          )}
          {errorsQuery.isSuccess && (
            <>
              <StaticDataTable
                data={items}
                columns={columns}
                getRowKey={(item) => item.group_key}
                emptyContent={t('No error records found')}
              />
              <DataTablePagination table={paginationTable} compact />
            </>
          )}
        </div>
      </SettingsCard>
      <div
        ref={editorRef}
        tabIndex={-1}
        role='region'
        aria-label={t('Display mode')}
        className='min-w-0 outline-none'
      >
        {group ? (
          <UpstreamErrorRuleEditor
            key={`${group.group_key}:${editorVersion}`}
            group={group}
            readOnly={props.readOnly}
            onSave={(rule) => save.mutateAsync({ key: group.group_key, rule })}
            onRefresh={() => {
              void errorsQuery.refetch().then((result) => {
                if (result.isSuccess) setEditorVersion((version) => version + 1)
              })
            }}
            saving={save.isPending}
          />
        ) : (
          <SettingsCard
            title={t('User preview')}
            description={t(
              'Select an error to preview its current message and display rule.'
            )}
            className='min-w-0 self-start'
          >
            <p className='text-muted-foreground text-sm'>
              {t(
                'Enabled global rules take priority. Other errors keep their existing display behavior.'
              )}
            </p>
          </SettingsCard>
        )}
      </div>
    </div>
  )
}
