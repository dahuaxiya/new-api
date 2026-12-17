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
const modelTypeOrder = [
  'gpt',
  'claude',
  'gemini',
  'grok',
  'deepseek',
  'kimi',
  'glm',
  'qwen',
] as const
export const UNKNOWN_GROUP_MODEL_TYPE_PRIORITY = modelTypeOrder.length

/** Return the configured display priority for a group name.
 * @param groupName User-visible calling or access group name.
 * @return Lower values appear first; unknown families appear after known ones.
 */
export function getGroupModelTypePriority(groupName: string): number {
  const normalizedName = groupName.toLowerCase()
  const priority = modelTypeOrder.findIndex((family) =>
    normalizedName.includes(family)
  )
  return priority === -1 ? UNKNOWN_GROUP_MODEL_TYPE_PRIORITY : priority
}

/** Sort group names by model family without changing the order of ties.
 * @param groupNames Group names in their source order.
 * @return A new array ordered as GPT, Claude, Gemini, and then other known families.
 */
export function sortGroupNamesByModelType(groupNames: string[]): string[] {
  return groupNames
    .map((groupName, sourceIndex) => ({
      groupName,
      priority: getGroupModelTypePriority(groupName),
      sourceIndex,
    }))
    .sort(
      (left, right) =>
        left.priority - right.priority || left.sourceIndex - right.sourceIndex
    )
    .map(({ groupName }) => groupName)
}

/** Sort objects that carry a group name while preserving their original objects.
 * @param items Group-bearing values in source order.
 * @param getGroupName Function returning the value used for model-family ordering.
 * @return A new array ordered by model family with stable ties.
 */
export function sortGroupsByModelType<T>(
  items: T[],
  getGroupName: (item: T) => string
): T[] {
  return items
    .map((item, sourceIndex) => ({
      item,
      priority: getGroupModelTypePriority(getGroupName(item)),
      sourceIndex,
    }))
    .sort(
      (left, right) =>
        left.priority - right.priority || left.sourceIndex - right.sourceIndex
    )
    .map(({ item }) => item)
}
