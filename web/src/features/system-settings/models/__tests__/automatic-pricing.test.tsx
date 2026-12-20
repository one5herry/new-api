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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { AutomaticPricing } from '../automatic-pricing'
import type { AutomaticPricingStatus } from '../automatic-pricing-api'

let client: QueryClient | undefined
afterEach(() => {
  client?.clear()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

function automaticPricingFixture(): AutomaticPricingStatus {
  return {
    config: {
      enabled: false,
      scan_seconds: 60,
      snapshot_seconds: 3600,
      wait_milliseconds: 1500,
      sources: ['basellm', 'models.dev'],
      providers: { exact: 'native' },
      aliases: { customer: 'exact' },
    },
    records: [
      {
        model_name: 'exact',
        status: 'ambiguous',
        reason: 'Select provider',
        source: '',
        provider: '',
        source_id: '',
        source_version: '',
        expression: '',
        candidates: '[]',
        fetched_at: 0,
        applied_at: 0,
        checked_at: 1,
        price_version: '',
      },
    ],
    sources: [
      {
        source: 'models.dev',
        version: '',
        fetched_at: 0,
        retry_at: 1,
        error: 'HTTP 403',
      },
    ],
    total: 1,
    offset: 0,
  }
}

function renderAutomaticPricing() {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const actions = document.createElement('div')
  document.body.append(actions)
  return render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <AutomaticPricing />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

it('enables once, preserves explicit mappings and saves the selected priority', async () => {
  const data = automaticPricingFixture()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue({ data: { success: true, data } })
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, config) => {
      data.config = config as typeof data.config
      return { data: { success: true } }
    })
  renderAutomaticPricing()
  const user = userEvent.setup()
  const enabled = await screen.findByRole('switch', {
    name: 'Enable automatic pricing',
  })
  expect(enabled).not.toBeChecked()
  await user.click(enabled)
  await user.click(
    screen.getByRole('button', { name: 'Reverse source priority' })
  )
  await user.click(screen.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(patch).toHaveBeenCalledWith(
      '/api/option/automatic_pricing',
      expect.objectContaining({
        enabled: true,
        sources: ['models.dev', 'basellm'],
        providers: { exact: 'native' },
        aliases: { customer: 'exact' },
      })
    )
  )
  expect(get).toHaveBeenCalledWith('/api/option/automatic_pricing', {
    params: { offset: 0 },
  })
  expect(screen.getByText('Provider selection required')).toBeInTheDocument()
  expect(screen.getByText('HTTP 403')).toBeInTheDocument()
})

it('opens the shared manual pricing panel and keeps failed policy edits available', async () => {
  const data = automaticPricingFixture()
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (String(url).startsWith('/api/option/model_pricing')) {
      return {
        data: {
          success: true,
          data: {
            entries: [
              {
                model_name: 'exact',
                version: 'v1',
                configured: { ModelPrice: 0 },
                effective: { ModelPrice: 0 },
              },
            ],
            options: {},
            empty_version: 'empty',
          },
        },
      }
    }
    return { data: { success: true, data } }
  })
  vi.spyOn(api, 'patch').mockResolvedValue({
    data: { success: false, message: 'Server policy rejected' },
  })
  renderAutomaticPricing()
  const user = userEvent.setup()
  await user.click(await screen.findByRole('button', { name: 'exact' }))
  expect(screen.getByText('Price candidates')).toBeInTheDocument()
  await user.click(
    screen.getByRole('switch', { name: 'Enable automatic pricing' })
  )
  await user.click(screen.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Save Settings' })
    ).not.toBeDisabled()
  )
  expect(
    screen.getByRole('switch', { name: 'Enable automatic pricing' })
  ).toBeChecked()
})
