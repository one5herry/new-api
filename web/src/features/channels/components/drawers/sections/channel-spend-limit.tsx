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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  FieldDescription,
  FieldGroup,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
} from '@/components/ui/form'
import { Switch } from '@/components/ui/switch'

import type { ChannelFormValues } from '../../../lib/channel-form'
import type { ChannelSpendUsage } from '../../../types'
import { ChannelSpendProgress } from '../../channel-spend-progress'
import { ChannelSpendFields } from './channel-spend-fields'

export function ChannelSpendLimit(props: {
  disabled: boolean
  usage?: ChannelSpendUsage | null
}) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  const limit = useWatch({ control: form.control, name: 'spend_limit' })

  return (
    <FieldSet
      disabled={props.disabled}
      className='rounded-lg border p-4 disabled:opacity-60'
    >
      <FieldLegend>{t('Channel spending limit')}</FieldLegend>
      <FieldDescription>
        {t(
          'Counts settled gateway charges across all models. At the limit, the channel is disabled until the next reset. Manual and fault suspensions are preserved.'
        )}
      </FieldDescription>
      <FieldDescription>
        {t(
          'Historical consumption is not imported. Disabling preserves usage. Changing the start time or period resets usage.'
        )}
      </FieldDescription>
      <FormField
        control={form.control}
        name='spend_limit'
        render={({ field }) => (
          <FormItem className='flex items-center gap-2'>
            <FormControl>
              <Switch
                checked={field.value?.enabled ?? false}
                disabled={props.disabled}
                onCheckedChange={(enabled) => {
                  field.onChange({
                    limit_usd: 10,
                    reset_hours: 24,
                    start_time: Math.floor(Date.now() / 1000),
                    ...field.value,
                    enabled,
                  })
                }}
              />
            </FormControl>
            <FormLabel>{t('Enable channel spending limit')}</FormLabel>
          </FormItem>
        )}
      />
      {limit && (
        <FieldGroup className='grid gap-4 sm:grid-cols-2'>
          <ChannelSpendFields name='spend_limit' />
        </FieldGroup>
      )}
      <ChannelSpendProgress usage={props.usage} />
    </FieldSet>
  )
}
