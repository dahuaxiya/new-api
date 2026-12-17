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

import { sortGroupNamesByModelType } from '../group-order'

describe('group ordering', () => {
  it('orders all group names by model family and retains source order within a family', () => {
    expect(
      sortGroupNamesByModelType([
        'Gemini-螃蟹',
        'gpt-50x',
        'claude-max',
        'gpt-normal',
        'internal',
      ])
    ).toEqual([
      'gpt-50x',
      'gpt-normal',
      'claude-max',
      'Gemini-螃蟹',
      'internal',
    ])
  })
})
