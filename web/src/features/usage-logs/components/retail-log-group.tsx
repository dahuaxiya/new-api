import { useQuery } from '@tanstack/react-query'
import { createContext, useContext, type ReactNode } from 'react'

import {
  getRetailCatalog,
  type RetailCatalog,
} from '@/features/channels/retail-pricing-api'
import {
  RetailFactorBadge,
  RetailGroupIcon,
} from '@/features/keys/components/retail-key-group-cell'
import { useStatus } from '@/hooks/use-status'
import { useAuthStore } from '@/stores/auth-store'

import type { LogOtherData } from '../types'

const Catalog = createContext<RetailCatalog | undefined>(undefined)

/** Share the authorized catalog with the toolbar and rows; key the cache by login session. */
export function useRetailLogCatalog() {
  const retail = useStatus().status?.site_mode === 'retail'
  const viewer = useAuthStore((state) => state.auth.user?.id)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  const catalog = useQuery({
    queryKey: ['retail-catalog', viewer, sid],
    queryFn: ({ signal }) => getRetailCatalog(signal),
    enabled: retail,
    staleTime: 30_000,
  })
  return { retail, catalog }
}

/** Subscribe once for the table, including its mobile cards and detail dialogs. */
export function RetailLogCatalogProvider({
  children,
}: {
  children: ReactNode
}) {
  const { retail, catalog } = useRetailLogCatalog()
  return (
    <Catalog.Provider value={retail ? catalog.data : undefined}>
      {children}
    </Catalog.Provider>
  )
}

/** Render the public group with its brand and an explicitly supplied multiplier.
 * Historical callers supply only the frozen receipt value; catalog rates apply only to options.
 */
export function RetailLogGroup({
  name,
  product,
  factor,
}: {
  name: string
  product?: RetailCatalog['products'][number]
  factor?: string
}) {
  const catalog = useContext(Catalog)
  const group =
    product ?? catalog?.products.find((entry) => entry.name === name)
  return (
    <>
      <RetailGroupIcon product={group ?? { name, models: [] }} />
      <span className='min-w-0 truncate' title={name}>
        {name}
      </span>
      <RetailFactorBadge factor={factor} />
    </>
  )
}

/** Read the historical decimal as text; an absent rate must not become today's rate or ×1. */
export function recordedGroupFactor(other: LogOtherData | null) {
  const receipt = other?.retail_charge_breakdown
  const raw = receipt?.sale_factor ?? receipt?.search?.sale_factor
  if (
    typeof raw !== 'string' ||
    !/^\d+(\.\d+)?$/.test(raw) ||
    !/[1-9]/.test(raw)
  )
    return undefined
  return `×${raw.includes('.') ? raw.replace(/0+$/, '').replace(/\.$/, '') : raw}`
}
