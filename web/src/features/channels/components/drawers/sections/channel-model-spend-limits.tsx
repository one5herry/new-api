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
import { useFieldArray, useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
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
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'

import type { ChannelFormValues } from '../../../lib/channel-form'
import { parseModelsString } from '../../../lib/model-mapping-validation'
import type { ChannelModelSpendUsage } from '../../../types'
import { ChannelSpendProgress } from '../../channel-spend-progress'
import { ChannelSpendFields } from './channel-spend-fields'

export function ChannelModelSpendLimits(props: {
  disabled: boolean
  usage?: ChannelModelSpendUsage[] | null
}) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  const rules = useFieldArray({
    control: form.control,
    name: 'model_spend_limits',
  })
  const models = parseModelsString(
    useWatch({ control: form.control, name: 'models' })
  )
  const limits = useWatch({ control: form.control, name: 'model_spend_limits' })

  return (
    <FieldSet
      disabled={props.disabled}
      className='rounded-lg border p-4 disabled:opacity-60'
    >
      <FieldLegend>{t('Model spending limits')}</FieldLegend>
      <FieldDescription>
        {t(
          'Uses settled gateway charges in USD. Resets are anchored to the start time. At the limit, new requests return 429; in-flight requests may exceed it.'
        )}
      </FieldDescription>
      <FieldDescription>
        {t(
          'Historical consumption is not imported. Disabling preserves usage. Changing the start time or period resets usage.'
        )}
      </FieldDescription>
      <FieldGroup>
        {rules.fields.map((rule, index) => (
          <FieldSet key={rule.id} className='rounded-md border p-3'>
            <div className='flex items-center justify-between gap-3'>
              <FormField
                control={form.control}
                name={`model_spend_limits.${index}.enabled`}
                render={({ field }) => (
                  <FormItem className='flex items-center gap-2'>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                        disabled={props.disabled}
                      />
                    </FormControl>
                    <FormLabel>{t('Enable spending limit')}</FormLabel>
                  </FormItem>
                )}
              />
              <Button
                type='button'
                variant='ghost'
                size='sm'
                disabled={props.disabled}
                onClick={() => rules.remove(index)}
                aria-label={t('Remove spending limit')}
              >
                {t('Remove')}
              </Button>
            </div>
            <FieldGroup className='grid gap-4 sm:grid-cols-2'>
              <FormField
                control={form.control}
                name={`model_spend_limits.${index}.model`}
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Model')}</FormLabel>
                    <FormControl>
                      <NativeSelect
                        {...field}
                        className='w-full'
                        disabled={props.disabled}
                      >
                        <NativeSelectOption value=''>
                          {t('Please select a model')}
                        </NativeSelectOption>
                        {field.value && !models.includes(field.value) && (
                          <NativeSelectOption value={field.value}>
                            {field.value}
                          </NativeSelectOption>
                        )}
                        {models.map((model) => (
                          <NativeSelectOption key={model} value={model}>
                            {model}
                          </NativeSelectOption>
                        ))}
                      </NativeSelect>
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <ChannelSpendFields name={`model_spend_limits.${index}`} />
            </FieldGroup>
            <ChannelSpendProgress
              model={limits?.[index]?.model}
              usage={props.usage?.find((usage) => {
                const limit = limits?.[index]
                return (
                  limit?.enabled &&
                  usage.model === limit.model &&
                  usage.start_time === limit.start_time &&
                  usage.reset_hours === limit.reset_hours &&
                  usage.limit_usd === limit.limit_usd
                )
              })}
            />
          </FieldSet>
        ))}
      </FieldGroup>
      <Button
        type='button'
        variant='outline'
        className='self-start'
        disabled={props.disabled || rules.fields.length >= 100}
        onClick={() =>
          rules.append({
            enabled: true,
            model: models[0] ?? '',
            limit_usd: 10,
            reset_hours: 24,
            start_time: Math.floor(Date.now() / 1000),
          })
        }
      >
        {t('Add model spending limit')}
      </Button>
    </FieldSet>
  )
}
