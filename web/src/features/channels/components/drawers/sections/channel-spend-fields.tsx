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
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

import type { ChannelFormValues } from '../../../lib/channel-form'

export function ChannelSpendFields(props: {
  name: 'spend_limit' | `model_spend_limits.${number}`
}) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  return (
    <>
      <FormField
        control={form.control}
        name={`${props.name}.limit_usd`}
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Spending limit (USD)')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                type='number'
                min='0'
                step='any'
                onChange={(event) => field.onChange(Number(event.target.value))}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name={`${props.name}.reset_hours`}
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Reset period (hours)')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                type='number'
                min='1'
                max='87600'
                step='1'
                onChange={(event) => field.onChange(Number(event.target.value))}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name={`${props.name}.start_time`}
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Effective start time')}</FormLabel>
            <FormControl>
              <DateTimePicker
                value={field.value ? new Date(field.value * 1000) : undefined}
                onChange={(date) =>
                  field.onChange(date ? Math.floor(date.getTime() / 1000) : 0)
                }
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />
    </>
  )
}
