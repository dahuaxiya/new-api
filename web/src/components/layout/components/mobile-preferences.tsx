import { useTranslation } from 'react-i18next'

import { LanguageSwitcher } from '@/components/language-switcher'
import { ThemeSwitch } from '@/components/theme-switch'

/** 两种手机菜单共用偏好区，尊重公共页关闭某项设置的配置。
 * @param props 控制语言和主题是否出现。
 * @return 有可见标签、可在抽屉内直接操作的偏好选项。
 */
export function MobilePreferences({
  language = true,
  theme = true,
}: {
  language?: boolean
  theme?: boolean
}) {
  const { t } = useTranslation()
  if (!language && !theme) return null
  return (
    <div className='text-muted-foreground grid grid-cols-2 gap-2 border-t pt-3 text-xs'>
      {language && (
        <div className='grid min-w-0 gap-1'>
          <span>{t('Change language')}</span>
          <LanguageSwitcher native />
        </div>
      )}
      {theme && (
        <div className='grid min-w-0 gap-1'>
          <span>{t('Theme')}</span>
          <ThemeSwitch native />
        </div>
      )}
    </div>
  )
}
