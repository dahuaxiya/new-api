import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

import { defineConfig, loadEnv } from '@rsbuild/core'
import { pluginReact } from '@rsbuild/plugin-react'
import { pluginTailwindcss } from '@rsbuild/plugin-tailwindcss'
import { tanstackRouter } from '@tanstack/router-plugin/rspack'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

export default defineConfig(({ envMode }) => {
  const env = loadEnv({ mode: envMode, prefixes: ['VITE_'] })
  const serverUrl =
    process.env.VITE_REACT_APP_SERVER_URL ||
    env.rawPublicVars.VITE_REACT_APP_SERVER_URL ||
    'http://localhost:3000'

  const isProd = envMode === 'production'
  const devProxy = Object.fromEntries(
    (['/api', '/v1', '/mj', '/pg'] as const).map((key) => [
      key,
      { target: serverUrl, changeOrigin: true },
    ])
  ) as Record<string, { target: string; changeOrigin: boolean }>

  return {
    plugins: [pluginReact(), pluginTailwindcss({ optimize: false })],
    // Rsbuild 2: replaces deprecated `performance.chunkSplit` (RSPack 2 aligned)
    splitChunks: {
      preset: 'default',
      cacheGroups: {
        'vendor-react': {
          test: /node_modules[\\/](react|react-dom)[\\/]/,
          name: 'vendor-react',
          chunks: 'all',
          priority: 0,
          enforce: true,
        },
        'vendor-ui-primitives': {
          test: /node_modules[\\/](@base-ui|@radix-ui)[\\/]/,
          name: 'vendor-ui-primitives',
          chunks: 'all',
          priority: 0,
          enforce: true,
        },
        'vendor-tanstack': {
          test: /node_modules[\\/]@tanstack[\\/]/,
          name: 'vendor-tanstack',
          chunks: 'all',
          priority: 0,
          enforce: true,
        },
      },
    },
    source: {
      // 仅注入公开站点地址和统计配置。OSS 临时签名只在用户点击下载时由下载站生成。
      define: {
        'import.meta.env.VITE_CODEX_DOWNLOAD_URL': JSON.stringify(
          process.env.VITE_CODEX_DOWNLOAD_URL ??
            env.rawPublicVars.VITE_CODEX_DOWNLOAD_URL ??
            ''
        ),
        'import.meta.env.VITE_ALIYUN_RUM_ENDPOINT': JSON.stringify(
          process.env.VITE_ALIYUN_RUM_ENDPOINT ??
            env.rawPublicVars.VITE_ALIYUN_RUM_ENDPOINT ??
            ''
        ),
        'import.meta.env.VITE_UMAMI_WEBSITE_ID': JSON.stringify(
          process.env.VITE_UMAMI_WEBSITE_ID ||
            env.rawPublicVars.VITE_UMAMI_WEBSITE_ID ||
            ''
        ),
        'import.meta.env.VITE_GA4_MEASUREMENT_ID': JSON.stringify(
          process.env.VITE_GA4_MEASUREMENT_ID ??
            env.rawPublicVars.VITE_GA4_MEASUREMENT_ID ??
            ''
        ),
        'import.meta.env.VITE_BAIDU_TONGJI_ID': JSON.stringify(
          process.env.VITE_BAIDU_TONGJI_ID ??
            env.rawPublicVars.VITE_BAIDU_TONGJI_ID ??
            ''
        ),
      },
      entry: {
        index: './src/main.tsx',
      },
    },
    resolve: {
      alias: {
        '@': path.resolve(__dirname, './src'),
      },
    },
    html: {
      template: './index.html',
      // 身份站首帧必须在 JS 和跨域图片缓存可用之前画出，直接复用同一张透明资产。
      templateParameters: {
        arrivalArt: fs
          .readFileSync(
            path.join(__dirname, 'public/brand/gateway-sculpture.webp')
          )
          .toString('base64'),
      },
      favicon: './public/brand/luobocode-favicon-v13.png',
    },
    server: {
      host: '0.0.0.0',
      strictPort: false,
      proxy: devProxy,
    },
    output: {
      // Production optimizations
      minify: isProd,
      target: 'web',
      distPath: {
        root: 'dist',
      },
      // Rely on Rsbuild default legalComments ("linked" → per-chunk *.LICENSE.txt) in all modes.
      // Do not set "none" in production: that strips minifier-preserved third-party notices and
      // extracted license files, which some distributions require for open-source compliance.
    },
    performance: {
      // Remove console in production
      removeConsole: isProd ? ['log'] : false,
      buildCache: false,
    },
    tools: {
      rspack: {
        module: {
          rules: [
            {
              test: /[\\/]i18n[\\/]locales[\\/](?:fr|ja|ru|vi|zh|zh-TW)\.json$/,
              type: 'json',
              parser: {
                /** Fill absent translation keys at build time to avoid a second locale request at startup. */
                parse(source: string) {
                  const english = JSON.parse(
                    fs.readFileSync(
                      path.join(__dirname, 'src/i18n/locales/en.json'),
                      'utf8'
                    )
                  )
                  const selected = JSON.parse(source)
                  return {
                    translation: {
                      ...english.translation,
                      ...selected.translation,
                    },
                  }
                },
              },
            },
          ],
        },
        plugins: [
          tanstackRouter({
            target: 'react',
            // Dev: avoid per-route async chunks (reduces white flash on navigation + faster HMR feedback).
            // Prod: keep route-based code splitting.
            autoCodeSplitting: isProd,
          }),
        ],
      },
    },
  }
})
