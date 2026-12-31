import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { TitledCard } from '@/components/ui/titled-card'
import { retailOrigin } from '@/lib/retail-search'
import { useAuthStore } from '@/stores/auth-store'
import {
  analyticsProviders,
  isAccountLinkEnabled,
  setAccountLinkEnabled,
  shareableUsername,
  useRetailAnalytics,
} from '@/stores/retail-analytics'

/**
 * 将账号关联与站内日志偏好分开。默认开启，关闭只影响当前浏览器和账号。
 * @param props 仅在站点已发布隐私政策时展示链接，不影响开关。
 * @return 仅在萝卜正式站、本人已登录时显示的浏览器隐私选项。
 */
export function AnalyticsPrivacyCard(props: { showPrivacyPolicy?: boolean }) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const { retailSite } = useRetailAnalytics()
  if (location.origin !== retailOrigin || !retailSite || !user) return null

  const labels = {
    umami: 'Umami',
    baidu: t('Baidu Analytics'),
    rum: t('Alibaba Cloud RUM'),
    ga4: 'Google Analytics 4',
  }
  const dnt = navigator.doNotTrack === '1'
  const safe = shareableUsername(user.username)

  return (
    <TitledCard
      title={t('Link page views to my account')}
      description={t(
        'After sign-in, these services link page views to your account by default for usage analysis. You can turn off each service for this account in this browser.'
      )}
      disableHoverEffect
    >
      <div className='space-y-4'>
        {analyticsProviders.map((provider) => {
          const id = `analytics-${provider}`
          // DNT 或敏感用户名会暂停实际发送，界面显示停用，同时保留之前保存的选择。
          const allowed = !dnt && (provider === 'ga4' || safe)
          return (
            <div
              key={provider}
              className='flex items-center justify-between gap-4'
            >
              <div className='min-w-0 space-y-1'>
                <Label htmlFor={id}>{labels[provider]}</Label>
                <p
                  id={`${id}-detail`}
                  className='text-muted-foreground text-xs break-words'
                >
                  {provider === 'ga4'
                    ? t(
                        'Share my account number on the home, pricing and documentation pages.'
                      )
                    : t('Share my username with this service.')}
                </p>
              </div>
              <Switch
                id={id}
                aria-describedby={`${id}-detail`}
                checked={allowed && isAccountLinkEnabled(user.id, provider)}
                disabled={!allowed}
                onCheckedChange={(enabled) => {
                  if (!setAccountLinkEnabled(user.id, provider, enabled)) {
                    toast.error(t('Failed to update settings'))
                  }
                }}
              />
            </div>
          )
        })}
        <div className='text-muted-foreground space-y-1 text-xs'>
          {dnt && <p>{t('Do Not Track is on. Account linking is paused.')}</p>}
          {!safe && (
            <p>
              {t('This username cannot be shared with analytics services.')}
            </p>
          )}
          {props.showPrivacyPolicy && (
            <a href='/privacy-policy' className='text-primary underline'>
              {t('Privacy Policy')}
            </a>
          )}
        </div>
      </div>
    </TitledCard>
  )
}
