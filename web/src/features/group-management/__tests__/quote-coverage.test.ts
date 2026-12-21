import { expect, it } from 'vitest'

import type {
  RetailPricingState,
  RetailCatalog,
} from '@/features/channels/retail-pricing-api'

import { quoteCoverage } from '../quote-coverage'

/** 备用线路仍报价，暂停记录则按上游 ID 而非本站模型名匹配。 */
function example() {
  const state = {
    version: 7,
    server_time: 5,
    book: {
      enabled: true,
      wallet_cny_per_unit: '1',
      receipt_ratio: '1',
      margin_bps: 0,
      fee_bps: 0,
      buffer_bps: 0,
      rates: [],
      products: [
        {
          public: true,
          name: 'Public',
          user_groups: [],
          id: 'p',
          binding_group: 'local',
          routes: [
            {
              channel_id: 3,
              rate_id: 'a',
              models: { text: 'upstream', image: 'up-image', old: 'old' },
            },
            { channel_id: 4, rate_id: 'b', models: { text: 'text' } },
          ],
        },
        {
          id: 'hidden',
          name: 'Hidden',
          public: true,
          withdrawn: true,
          user_groups: [],
          routes: [],
        },
        { id: 'private', name: 'Private', routes: [], user_groups: [] },
      ],
      models: [
        { id: 'old', valid_until: 5 },
        { id: 'image', valid_until: 20 },
        { id: 'text', valid_until: 20 },
      ].map((row) => ({
        ...row,
        official_model: row.id,
        currency: 'USD',
        source: 'fixture',
        verified_at: 1,
        max_output: 5,
        tiers: [],
      })),
      group_bindings: [
        {
          channel_id: 3,
          upstream_group: 'up',
          local_group: 'local',
          follow_models: true,
        },
      ],
      model_sync: { '3:local': { paused: ['upstream', 'up-image'] } },
    },
  } as RetailPricingState
  const catalog = {
    version: 7,
    enabled: true,
    products: [{ id: 'p', models: [{ id: 'text' }] }],
  } as RetailCatalog
  return { state, catalog }
}

/** 多条线路按本站模型去重，未公开组不报错。 */
it('counts a backup quote once and distinguishes expired and paused models', () => {
  const { state, catalog } = example()
  expect(quoteCoverage(state, catalog)).toEqual(
    new Map([
      [
        'p',
        {
          total: 3,
          quoted: 1,
          missing: [
            { id: 'image', reason: 'paused' },
            { id: 'old', reason: 'expired' },
          ],
        },
      ],
    ])
  )
})

/** 所有模型手动下架时，保留管理入口但不计为线路异常。 */
it('excludes withdrawn models from missing quotes even when none are listed', () => {
  const { state, catalog } = example()
  state.book.products[0].withdrawn_models = ['image', 'old', 'text']
  catalog.products[0].models = []
  expect(quoteCoverage(state, catalog)?.get('p')).toEqual({
    allWithdrawn: true,
    total: 0,
    quoted: 0,
    missing: [],
  })
})

/** 价表和目录不一致时禁止输出虚假的零报价数。 */
it('does not report outages on missing, stale or disabled catalogs', () => {
  const { state, catalog } = example()
  expect(quoteCoverage(state, { ...catalog, version: 6 })).toBeUndefined()
  expect(quoteCoverage(state, { ...catalog, enabled: false })).toBeUndefined()
  expect(quoteCoverage(state, { ...catalog, products: [] })).toBeUndefined()
})

/** 上游目录和手工基价可同时失效；跟价开启后只报告实际阻断新请求的合同问题。 */
it('reports both local blocks and uses the supplier status after enrollment', () => {
  const { state, catalog } = example()
  state.book.model_sync = { '3:local': { paused: ['old'] } }
  const empty = {
    input: '',
    output: '',
    cache_read: '',
    cache_write: '',
    cache_write_1h: '',
  }
  expect(quoteCoverage(state, catalog)?.get('p')?.missing).toContainEqual({
    id: 'old',
    reason: 'expired',
    alsoPaused: true,
  })
  state.book.xing_model_tariffs = {
    p: {
      old: {
        peak: empty,
        off_peak: empty,
        checked: 0,
        video_prices: { '480p': '0.1' },
      },
    },
  }
  expect(quoteCoverage(state, catalog)?.get('p')?.missing).toContainEqual({
    id: 'old',
    reason: 'tariff',
  })
})
