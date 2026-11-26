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
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { SSRFSection } from '../ssrf-section'

const defaults = {
  'fetch_setting.enable_ssrf_protection': true,
  'fetch_setting.allow_private_ip': false,
  'fetch_setting.domain_filter_mode': false,
  'fetch_setting.ip_filter_mode': false,
  'fetch_setting.domain_filter_groups_enabled': false,
  'fetch_setting.domain_filter_groups': [],
  'fetch_setting.ip_filter_groups_enabled': false,
  'fetch_setting.ip_filter_groups': [],
  'fetch_setting.domain_list': ['blocked.example'],
  'fetch_setting.ip_list': ['8.8.8.8'],
  'fetch_setting.allowed_ports': [80, 443],
  'fetch_setting.apply_ip_filter_for_domain': true,
}

function Fixture(props: { initial?: Partial<typeof defaults> }) {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <div ref={setActions} />
      <SSRFSection defaultValues={{ ...defaults, ...props.initial }} />
    </SettingsPageProvider>
  )
}

function renderSection(initial?: Partial<typeof defaults>) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <Fixture initial={initial} />
    </QueryClientProvider>
  )
  return client
}

afterEach(() => vi.restoreAllMocks())

describe('SSRF group filtering', () => {
  it('selects multiple domain groups including auto, independently of IP groups, and saves them', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: ['default', 'restricted'] },
    })
    const save = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const client = renderSection()
    const user = userEvent.setup()
    expect(
      screen.queryByRole('combobox', { name: 'Domain Filter Token Groups' })
    ).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('switch', { name: 'Domain Fine-grained Filtering' })
    )
    expect(
      screen.getByRole('switch', { name: 'IP Fine-grained Filtering' })
    ).not.toBeChecked()
    expect(
      screen.queryByRole('combobox', { name: 'IP Filter Token Groups' })
    ).not.toBeInTheDocument()
    const groups = await screen.findByRole('combobox', {
      name: 'Domain Filter Token Groups',
    })
    await waitFor(() => expect(groups).toBeEnabled())
    await user.click(groups)
    await user.click(await screen.findByRole('option', { name: 'restricted' }))
    await user.type(groups, 'auto')
    await user.click(await screen.findByRole('option', { name: 'auto' }))
    await user.tab()
    await user.click(screen.getByRole('button', { name: 'Save SSRF settings' }))
    await waitFor(() =>
      expect(save).toHaveBeenCalledWith('/api/option/', {
        key: 'fetch_setting.domain_filter_groups',
        value: '["restricted","auto"]',
      })
    )
    expect(save).toHaveBeenCalledWith('/api/option/', {
      key: 'fetch_setting.domain_filter_groups_enabled',
      value: true,
    })
    expect(save).toHaveBeenCalledTimes(2)
    client.clear()
  })

  it('preserves IP selections when its fine-grained mode is toggled off and on', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const client = renderSection()
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('switch', { name: 'IP Fine-grained Filtering' })
    )
    const groups = await screen.findByRole('combobox', {
      name: 'IP Filter Token Groups',
    })
    await waitFor(() => expect(groups).toBeEnabled())
    await user.click(groups)
    await user.click(await screen.findByRole('option', { name: 'auto' }))
    await user.tab()
    await user.click(
      screen.getByRole('switch', { name: 'IP Fine-grained Filtering' })
    )
    expect(
      screen.queryByRole('combobox', { name: 'IP Filter Token Groups' })
    ).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('switch', { name: 'IP Fine-grained Filtering' })
    )
    expect(screen.getByText('auto')).toBeVisible()
    client.clear()
  })

  it('disables group selection on loading failure and retries without discarding the enabled mode', async () => {
    const load = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ data: { success: true, data: ['restricted'] } })
    const client = renderSection({
      'fetch_setting.domain_filter_groups_enabled': true,
    })
    const user = userEvent.setup()
    const groups = screen.getByRole('combobox', {
      name: 'Domain Filter Token Groups',
    })
    expect(groups).toBeDisabled()
    expect(await screen.findByText('Failed to load groups')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(groups).toBeEnabled())
    expect(load).toHaveBeenCalledTimes(2)
    expect(
      screen.getByRole('switch', { name: 'Domain Fine-grained Filtering' })
    ).toBeChecked()
    client.clear()
  })
})
