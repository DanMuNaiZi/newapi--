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
export type ResponseModelObservation = {
  requested_model: string
  upstream_model: string
  returned_model: string
}

/**
 * Decide whether an upstream response model deserves a mismatch warning.
 *
 * Mirrors relay/common/response_model.go: ignoring case, the returned name is
 * compatible when it starts with the requested or upstream model (variants)
 * or ends with it (provider paths such as "deepseek/deepseek-v4.1-flash").
 * Dated snapshots are deliberately treated as mismatches so a concrete
 * revision such as "gpt-4o-2024-08-06" is visible to operators. Nothing is
 * stored; every row is judged with the current rule.
 */
export function isResponseModelMismatch(
  observation: ResponseModelObservation | undefined
): boolean {
  if (!observation) return false
  const returned = (observation.returned_model ?? '').trim().toLowerCase()
  if (returned === '') return false
  for (const candidate of [
    observation.requested_model,
    observation.upstream_model,
  ]) {
    const expected = (candidate ?? '').trim().toLowerCase()
    if (expected === '') continue
    if (returned === expected || returned.endsWith(expected)) {
      return false
    }
    if (
      returned.startsWith(expected) &&
      !isDatedModelSnapshotSuffix(returned.slice(expected.length))
    ) {
      return false
    }
  }
  return true
}

function isDatedModelSnapshotSuffix(suffix: string): boolean {
  if (suffix.length !== 11 || suffix[0] !== '-') return false
  for (const [index, char] of [...suffix].entries()) {
    if (index === 0 || index === 5 || index === 8) {
      if (char !== '-') return false
      continue
    }
    if (char < '0' || char > '9') return false
  }
  return true
}
