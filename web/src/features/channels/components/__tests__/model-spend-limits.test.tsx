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
import { zodResolver } from '@hookform/resolvers/zod'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm } from 'react-hook-form'
import { expect, test, vi } from 'vitest'

import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'

import {
  getChannelConfigurationSection,
  getChannelConfigurationState,
} from '../../lib/channel-configuration'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformFormDataToUpdatePayload,
  transformChannelToFormDefaults,
  type ChannelFormValues,
} from '../../lib/channel-form'
import { channelSchema } from '../../types'
import { ChannelModelSpendLimits } from '../drawers/sections/channel-model-spend-limits'

const initialRule = {
  enabled: true,
  model: 'gpt-4',
  limit_usd: 10,
  reset_hours: 2,
  start_time: 1700000123,
}

function SpendLimitForm(props: {
  disabled?: boolean
  rules?: ChannelFormValues['model_spend_limits']
  onSubmit?: (values: ChannelFormValues) => void
}) {
  const form = useForm<ChannelFormValues>({
    resolver: zodResolver(channelFormSchema),
    defaultValues: {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      name: 'test',
      type: 1,
      key: 'key',
      models: 'gpt-4,gpt-5',
      model_spend_limits: props.rules ?? [],
    },
  })
  return (
    <Form {...form}>
      <form onSubmit={form.handleSubmit((values) => props.onSubmit?.(values))}>
        <ChannelModelSpendLimits disabled={props.disabled ?? false} />
        <Button type='submit'>Save</Button>
      </form>
    </Form>
  )
}

test('adds a rule, selects a model, edits its limits and saves it in channel settings', async () => {
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  render(<SpendLimitForm onSubmit={onSubmit} />)
  expect(
    screen.queryByRole('combobox', { name: 'Model' })
  ).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Add model spending limit' })
  )
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Model' }),
    'gpt-5'
  )
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Spending limit (USD)' }),
    { target: { value: '0.25' } }
  )
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Reset period (hours)' }),
    { target: { value: '6' } }
  )
  expect(
    screen.getByRole('button', { name: 'Effective start time' })
  ).toBeInTheDocument()
  await user.click(
    screen.getByRole('switch', { name: 'Enable spending limit' })
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
  const formValues = onSubmit.mock.calls[0][0] as ChannelFormValues
  const payload = transformFormDataToUpdatePayload(formValues, 1)
  expect(JSON.parse(payload.setting ?? '{}').model_spend_limits).toEqual([
    {
      ...formValues.model_spend_limits?.[0],
      enabled: false,
      model: 'gpt-5',
      limit_usd: 0.25,
      reset_hours: 6,
    },
  ])
})

test('rejects zero amounts and fractional reset hours before saving', async () => {
  const onSubmit = vi.fn()
  render(<SpendLimitForm rules={[initialRule]} onSubmit={onSubmit} />)
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Spending limit (USD)' }),
    { target: { value: '0' } }
  )
  fireEvent.change(
    screen.getByRole('spinbutton', { name: 'Reset period (hours)' }),
    { target: { value: '1.5' } }
  )
  const element = screen.getByRole('button', { name: 'Save' }).closest('form')
  expect(element).not.toBeNull()
  if (element) fireEvent.submit(element)
  await waitFor(() =>
    expect(
      screen.getByRole('spinbutton', { name: 'Spending limit (USD)' })
    ).toHaveAttribute('aria-invalid', 'true')
  )
  expect(
    screen.getByRole('spinbutton', { name: 'Reset period (hours)' })
  ).toHaveAttribute('aria-invalid', 'true')
  expect(onSubmit).not.toHaveBeenCalled()
})

test('removing the last rule clears the saved limits', async () => {
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  render(<SpendLimitForm rules={[initialRule]} onSubmit={onSubmit} />)
  await user.click(
    screen.getByRole('button', { name: 'Remove spending limit' })
  )
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
  expect(onSubmit.mock.calls[0][0].model_spend_limits).toEqual([])
  expect(
    JSON.parse(
      transformFormDataToUpdatePayload(onSubmit.mock.calls[0][0], 1).setting ??
        '{}'
    )
  ).not.toHaveProperty('model_spend_limits')
})

test('locked channel settings disable the rule controls', () => {
  render(<SpendLimitForm disabled rules={[initialRule]} />)
  expect(
    screen.getByRole('button', { name: 'Add model spending limit' })
  ).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Remove spending limit' })
  ).toBeDisabled()
  expect(screen.getByRole('combobox', { name: 'Model' })).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Effective start time' })
  ).toBeDisabled()
})

test('restores saved rules, rejects duplicate models and directs errors to Other Settings', () => {
  const channel = channelSchema.parse({
    status: 1,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    id: 1,
    name: 'test',
    type: 1,
    key: 'key',
    models: 'gpt-4',
    setting: JSON.stringify({ model_spend_limits: [initialRule] }),
  })
  const defaults = transformChannelToFormDefaults(channel)
  expect(defaults.model_spend_limits).toEqual([initialRule])
  expect(
    channelFormSchema.safeParse({
      ...defaults,
      model_spend_limits: [initialRule, initialRule],
    }).success
  ).toBe(false)
  expect(getChannelConfigurationSection('model_spend_limits')).toBe('other')
  expect(getChannelConfigurationState(defaults, {}, true).sections.other).toBe(
    'configured'
  )
})
