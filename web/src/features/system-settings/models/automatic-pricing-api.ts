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

export type AutomaticPricingConfig = {
  enabled: boolean
  scan_seconds: number
  snapshot_seconds: number
  wait_milliseconds: number
  sources: string[]
  providers: Record<string, string>
  aliases: Record<string, string>
}

export type AutomaticPricingRecord = {
  model_name: string
  status: string
  reason: string
  source: string
  provider: string
  source_id: string
  source_version: string
  expression: string
  candidates: string
  fetched_at: number
  applied_at: number
  checked_at: number
  price_version: string
  policy_version?: string
}

export type AutomaticPricingStatus = {
  config: AutomaticPricingConfig
  records: AutomaticPricingRecord[]
  sources: {
    source: string
    version: string
    fetched_at: number
    retry_at: number
    error?: string
  }[]
  total: number
  offset: number
}

export async function getAutomaticPricing(offset = 0) {
  const response = await api.get<{
    success: boolean
    message?: string
    data: AutomaticPricingStatus
  }>('/api/option/automatic_pricing', { params: { offset } })
  return requireServerSuccess(response.data).data
}

export async function saveAutomaticPricing(config: AutomaticPricingConfig) {
  const response = await api.patch<{ success: boolean; message?: string }>(
    '/api/option/automatic_pricing',
    config
  )
  return requireServerSuccess(response.data)
}
