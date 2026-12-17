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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from '@/components/ui/sheet'
import type { RetailCatalog } from '@/features/channels/retail-pricing-api'
import { getLobeIcon } from '@/lib/lobe-icon'

import { sortRetailProductsByModelType } from '../lib/retail-group-order'
import { retailGroupIcon } from '../lib/retail-model-brand'
import { RetailModelCard } from './retail-model-card'
import { SearchBar } from './search-bar'

type Product = RetailCatalog['products'][number]

/** Show the same authorized options in the desktop sidebar and mobile sheet.
 * @param props Groups in catalog order, active group, and selection callback.
 * @return A named list with one button per available calling group.
 */
function RetailGroupNav(props: {
  products: Product[]
  group: string
  onPick: (group: string) => void
}) {
  const { t } = useTranslation()
  return (
    <nav aria-label={t('Call groups')}>
      <ul className='space-y-1'>
        {props.products.map((product) => {
          const factor = groupSaleFactor(product)
          const brand = retailGroupIcon(
            product.models.map((model) => model.official_model),
            product.icon
          )
          return (
            <li key={product.id}>
              <Button
                variant='ghost'
                aria-current={product.id === props.group ? 'true' : undefined}
                onClick={() => props.onPick(product.id)}
                className='aria-current:bg-muted h-auto min-h-11 w-full justify-start gap-2.5 rounded-xl px-2.5 py-2 text-start whitespace-normal aria-current:font-semibold'
              >
                <span className='shrink-0' aria-hidden='true' title={brand}>
                  {getLobeIcon(brand, 18)}
                </span>
                <span className='min-w-0 flex-1'>
                  <span className='block [overflow-wrap:anywhere]'>
                    {product.name}
                  </span>
                  <span className='text-muted-foreground block text-xs font-normal'>
                    {product.models.length} {t('Models')}
                  </span>
                </span>
                {factor && (
                  <span className='text-primary bg-primary/5 shrink-0 rounded-md px-1.5 py-0.5 text-xs font-semibold whitespace-nowrap tabular-nums'>
                    <span className='sr-only'>
                      {t('Effective sale factor')}{' '}
                    </span>
                    {factor}
                  </span>
                )}
              </Button>
            </li>
          )
        })}
      </ul>
    </nav>
  )
}

/** Summarize the sale factors for the full group, even when search hides models.
 * @param product Selected catalog group with all its quotable models.
 * @return One factor or the range; omit the summary when an older response lacks a factor.
 */
function groupSaleFactor(product: Product) {
  let min = Infinity
  let max = 0
  // A group may use different pricing routes by model. Do not imply a single
  // rate unless all of the quoted models agree.
  for (const model of product.models) {
    const factor = Number(model.sale_factor)
    if (!Number.isFinite(factor) || factor <= 0) {
      return undefined
    }
    min = Math.min(min, factor)
    max = Math.max(max, factor)
  }
  if (max === 0) {
    return undefined
  }
  const low = Number(min.toPrecision(5))
  const high = Number(max.toPrecision(5))
  const estimate = low !== min || high !== max ? '≈' : ''
  return low === high ? `${estimate}×${low}` : `${estimate}×${low}–×${high}`
}

/** Browse and search the model prices returned for the signed-in user.
 * @param props Catalog groups already restricted by the server.
 * @return Desktop sidebar, mobile group sheet, and the selected group's cards.
 */
