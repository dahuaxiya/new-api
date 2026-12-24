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
import { describe, expect, test } from 'vitest'

import lang0 from '../locales/en.json'
import lang2 from '../locales/fr.json'
import lang3 from '../locales/ja.json'
import lang4 from '../locales/ru.json'
import lang6 from '../locales/vi.json'
import lang5 from '../locales/zh-TW.json'
import lang1 from '../locales/zh.json'

const resources = {
  en: lang0,
  zh: lang1,
  fr: lang2,
  ja: lang3,
  ru: lang4,
  'zh-TW': lang5,
  vi: lang6,
}

describe('common usage log table headers', () => {
  test.each(Object.entries(resources))(
    '%s gives the Time and Timing columns different headers',
    (_, locale) => {
      expect(locale.translation.Timing).not.toBe(locale.translation.Time)
    }
  )
})
