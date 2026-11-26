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
import { useQuery } from '@tanstack/react-query'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { MultiSelect } from '@/components/multi-select'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { getGroups } from '@/features/users/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  SettingsForm,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'
import {
  defaultGroupIPPolicy,
  groupIPFormSchema,
  groupIPPolicySchema,
  splitIPEntries,
  type GroupIPFormValues,
  type GroupIPPolicy,
} from './lib/group-ip-filter-schema'

export function GroupIPFilterSection(props: { value: string }) {
  const { t } = useTranslation()
  const update = useUpdateOption()
  const groups = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
  })
  let policy: GroupIPPolicy | undefined
  try {
    const parsed = groupIPPolicySchema.safeParse(JSON.parse(props.value))
    policy = parsed.success ? parsed.data : undefined
  } catch {
    policy = undefined
  }
  const values = policy ?? defaultGroupIPPolicy
  const form = useForm<GroupIPFormValues>({
    resolver: zodResolver(groupIPFormSchema),
    values: { ...values, ip_list: values.ip_list.join('\n') },
  })
  const enabled = form.watch('enabled')
  const mode = form.watch('mode')
  const options = [
    ...new Set([...(groups.data?.data ?? []), ...values.groups, 'auto']),
  ].map((group) => ({ value: group, label: group }))
  const onSubmit = async (data: GroupIPFormValues) => {
    try {
      await update.mutateAsync({
        key: 'group_ip_filter.policy',
        value: JSON.stringify({
          ...data,
          ip_list: splitIPEntries(data.ip_list),
        }),
      })
      form.reset(data)
    } catch (error) {
      handleServerError(error)
    }
  }

  return (
    <SettingsSection title={t('Inbound IP Filtering')}>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Restrict client IP addresses for selected token groups. These rules apply to API calls and token read-only endpoints, together with each token’s own IP allowlist.'
        )}
      </p>
      {!policy && (
        <ErrorState
          description={t('Invalid inbound IP filter configuration')}
        />
      )}
      {groups.isError && (
        <ErrorState
          description={t('Failed to load groups')}
          onRetry={() => void groups.refetch()}
        />
      )}
      <Form {...form}>
        <SettingsForm onSubmit={form.handleSubmit(onSubmit)}>
          <SettingsPageFormActions
            onSave={form.handleSubmit(onSubmit)}
            isSaving={update.isPending}
            isSaveDisabled={!!policy && !form.formState.isDirty}
          />
          <FormField
            control={form.control}
            name='enabled'
            render={({ field }) => (
              <SettingsSwitchItem>
                <SettingsSwitchContent>
                  <FormLabel>{t('Enable inbound IP filtering')}</FormLabel>
                  <FormDescription>
                    {t(
                      'Requests rejected by this policy return HTTP 403 before reaching upstream providers.'
                    )}
                  </FormDescription>
                </SettingsSwitchContent>
                <FormControl>
                  <Switch
                    checked={field.value}
                    onCheckedChange={field.onChange}
                    disabled={update.isPending}
                  />
                </FormControl>
              </SettingsSwitchItem>
            )}
          />
          <FormField
            control={form.control}
            name='groups'
            render={({ field }) => (
              <FormItem data-settings-form-span='full'>
                <FormLabel>{t('Restricted token groups')}</FormLabel>
                <FormControl>
                  <MultiSelect
                    aria-label={t('Restricted token groups')}
                    options={options}
                    selected={field.value}
                    onChange={field.onChange}
                    placeholder={t('Select groups')}
                    disabled={
                      groups.isPending || groups.isError || update.isPending
                    }
                  />
                </FormControl>
                <FormDescription>
                  {t(
                    'Tokens without a group use the user group. Auto tokens match the auto group, regardless of the group selected for routing.'
                  )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='mode'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('IP Filter Mode')}</FormLabel>
                <FormControl>
                  <NativeSelect
                    {...field}
                    disabled={!enabled || update.isPending}
                  >
                    <NativeSelectOption value='whitelist'>
                      {t('Whitelist (Only allow listed IPs)')}
                    </NativeSelectOption>
                    <NativeSelectOption value='blacklist'>
                      {t('Blacklist (Block listed IPs)')}
                    </NativeSelectOption>
                  </NativeSelect>
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
          <FormField
            control={form.control}
            name='ip_list'
            render={({ field }) => (
              <FormItem data-settings-form-span='full'>
                <FormLabel>
                  {t('Client IP addresses and CIDR ranges')}
                </FormLabel>
                <FormControl>
                  <Textarea
                    {...field}
                    rows={6}
                    disabled={!enabled || update.isPending}
                  />
                </FormControl>
                <FormDescription>
                  {t('One IPv4, IPv6, or CIDR range per line.')}
                </FormDescription>
                <FormDescription>
                  {mode === 'whitelist'
                    ? t(
                        'An empty whitelist blocks all requests in the selected groups.'
                      )
                    : t(
                        'An empty blacklist allows all IP addresses in the selected groups.'
                      )}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
          <p
            className='text-muted-foreground text-sm'
            data-settings-form-span='full'
          >
            {t(
              'Behind a reverse proxy, configure TRUSTED_PROXIES so the server can determine the real client IP securely.'
            )}
          </p>
        </SettingsForm>
      </Form>
    </SettingsSection>
  )
}
