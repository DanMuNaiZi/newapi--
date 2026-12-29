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
import type { TFunction } from 'i18next'
import { z } from 'zod'

import { parseHttpStatusCodeRules } from '@/lib/http-status-code-rules'

import { defaultRequestPolicySettings } from './defaults'

export const minProtectionTtlSeconds = 60
export const maxProtectionTtlSeconds = 2592000
const maxProtectedChannelIds = 1000

function parseProtectedChannelIds(value: string): number[] {
  if (!value.trim()) return []
  return value
    .split(/[,，]/)
    .map((id) => (/^\d+$/.test(id.trim()) ? Number(id) : Number.NaN))
}

function formatProtectedChannelIds(json: string): string {
  try {
    const ids: unknown = JSON.parse(json)
    return Array.isArray(ids) ? ids.join(', ') : ''
  } catch {
    return ''
  }
}

export function createRoutingPolicySchema(t: TFunction) {
  const invalidProtectedChannelIds = t(
    'Enter up to 1000 unique positive whole-number channel IDs, separated by commas.'
  )
  const invalidProtectionTtl = t(
    'Enter a whole number from 60 to 2592000 seconds.'
  )
  return z.object({
    RetryTimes: z.number().int().min(0).max(99),
    AutomaticRetryStatusCodes: z
      .string()
      .refine(
        (value) => parseHttpStatusCodeRules(value).ok,
        t('Invalid status code rules')
      ),
    channel_affinity_setting: z.object({
      enabled: z.boolean(),
      session_mode: z.enum(['', 'off', 'prefer', 'strict']),
      switch_on_success: z.boolean(),
      keep_on_channel_disabled: z.boolean(),
      max_entries: z.number().int().min(0),
      default_ttl_seconds: z.number().int().min(0),
      protected_channel_ids: z.string().refine((value) => {
        const ids = parseProtectedChannelIds(value)
        return (
          ids.length <= maxProtectedChannelIds &&
          ids.every((id) => Number.isSafeInteger(id) && id > 0) &&
          new Set(ids).size === ids.length
        )
      }, invalidProtectedChannelIds),
      protection_ttl_seconds: z
        .number()
        .int(invalidProtectionTtl)
        .min(minProtectionTtlSeconds, invalidProtectionTtl)
        .max(maxProtectionTtlSeconds, invalidProtectionTtl),
      rules: z.string().superRefine((value, context) => {
        try {
          const rules: unknown = JSON.parse(value)
          if (!Array.isArray(rules)) {
            context.addIssue({
              code: 'custom',
              message: t('Rules JSON must be an array'),
            })
          }
        } catch {
          context.addIssue({
            code: 'custom',
            message: t('Invalid rules JSON format'),
          })
        }
      }),
    }),
  })
}

export type RoutingPolicyFormValues = z.infer<
  ReturnType<typeof createRoutingPolicySchema>
>

export function routingPolicyFormValues(
  options: Record<string, string>
): RoutingPolicyFormValues {
  return {
    RetryTimes: Number(options.RetryTimes),
    AutomaticRetryStatusCodes: options.AutomaticRetryStatusCodes,
    channel_affinity_setting: {
      enabled: options['channel_affinity_setting.enabled'] === 'true',
      session_mode: (options['channel_affinity_setting.session_mode'] ||
        '') as RoutingPolicyFormValues['channel_affinity_setting']['session_mode'],
      switch_on_success:
        options['channel_affinity_setting.switch_on_success'] === 'true',
      keep_on_channel_disabled:
        options['channel_affinity_setting.keep_on_channel_disabled'] === 'true',
      max_entries: Number(options['channel_affinity_setting.max_entries']),
      default_ttl_seconds: Number(
        options['channel_affinity_setting.default_ttl_seconds']
      ),
      protected_channel_ids: formatProtectedChannelIds(
        options['channel_affinity_setting.protected_channel_ids'] ??
          defaultRequestPolicySettings[
            'channel_affinity_setting.protected_channel_ids'
          ]
      ),
      protection_ttl_seconds: Number(
        options['channel_affinity_setting.protection_ttl_seconds'] ??
          defaultRequestPolicySettings[
            'channel_affinity_setting.protection_ttl_seconds'
          ]
      ),
      rules: options['channel_affinity_setting.rules'] || '[]',
    },
  }
}

export function routingPolicyOptions(
  values: RoutingPolicyFormValues
): Record<string, string> {
  const { protected_channel_ids: protectedChannelIds, ...affinity } =
    values.channel_affinity_setting
  return {
    RetryTimes: String(values.RetryTimes),
    AutomaticRetryStatusCodes: values.AutomaticRetryStatusCodes,
    ...Object.fromEntries(
      Object.entries(affinity).map(([key, value]) => [
        `channel_affinity_setting.${key}`,
        String(value),
      ])
    ),
    'channel_affinity_setting.protected_channel_ids': JSON.stringify(
      parseProtectedChannelIds(protectedChannelIds)
    ),
  }
}