export function RetailGroupPrices(props: {
  products: Product[]
  /** Older servers do not apply display preferences. */
  ordered?: boolean
}) {
  const { t } = useTranslation()
  const [group, setGroup] = useState('')
  const [search, setSearch] = useState('')
  const [sheet, setSheet] = useState(false)
  const products = useMemo(
    () =>
      props.ordered
        ? props.products
        : sortRetailProductsByModelType(props.products),
    [props.ordered, props.products]
  )
  // A catalog refresh can remove a group. Resolve selection against the current response.
  const selected =
    products.find((product) => product.id === group) ??
    products.find((product) => product.models.length > 0) ??
    products[0]
  if (!selected) {
    return <p role='status'>{t('No products available for this account')}</p>
  }

  const saleFactor = groupSaleFactor(selected)
  const keyword = search.trim().toLowerCase()
  const models = selected.models.filter((model) =>
    model.id.toLowerCase().includes(keyword)
  )
  // Follow the visible cards. Pair the official and selling prices from the same
  // context band, and keep the server's decimal strings and rounding intact.
  const example = models.find(
    (model) =>
      model.base_price?.official &&
      model.sale_factor &&
      model.base_price.tiers.some(
        (tier) => tier.up_to === model.tiers[0]?.up_to
      )
  )
  const base = example?.base_price?.tiers.find(
    (tier) => tier.up_to === example.tiers[0]?.up_to
  )

  /** Close the mobile sheet and clear search only when the group changes.
   * @param id ID of a group from the current catalog.
   */
  function pickGroup(id: string) {
    if (id !== selected.id) {
      setGroup(id)
      setSearch('')
    }
    setSheet(false)
  }

  return (
    <div className='grid items-start gap-6 border-t pt-6 md:grid-cols-[13rem_minmax(0,1fr)] lg:grid-cols-[14rem_minmax(0,1fr)] lg:gap-8'>
      <aside className='sticky top-20 hidden min-w-0 border-e pe-4 md:block'>
        <h2 className='text-muted-foreground mb-2 px-2.5 text-xs font-medium'>
          {t('Call groups')}
        </h2>
        <div className='max-h-[65dvh] overflow-y-auto p-1'>
          <RetailGroupNav
            products={products}
            group={selected.id}
            onPick={pickGroup}
          />
        </div>
      </aside>
      <section aria-label={selected.name} className='min-w-0'>
        <div className='mb-4 flex flex-wrap items-center justify-between gap-3'>
          <div className='flex flex-wrap items-center gap-x-2'>
            <h2 className='flex min-w-0 flex-wrap items-baseline gap-2 text-lg font-semibold tracking-tight [overflow-wrap:anywhere]'>
              {selected.name}
              <span className='text-muted-foreground border-s ps-2 text-xs font-normal tabular-nums'>
                {models.length} {t('Models')}
              </span>
              {saleFactor && (
                <span className='border-primary/20 bg-primary/5 inline-flex items-baseline gap-1.5 rounded-md border px-2 py-1 leading-none whitespace-nowrap'>
                  <span className='text-muted-foreground text-xs leading-none font-medium tracking-normal'>
                    {t('Effective sale factor')}
                  </span>{' '}
                  <strong className='text-primary text-base leading-none font-semibold tracking-tight tabular-nums'>
                    {saleFactor}
                  </strong>
                </span>
              )}
            </h2>
            {saleFactor && (
              <Popover key={selected.id}>
                <PopoverTrigger className='text-muted-foreground hover:text-primary rounded-md px-2 py-2 text-xs underline decoration-dotted underline-offset-4 focus-visible:outline-2'>
                  {t('How are prices calculated?')}
                </PopoverTrigger>
                <PopoverContent
                  align='start'
                  sideOffset={6}
                  collisionPadding={12}
                  className='w-80 max-w-[calc(100vw-24px)] gap-3 rounded-2xl p-4'
                >
                  <PopoverTitle>{t('How are prices calculated?')}</PopoverTitle>
                  <p className='text-muted-foreground leading-relaxed'>
                    {t(
                      'Prices are billed in yuan and already include the sale multiplier. For USD list prices, multiply the dollar amount directly, without currency conversion. For CNY list prices, multiply the yuan amount directly.'
                    )}
                  </p>
                  {example && base && (
                    <div className='bg-muted/60 rounded-xl p-3'>
                      <p className='text-muted-foreground text-xs'>
                        {example.id} · {t('Input')} · {t('Per million tokens')}
                      </p>
                      <p className='mt-1.5 text-base tabular-nums'>
                        {example.base_price?.currency === 'USD' ? '$' : '¥'}
                        {base.prices.input}{' '}
                        <span className='text-muted-foreground'>
                          × {example.sale_factor} ≈
                        </span>{' '}
                        <strong className='text-primary'>
                          ¥{example.tiers[0].prices.input}
                        </strong>
                      </p>
                    </div>
                  )}
                </PopoverContent>
              </Popover>
            )}
          </div>
          <div className='flex w-full items-center gap-2 md:w-auto'>
            <Sheet open={sheet} onOpenChange={setSheet}>
              <SheetTrigger
                render={
                  <Button
                    variant='outline'
                    className='h-10 shrink-0 md:hidden'
                  />
                }
              >
                {t('Select a group')}
              </SheetTrigger>
              <SheetContent side='left' className='max-w-xs gap-0'>
                <SheetHeader>
                  <SheetTitle>{t('Call groups')}</SheetTitle>
                </SheetHeader>
                <div className='overflow-y-auto p-3'>
                  <RetailGroupNav
                    products={products}
                    group={selected.id}
                    onPick={pickGroup}
                  />
                </div>
              </SheetContent>
            </Sheet>
            <SearchBar
              value={search}
              onChange={setSearch}
              onClear={() => setSearch('')}
              className='min-w-0 flex-1 md:w-56'
            />
          </div>
        </div>
        {models.length ? (
          <div className='grid grid-cols-[repeat(auto-fill,minmax(min(100%,19rem),1fr))] items-stretch gap-4 xl:gap-5'>
            {models.map((model) => (
              <RetailModelCard
                key={`${selected.id}/${model.id}`}
                model={model}
              />
            ))}
          </div>
        ) : (
          <p
            role='status'
            className='text-muted-foreground rounded-xl border p-5 text-sm'
          >
            {selected.models.length
              ? t('No models found')
              : t('No models have a current verified price')}
          </p>
        )}
      </section>
    </div>
  )
}
