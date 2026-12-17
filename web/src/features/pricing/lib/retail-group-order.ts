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
import type { RetailCatalog } from '@/features/channels/retail-pricing-api'
import {
  getGroupModelTypePriority,
  UNKNOWN_GROUP_MODEL_TYPE_PRIORITY,
} from '@/lib/group-order'

type Product = RetailCatalog['products'][number]

/** Order public calling groups by their model family while preserving source order within a family.
 * @param product Calling group whose name and published models identify its family.
 * @return Numeric family priority used by the stable group sort.
 */
function modelTypePriority(product: Product): number {
  const namePriority = getGroupModelTypePriority(product.name)
  if (namePriority < UNKNOWN_GROUP_MODEL_TYPE_PRIORITY) {
    return namePriority
  }

  // Some legacy groups have generic names. Fall back to their canonical model
  // names only when the group name does not identify a family.
  const modelNames = product.models
    .map((model) => model.official_model || model.id)
    .join(' ')
  return getGroupModelTypePriority(modelNames)
}

/** Sort catalog groups for the model-market sidebar without mutating server data.
 * @param products Published calling groups in the server response order.
 * @return A new array with GPT, Claude, Gemini, and other known families first, retaining ties.
 */
export function sortRetailProductsByModelType(products: Product[]): Product[] {
  return products
    .map((product, sourceIndex) => ({
      product,
      priority: modelTypePriority(product),
      sourceIndex,
    }))
    .sort(
      (left, right) =>
        left.priority - right.priority || left.sourceIndex - right.sourceIndex
    )
    .map(({ product }) => product)
}
