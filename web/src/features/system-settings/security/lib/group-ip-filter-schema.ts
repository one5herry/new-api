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
import * as z from 'zod'

const ipEntrySchema = z.union([z.ipv4(), z.ipv6(), z.cidrv4(), z.cidrv6()])

export const defaultGroupIPPolicy = {
  enabled: false,
  mode: 'whitelist' as const,
  groups: [] as string[],
  ip_list: [] as string[],
}

export function splitIPEntries(value: string): string[] {
  return value
    .split('\n')
    .map((entry) => entry.trim())
    .filter(Boolean)
}

const groupIPPolicyFields = z.object({
  enabled: z.boolean(),
  mode: z.enum(['whitelist', 'blacklist']),
  groups: z.array(
    z
      .string()
      .min(1)
      .refine((group) => group.trim() === group)
  ),
  ip_list: z.array(ipEntrySchema),
})

export const groupIPPolicySchema = groupIPPolicyFields.refine(
  (value) => !value.enabled || value.groups.length > 0,
  { path: ['groups'] }
)
export type GroupIPPolicy = z.infer<typeof groupIPPolicySchema>

export const groupIPFormSchema = z
  .object({
    enabled: z.boolean(),
    mode: z.enum(['whitelist', 'blacklist']),
    groups: z.array(z.string().min(1)),
    ip_list: z
      .string()
      .refine(
        (value) =>
          splitIPEntries(value).every(
            (entry) => ipEntrySchema.safeParse(entry).success
          ),
        'Inbound IP filters must contain valid IP addresses or CIDR ranges'
      ),
  })
  .refine((value) => !value.enabled || value.groups.length > 0, {
    path: ['groups'],
    message:
      'Select at least one token group before enabling inbound IP filtering',
  })

export type GroupIPFormValues = z.infer<typeof groupIPFormSchema>
