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
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { getPublicRetailCatalog } from '@/features/channels/retail-pricing-api'
import { useAuthStore } from '@/stores/auth-store'

import { RetailGroupPrices } from './retail-group-prices'

/** Display default-group selling prices to every visitor in their recorded currencies.
 * @return The retail pricing page with public catalog loading and error states.
 */
export function RetailProductPricing() {
  const { t } = useTranslation()
  const user = useAuthStore((s) => s.auth.user)
  const query = useQuery({
    queryKey: ['public-retail-catalog'],
    queryFn: ({ signal }) => getPublicRetailCatalog(signal),
    refetchInterval: 60_000,
    retry: false,
  })
  return (
    <PublicLayout>
      <div className='mx-auto w-full max-w-7xl space-y-4 px-3 py-4 sm:space-y-6 sm:px-6 sm:py-10'>
        <div className='space-y-1 sm:space-y-3'>
          <div className='flex flex-wrap items-start justify-between gap-3'>
            <h1 className='text-2xl font-semibold tracking-tight sm:text-4xl'>
              {t('Model catalog')}
            </h1>
            <Button
              size='sm'
              variant='outline'
              render={<Link to='/model-availability' />}
            >
              {t('Model availability')}
            </Button>
          </div>
          <p className='text-muted-foreground'>{t('Per million tokens')}</p>
        </div>
        {query.isPending && <LoadingState inline message={t('Loading...')} />}
        {query.isError && (
          <ErrorState
            title={t('Unable to load retail pricing')}
            onRetry={() => void query.refetch()}
          />
        )}
        {query.data && !query.isError && (
          <>
            {!query.data.enabled && (
              <p role='status'>
                {t('New priced requests are currently paused')}
              </p>
            )}
            <RetailGroupPrices products={query.data.products} />
            {user && (
              <Button variant='outline' render={<Link to='/keys' />}>
                {t('API key price limits')}
              </Button>
            )}
          </>
        )}
      </div>
    </PublicLayout>
  )
}
