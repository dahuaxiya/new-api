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

import { useStatus } from '@/hooks/use-status'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

export const welcomeWeChat = 'kele33669901'
let documentVisit: { session: string; id: string } | undefined

/** Share the same visit across SPA routes and request retries; a fresh login starts another visit. */
function currentVisit(session: string) {
  if (documentVisit?.session !== session) {
    documentVisit = { session, id: crypto.randomUUID() }
  }
  return documentVisit.id
}

/** Render the same selectable contact text in the banner and the permanent notification. */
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

/** Ask the server once per login and document, after the retail account has been identified. */
export function WelcomeContactBanner({ home = false }: { home?: boolean }) {
  const userID = useAuthStore((s) => s.auth.user?.id)
  const sid = useAuthStore((s) => s.auth.session?.sid)
  const { status } = useStatus()
  const enabled = status?.site_mode === 'retail' && !!userID && !!sid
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
    <aside className={home ? 'mt-20 shrink-0' : 'shrink-0'}>
      <p className='border-border bg-muted text-foreground border-b px-4 py-2 text-center text-sm select-text'>
        <WelcomeContact />
      </p>
    </aside>
  )
}
