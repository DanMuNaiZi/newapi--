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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import { isUpstreamErrorStatus } from './lib/upstream-error-rule-form'

export function UpstreamErrorPreview(props: {
  status?: number
  message: string
}) {
  const { t } = useTranslation()
  const status = props.status
  const message = (
    <p className='bg-muted/50 rounded-md border p-3 text-sm [overflow-wrap:anywhere] whitespace-pre-wrap'>
      {props.message || t('No message to preview.')}
    </p>
  )
  return (
    <section className='space-y-2' aria-label={t('User preview')}>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-medium'>{t('User preview')}</h3>
        {status !== undefined && isUpstreamErrorStatus(status) && (
          <Badge variant='outline'>HTTP {status}</Badge>
        )}
      </div>
      {status === undefined ? (
        message
      ) : (
        <Tabs defaultValue='text'>
          <TabsList aria-label={t('User preview')}>
            <TabsTrigger value='text'>{t('Message preview')}</TabsTrigger>
            <TabsTrigger value='api'>{t('API example (OpenAI)')}</TabsTrigger>
          </TabsList>
          <TabsContent value='text' className='min-w-0'>
            {message}
          </TabsContent>
          <TabsContent value='api' className='min-w-0'>
            <pre className='bg-muted/50 rounded-md border p-3 font-mono text-xs [overflow-wrap:anywhere] whitespace-pre-wrap'>
              {JSON.stringify(
                {
                  error: {
                    message: props.message,
                    type: 'upstream_error',
                    code: 'upstream_service_unavailable',
                  },
                },
                null,
                2
              )}
            </pre>
          </TabsContent>
        </Tabs>
      )}
    </section>
  )
}
