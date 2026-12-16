import { zodResolver } from '@hookform/resolvers/zod'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { getCurrencyLabel } from '@/lib/currency'
import { parseQuotaFromDollars } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { adjustTokenGift } from '../api'
import { useApiKeys } from './api-keys-provider'

export function TokenGiftAdjustDialog() {
  const { t } = useTranslation()
  const role = useAuthStore((state) => state.auth.user?.role || 0)
  const { triggerRefresh } = useApiKeys()
  const [open, setOpen] = useState(false)
  const schema = z.object({
    tokenId: z.number().int().positive(),
    amount: z
      .number()
      .finite()
      .refine((value) => value !== 0, t('Enter a non-zero amount')),
    reason: z.string().trim().min(1, t('Please enter a reason')).max(500),
  })
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { tokenId: 0, amount: 0, reason: '' },
  })
  if (role < ROLE.ADMIN) return null
  const submit = async (values: z.infer<typeof schema>): Promise<void> => {
    try {
      const delta =
        parseQuotaFromDollars(Math.abs(values.amount)) *
        Math.sign(values.amount)
      const result = await adjustTokenGift(values.tokenId, delta, values.reason)
      if (!result.success) {
        handleServerError(result)
        return
      }
      toast.success(t('Gift credit adjusted'))
      triggerRefresh()
      setOpen(false)
      form.reset()
    } catch (error) {
      handleServerError(error)
    }
  }
  return (
    <>
      <Button size='sm' variant='outline' onClick={() => setOpen(true)}>
        {t('Adjust gift credit')}
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title={t('Adjust gift credit')}
        description={t(
          'Enter a positive amount to grant credit or a negative amount to remove it. A gift group must already be bound.'
        )}
        contentHeight='auto'
        footer={
          <Button
            disabled={form.formState.isSubmitting}
            onClick={() => void form.handleSubmit(submit)()}
          >
            {t('Confirm')}
          </Button>
        }
      >
        <Form {...form}>
          <form className='space-y-4' onSubmit={form.handleSubmit(submit)}>
            <FormField
              control={form.control}
              name='tokenId'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('API Key ID')}</FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      type='number'
                      min={1}
                      onChange={(event) =>
                        field.onChange(Number(event.target.value))
                      }
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='amount'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>
                    {t('Amount')} ({getCurrencyLabel()})
                  </FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      type='number'
                      step='any'
                      onChange={(event) =>
                        field.onChange(Number(event.target.value))
                      }
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='reason'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Reason')}</FormLabel>
                  <FormControl>
                    <Input {...field} maxLength={500} />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
          </form>
        </Form>
      </Dialog>
    </>
  )
}
