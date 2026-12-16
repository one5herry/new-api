import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getTokenGiftEntries } from '../api'

export function TokenGiftHistory(props: { tokenId: number }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useQuery({
    queryKey: ['token-gift-entries', props.tokenId, page],
    queryFn: async () =>
      requireServerSuccess(await getTokenGiftEntries(props.tokenId, page)),
  })
  const entries = query.data?.data?.items || []
  return (
    <section className='space-y-2' aria-label={t('Gift activity')}>
      <p className='text-sm font-medium'>{t('Gift activity')}</p>
      {query.isError && <p role='alert'>{t('Failed to load gift activity')}</p>}
      {!query.isPending && !query.isError && entries.length === 0 && (
        <EmptyState title={t('No gift activity')} />
      )}
      {entries.map((entry) => (
        <div
          key={entry.id}
          className='flex flex-wrap justify-between gap-2 border-b py-2 text-sm'
        >
          <span>
            {entry.operation === 'adjust' ? t('Adjustment') : t('Usage')}{' '}
            {entry.reason}
          </span>
          <span className='tabular-nums'>
            {formatQuotaWithCurrency(entry.delta)} · {t('Gift balance')}:{' '}
            {formatQuotaWithCurrency(entry.balance)}
          </span>
        </div>
      ))}
      <div className='flex gap-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={page === 1}
          onClick={() => setPage((value) => value - 1)}
        >
          {t('Previous')}
        </Button>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={page * 10 >= (query.data?.data?.total || 0)}
          onClick={() => setPage((value) => value + 1)}
        >
          {t('Next')}
        </Button>
      </div>
    </section>
  )
}
