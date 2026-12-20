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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { invalidateModelPricing } from '@/features/model-pricing/api'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import { SettingsSwitchField } from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import {
  getAutomaticPricing,
  saveAutomaticPricing,
  type AutomaticPricingConfig,
} from './automatic-pricing-api'

const ModelPricingPanel = lazy(async () => {
  const module = await import('@/features/model-pricing/model-pricing-panel')
  return { default: module.ModelPricingPanel }
})

export function AutomaticPricing() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const [offset, setOffset] = useState(0)
  const [selectedName, setSelectedName] = useState<string | null>(null)
  const [draft, setDraft] = useState<AutomaticPricingConfig | null>(null)
  const [providers, setProviders] = useState<string | null>(null)
  const [aliases, setAliases] = useState<string | null>(null)
  const query = useQuery({
    queryKey: ['automatic-pricing', offset],
    queryFn: () => getAutomaticPricing(offset),
    refetchInterval: 15000,
  })
  const save = useMutation({
    mutationFn: saveAutomaticPricing,
    onSuccess: async () => {
      setDraft(null)
      setProviders(null)
      setAliases(null)
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ['automatic-pricing'] }),
        invalidateModelPricing(queryClient),
      ])
    },
    onError: (error) => handleServerError(error),
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  const config = draft ?? query.data.config
  const selected = query.data.records.find(
    (row) => row.model_name === selectedName
  )
  const statusLabels: Record<string, string> = {
    pending: t('Preparing price'),
    applied: t('Automatically priced'),
    preserved: t('Existing price preserved'),
    unmatched: t('No exact price match'),
    source_failed: t('Price source unavailable'),
    ambiguous: t('Provider selection required'),
    incompatible: t('Incompatible pricing expression'),
  }

  const persist = () => {
    try {
      const next = {
        ...config,
        providers: JSON.parse(providers ?? JSON.stringify(config.providers)),
        aliases: JSON.parse(aliases ?? JSON.stringify(config.aliases)),
      } as AutomaticPricingConfig
      save.mutate(next)
    } catch (error) {
      handleServerError(error, t('Invalid JSON'))
    }
  }

  return (
    <SettingsSection title={t('Automatic model pricing')}>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Enable once to fill missing global base prices for all current and future exact models. Existing prices, including manual zero prices, remain protected. Source reference prices are USD at 1×; existing group rates and recharge rules still apply.'
        )}
      </p>
      <p className='text-muted-foreground text-sm'>
        {t(
          'SQL changes are discovered on the next scan. Channel and ability routing data must already be consistent. Unpriced requests wait briefly, then fail safely while background processing continues. Applied prices do not track later source changes.'
        )}
      </p>
      <SettingsSwitchField
        controlId='automatic-pricing-enabled'
        checked={config.enabled}
        onCheckedChange={(enabled) => setDraft({ ...config, enabled })}
        label={t('Enable automatic pricing')}
      />
      <div className='grid gap-4 md:grid-cols-2'>
        <div className='space-y-2'>
          <Label htmlFor='automatic-scan'>
            {t('Price scan interval (seconds)')}
          </Label>
          <Input
            id='automatic-scan'
            type='number'
            min={15}
            max={86400}
            value={config.scan_seconds}
            onChange={(event) =>
              setDraft({ ...config, scan_seconds: Number(event.target.value) })
            }
          />
        </div>
        <div className='space-y-2'>
          <Label htmlFor='automatic-ttl'>
            {t('Source snapshot TTL (seconds)')}
          </Label>
          <Input
            id='automatic-ttl'
            type='number'
            min={60}
            max={86400}
            value={config.snapshot_seconds}
            onChange={(event) =>
              setDraft({
                ...config,
                snapshot_seconds: Number(event.target.value),
              })
            }
          />
        </div>
      </div>
      <div className='flex flex-wrap items-center gap-3'>
        <span>
          {t('Source priority')}: {config.sources.join(' → ')}
        </span>
        <Button
          variant='outline'
          onClick={() =>
            setDraft({ ...config, sources: [...config.sources].reverse() })
          }
        >
          {t('Reverse source priority')}
        </Button>
      </div>
      <div className='space-y-2'>
        <Label htmlFor='automatic-providers'>
          {t('Explicit providers by exact model ID')}
        </Label>
        <JsonCodeEditor
          id='automatic-providers'
          ariaLabel={t('Explicit providers by exact model ID')}
          value={providers ?? JSON.stringify(config.providers, null, 2)}
          onChange={setProviders}
          heightClassName='h-32 min-h-32 max-h-32'
        />
      </div>
      <div className='space-y-2'>
        <Label htmlFor='automatic-aliases'>
          {t('Explicit model ID aliases')}
        </Label>
        <JsonCodeEditor
          id='automatic-aliases'
          ariaLabel={t('Explicit model ID aliases')}
          value={aliases ?? JSON.stringify(config.aliases, null, 2)}
          onChange={setAliases}
          heightClassName='h-32 min-h-32 max-h-32'
        />
      </div>
      <SettingsPageFormActions
        onSave={persist}
        isSaving={save.isPending}
        saveLabel='Save Settings'
      />
      {query.data.sources.map((source) => (
        <div key={source.source} className='text-sm'>
          <strong>{source.source}</strong>{' '}
          {source.error ? t('Price source unavailable') : t('Source snapshot')}
          <code className='ml-2 break-all'>{source.version}</code>
          {source.error && <p className='text-destructive'>{source.error}</p>}
        </div>
      ))}
      <StaticDataTable
        data={query.data.records}
        getRowKey={(row) => row.model_name}
        columns={[
          {
            id: 'model',
            header: t('Model'),
            cell: (row) => (
              <Button
                variant='link'
                onClick={() => setSelectedName(row.model_name)}
              >
                {row.model_name}
              </Button>
            ),
          },
          {
            id: 'status',
            header: t('Status'),
            cell: (row) => statusLabels[row.status] ?? row.status,
          },
          {
            id: 'source',
            header: t('Source'),
            cell: (row) =>
              [row.source, row.provider].filter(Boolean).join(' / '),
          },
          { id: 'reason', header: t('Reason'), cell: (row) => t(row.reason) },
        ]}
      />
      <div className='flex items-center gap-3'>
        <Button
          variant='outline'
          disabled={offset === 0}
          onClick={() => setOffset(Math.max(0, offset - 50))}
        >
          {t('Previous')}
        </Button>
        <span>
          {formatNumber(query.data.total, locale)} {t('Models')}
        </span>
        <Button
          variant='outline'
          disabled={offset + 50 >= query.data.total}
          onClick={() => setOffset(offset + 50)}
        >
          {t('Next')}
        </Button>
      </div>
      {selected && (
        <div className='space-y-3 rounded-lg border p-4'>
          <h4 className='font-medium'>{selected.model_name}</h4>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Source reference and applied base expression (USD, before group rates)'
            )}
          </p>
          <pre className='text-xs break-all whitespace-pre-wrap'>
            {selected.expression}
          </pre>
          <p className='text-xs break-all'>
            {selected.source_id} · {selected.source_version} ·{' '}
            {selected.price_version}
          </p>
          <p className='text-xs'>
            {t('Source fetched / price applied (UTC)')}:{' '}
            {selected.fetched_at
              ? new Date(selected.fetched_at * 1000).toISOString()
              : '—'}{' '}
            /{' '}
            {selected.applied_at
              ? new Date(selected.applied_at * 1000).toISOString()
              : '—'}
          </p>
          <details>
            <summary>{t('Price candidates')}</summary>
            <pre className='overflow-auto text-xs break-all whitespace-pre-wrap'>
              {selected.candidates}
            </pre>
          </details>
          <Suspense fallback={<LoadingState />}>
            <ModelPricingPanel
              key={selected.model_name}
              modelName={selected.model_name}
            />
          </Suspense>
        </div>
      )}
    </SettingsSection>
  )
}
