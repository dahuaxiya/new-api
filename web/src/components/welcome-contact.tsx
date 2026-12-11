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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { create } from 'zustand'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { DialogClose } from '@/components/ui/dialog'
import { useStatus } from '@/hooks/use-status'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

export const welcomeWeChat = 'kele33669901'
let documentVisit: { session: string; id: string } | undefined
// 关闭只对本次访问有效。切换布局共享状态，刷新网页或重新登录时重新判断资格。
const useDismissal = create<{ sid?: string }>(() => ({}))

/** Share the same visit across SPA routes and request retries; a fresh login starts another visit. */
function currentVisit(session: string) {
  if (documentVisit?.session !== session) {
    documentVisit = { session, id: crypto.randomUUID() }
  }
  return documentVisit.id
}

/** Render the same selectable contact text in the dialog and the permanent notification. */
export function WelcomeContact() {
  const { t } = useTranslation()
  return (
    <>
      {t('To claim free credit, add the site admin on WeChat: {{id}}', {
        id: welcomeWeChat,
      })}
    </>
  )
}

/**
 * 进入零售首页时自动展示微信活动，关闭后仍可从页头重新打开。
 * 由首页导航唯一挂载，无需登录，也不消耗控制台欢迎弹窗的访问次数。
 * @return 使用共享弹窗和复制反馈的微信赠送额度入口。
 */
export function WelcomeContactPromotion() {
  const { t } = useTranslation()
  const title = t('Add us on WeChat for ¥3 credit')

  return (
    <Dialog
      defaultOpen
      title={title}
      description={t('Add the site admin on WeChat to claim your credit.')}
      contentClassName='sm:max-w-sm'
      bodyClassName='space-y-4'
      trigger={
        <Button
          variant='outline'
          size='sm'
          className='border-primary/20 bg-background text-primary hover:bg-primary/5 h-8 rounded-full px-3 text-xs whitespace-nowrap'
        >
          {title}
        </Button>
      }
    >
      <div className='bg-muted rounded-xl px-4 py-5 text-center'>
        <p className='text-muted-foreground mb-2 text-xs'>{t('WeChat')}</p>
        <p className='text-lg font-medium tracking-wide select-text'>
          {welcomeWeChat}
        </p>
      </div>
      <CopyButton
        value={welcomeWeChat}
        size='default'
        variant='default'
        className='w-full'
        aria-label={t('Copy WeChat ID')}
      >
        {t('Copy WeChat ID')}
      </CopyButton>
    </Dialog>
  )
}

/** Ask the server once per login and document, after the retail account has been identified. */
export function WelcomeContactDialog() {
  const { t } = useTranslation()
  const userID = useAuthStore((s) => s.auth.user?.id)
  const sid = useAuthStore((s) => s.auth.session?.sid)
  const { status } = useStatus()
  const enabled = status?.site_mode === 'retail' && !!userID && !!sid
  const dismissed = useDismissal((state) => state.sid === sid)
  const { data } = useQuery({
    queryKey: ['welcome-contact-visit', userID, sid],
    enabled,
    staleTime: Infinity,
    queryFn: async () => {
      if (!sid) return false
      const response = await api.post(
        '/api/user/self/welcome-visit',
        {
          visit_id: currentVisit(sid),
        },
        { skipErrorHandler: true }
      )
      return (
        response.data?.success === true && response.data?.data?.visible === true
      )
    },
  })

  if (!enabled || !data) return null

  return (
    <Dialog
      open={!dismissed}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) useDismissal.setState({ sid })
      }}
      title={t('Notice')}
      showCloseButton={false}
      contentClassName='sm:max-w-md'
      bodyClassName='space-y-2'
      footer={
        <DialogClose render={<Button type='button' variant='outline' />}>
          {t('Close')}
        </DialogClose>
      }
    >
      <p className='bg-muted text-foreground rounded-lg px-4 py-5 text-center text-base font-medium select-text'>
        <WelcomeContact />
      </p>
    </Dialog>
  )
}
