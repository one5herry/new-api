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
import i18next from 'i18next'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { GroupIPFilterSection } from '../group-ip-filter-section'
import {
  defaultGroupIPPolicy,
  type GroupIPPolicy,
} from '../lib/group-ip-filter-schema'
import { getSecuritySectionNavItems } from '../section-registry'

function Fixture(props: { value: string }) {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <div ref={setActions} />
      <GroupIPFilterSection value={props.value} />
    </SettingsPageProvider>
  )
}

const clients: QueryClient[] = []
function renderSection(policy: Partial<GroupIPPolicy> = {}, raw?: string) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <Fixture
        value={raw ?? JSON.stringify({ ...defaultGroupIPPolicy, ...policy })}
      />
    </QueryClientProvider>
  )
}

afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.restoreAllMocks()
})

describe('inbound IP group policy', () => {
  it('provides a security menu and saves groups, mode and addresses in one update', async () => {
    expect(getSecuritySectionNavItems(i18next.t)).toContainEqual({
      title: 'Inbound IP Filtering',
      url: '/system-settings/security/inbound-ip',
    })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: ['default', 'restricted'] },
    })
    const save = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderSection()
    const user = userEvent.setup()
    const addresses = screen.getByRole('textbox', {
      name: 'Client IP addresses and CIDR ranges',
    })
    expect(addresses).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    await user.click(
      screen.getByRole('switch', { name: 'Enable inbound IP filtering' })
    )
    const groups = screen.getByRole('combobox', {
      name: 'Restricted token groups',
    })
    await waitFor(() => expect(groups).toBeEnabled())
    await user.click(groups)
    await user.click(await screen.findByRole('option', { name: 'restricted' }))
    await user.type(groups, 'auto')
    await user.click(await screen.findByRole('option', { name: 'auto' }))
    await user.tab()
    await user.selectOptions(
      screen.getByRole('combobox', { name: 'IP Filter Mode' }),
      'blacklist'
    )
    await user.type(addresses, '192.0.2.0/24\n2001:db8::1')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save).toHaveBeenCalledWith('/api/option/', {
      key: 'group_ip_filter.policy',
      value: JSON.stringify({
        enabled: true,
        mode: 'blacklist',
        groups: ['restricted', 'auto'],
        ip_list: ['192.0.2.0/24', '2001:db8::1'],
      }),
    })
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Save Changes' })
      ).toBeDisabled()
    )
  })

  it('rejects enabling without groups and rejects invalid IP entries', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: ['default'] },
    })
    const save = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderSection()
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('switch', { name: 'Enable inbound IP filtering' })
    )
    const addresses = screen.getByRole('textbox', {
      name: 'Client IP addresses and CIDR ranges',
    })
    await user.type(addresses, 'example.com\n192.0.2.1/99')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    expect(
      await screen.findByText(
        'Select at least one token group before enabling inbound IP filtering'
      )
    ).toBeVisible()
    expect(
      await screen.findByText(
        'Inbound IP filters must contain valid IP addresses or CIDR ranges'
      )
    ).toBeVisible()
    expect(save).not.toHaveBeenCalled()
  })

  it('explains empty lists and preserves edits after a failed save', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: ['default'] },
    })
    let rejectSave!: (reason: Error) => void
    vi.spyOn(api, 'put').mockImplementation(
      () =>
        new Promise((_resolve, reject) => {
          rejectSave = reject
        })
    )
    renderSection({ enabled: true, groups: ['default'] })
    const user = userEvent.setup()
    expect(
      screen.getByText(
        'An empty whitelist blocks all requests in the selected groups.'
      )
    ).toBeVisible()
    await user.selectOptions(
      screen.getByRole('combobox', { name: 'IP Filter Mode' }),
      'blacklist'
    )
    expect(
      screen.getByText(
        'An empty blacklist allows all IP addresses in the selected groups.'
      )
    ).toBeVisible()
    const addresses = screen.getByRole('textbox', {
      name: 'Client IP addresses and CIDR ranges',
    })
    await user.type(addresses, '2001:db8::/32')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Saving...' })).toBeDisabled()
    )
    expect(addresses).toBeDisabled()
    rejectSave(new Error('offline'))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    )
    expect(addresses).toHaveValue('2001:db8::/32')
    expect(
      screen.getByRole('combobox', { name: 'IP Filter Mode' })
    ).toHaveValue('blacklist')
  })

  it('retries group loading and retains selected groups missing from the current list', async () => {
    const load = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ data: { success: true, data: ['default'] } })
    renderSection({ enabled: true, groups: ['legacy-group'] })
    const user = userEvent.setup()
    const groups = screen.getByRole('combobox', {
      name: 'Restricted token groups',
    })
    expect(groups).toBeDisabled()
    expect(await screen.findByText('Failed to load groups')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(groups).toBeEnabled())
    expect(load).toHaveBeenCalledTimes(2)
    expect(screen.getByText('legacy-group')).toBeVisible()
    expect(
      screen.getByRole('switch', { name: 'Enable inbound IP filtering' })
    ).toBeChecked()
  })

  it('allows repairing malformed stored configuration with a disabled policy', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    const save = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderSection({}, 'invalid')
    expect(
      screen.getByText('Invalid inbound IP filter configuration')
    ).toBeVisible()
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(save).toHaveBeenCalledWith('/api/option/', {
        key: 'group_ip_filter.policy',
        value: JSON.stringify(defaultGroupIPPolicy),
      })
    )
  })
})
