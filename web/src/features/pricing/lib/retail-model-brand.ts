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
import type { RetailPriceBook } from '@/features/channels/retail-pricing-api'
import { getLobeIconNames } from '@/lib/lobe-icon'

const iconNames = new Set(getLobeIconNames())
const brands = [
  [/^(gpt-|chatgpt-|o[134](?:-|$)|codex-)/i, 'OpenAI', 'OpenAI'],
  [/^claude-/i, 'Anthropic', 'Claude.Color'],
  [/^(gemini-|gemma-|imagen-|veo-)/i, 'Google', 'Gemini.Color'],
  [/^grok-/i, 'XAI', 'Grok'],
  [/^deepseek/i, 'DeepSeek.Color', 'DeepSeek.Color'],
  [/^(qwen|qwq|qvq)/i, 'Qwen.Color', 'Qwen.Color'],
  [/^(kimi|moonshot)/i, 'Moonshot', 'Kimi.Color'],
  [/^(glm|z-ai)/i, 'Zhipu.Color', 'Zhipu.Color'],
] as const

/** Resolve a display brand from the canonical model name carried by the price book.
 * @param model Canonical model name, independent of the selected supplier route.
 * @return Company and model icon names, or undefined for an unrecognized brand.
 */
export function retailModelBrand(model: string) {
  return brands.find(([pattern]) => pattern.test(model))
}

/** 手选只接受当前安装的图标。混合、空组或存在未知模型时不猜测厂商。 */
export function retailGroupIcon(
  models: string[],
  override?: string
): string | undefined {
  if (override && iconNames.has(override)) return override
  const vendors = new Set(models.map((name) => retailModelBrand(name)?.[1]))
  return vendors.size === 1 ? vendors.values().next().value : undefined
}

/** 后台的线路映射以价表 ID 为键。值是上游别名，不能用于识别厂商。 */
export function configuredGroupIcon(
  product: RetailPriceBook['products'][number],
  book?: RetailPriceBook,
  automatic = false
) {
  const names = new Map(
    book?.models?.map((model) => [model.id, model.official_model])
  )
  const models = (product.routes ?? []).flatMap((route) =>
    Object.keys(route.models ?? {}).map((id) => names.get(id) ?? '')
  )
  return retailGroupIcon(models, automatic ? undefined : product.icon)
}
