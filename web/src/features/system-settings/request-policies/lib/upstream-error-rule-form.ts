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
import { z } from 'zod'

export const maxUpstreamErrorMessageLength = 500

export function isUpstreamErrorStatus(value: number): boolean {
  return Number.isInteger(value) && value >= 400 && value <= 599
}

export const upstreamErrorRuleForm = z
  .object({
    mode: z.enum(['inherit', 'sample', 'custom']),
    status: z.string(),
    message: z.string(),
    approved: z.boolean(),
  })
  .superRefine((value, ctx) => {
    if (value.mode === 'inherit') return
    if (!isUpstreamErrorStatus(Number(value.status))) {
      ctx.addIssue({
        code: 'custom',
        path: ['status'],
        message: 'Enter a whole HTTP status code from 400 to 599.',
      })
    }
    if (value.mode === 'sample' && !value.approved) {
      ctx.addIssue({
        code: 'custom',
        path: ['approved'],
        message: 'Approve the fixed text before saving.',
      })
    }
    if (value.mode === 'custom') {
      const messageLength = [...value.message.trim()].length
      if (messageLength < 1 || messageLength > maxUpstreamErrorMessageLength) {
        ctx.addIssue({
          code: 'custom',
          path: ['message'],
          message: 'Enter a message between 1 and 500 characters.',
        })
      }
    }
  })

export type UpstreamErrorRuleForm = z.infer<typeof upstreamErrorRuleForm>
