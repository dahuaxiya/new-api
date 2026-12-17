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
import { describe, expect, it } from 'vitest'

import { sortGroupsByModelType } from '../group-order'

describe('group item ordering', () => {
  it('sorts group-bearing options without changing their values', () => {
    const items = [
      { value: 'Gemini-螃蟹', label: 'Gemini' },
      { value: 'gpt-normal', label: 'GPT' },
      { value: 'claude-max', label: 'Claude' },
    ]

    expect(sortGroupsByModelType(items, (item) => item.value)).toEqual([
      items[1],
      items[2],
      items[0],
    ])
  })
})
