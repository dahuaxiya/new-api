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
import { useTranslation } from 'react-i18next'

/** 显示服务端给出的固定分类。旧快照无分类时保留原提示，不猜测失败原因。 */
export function PriceSyncReason({ reason }: { reason?: string }) {
  const { t } = useTranslation()
  switch (reason) {
    case 'model_list_failed':
      return t('Model list unavailable or incomplete')
    case 'source_unavailable':
      return t('Could not fetch supplier prices')
    case 'parse_failed':
      return t('Price table could not be parsed')
    case 'group_missing':
      return t('Supplier group missing from price table')
    case 'missing':
      return t('Model missing from supplier price table')
    case 'model_conflict':
      return t('Model mapping or type conflict')
    case 'unsupported_billing':
      return t('Unsupported or ambiguous billing rule')
    default:
      return null
  }
}
