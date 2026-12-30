import { Download } from 'lucide-react'
import type { ReactElement } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useStatus } from '@/hooks/use-status'
import { isHttpUrl } from '@/lib/content-format'

/**
 * 公共页和控制台共用同一个下载入口，不依赖登录状态或菜单展开状态。
 * @return 零售站顶栏外链；站点信息未就绪或未配置有效 HTTPS 地址时不占位置。
 */
export function CodexDownload(): ReactElement | null {
  const { t } = useTranslation()
  const { status } = useStatus()
  const href = import.meta.env.VITE_CODEX_DOWNLOAD_URL?.trim()
  if (
    status?.site_mode !== 'retail' ||
    !href?.startsWith('https://') ||
    !isHttpUrl(href)
  ) {
    return null
  }

  const label = t('Download Center')
  // 窄屏只收起文字，保留直接点击的图标和完整的无障碍名称。
  return (
    <Button
      variant='ghost'
      size='sm'
      className='text-muted-foreground phone-header:max-sm:size-11 gap-1.5 rounded-lg max-sm:size-9 max-sm:p-0'
      role='link'
      aria-label={label}
      title={label}
      render={<a href={href} target='_blank' rel='noopener noreferrer' />}
    >
      <Download aria-hidden='true' className='size-4' />
      <span className='hidden sm:inline'>{label}</span>
    </Button>
  )
}
