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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, expect, it, onTestFinished, vi } from 'vitest'

import { NotificationPopover } from '@/components/notification-popover'
import { WelcomeContactDialog } from '@/components/welcome-contact'
import { useNotifications } from '@/hooks/use-notifications'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

let client: QueryClient

/** Seed a retail page without a network service, leaving the visit response under test. */
function openPage() {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], { site_mode: 'retail' })
  client.setQueryData(['notice'], {
    success: true,
    data: 'Existing admin notice',
  })
  useAuthStore.getState().auth.setBundle({
    access_token: 'test',
    token_type: 'Bearer',
    access_expires_at: 1,
    user: { id: 23, username: 'test', role: 1 },
    session: {
      sid: 'session',
      current: true,
      login_method: 'password',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 2,
    },
  })
}

/** Use the same archive data and popover as both headers; preserve the original notice alongside the contact. */
function Archive() {
  const notices = useNotifications()
  return (
    <NotificationPopover
      {...notices}
      open
      onOpenChange={notices.setPopoverOpen}
      onTabChange={notices.setActiveTab}
    />
  )
}

afterEach(() => {
  cleanup()
  client?.clear()
  useAuthStore.getState().auth.reset()
})

it('shares one visible visit between the home page and the signed-in layout', async () => {
  openPage()
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { visible: true } } })
  const view = render(
    <QueryClientProvider client={client}>
      <WelcomeContactDialog />
    </QueryClientProvider>
  )
  expect(await screen.findByText(/kele33669901/)).toBeVisible()
  expect(screen.getByRole('dialog')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: /close|关闭/i }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

  view.rerender(
    <QueryClientProvider client={client}>
      <WelcomeContactDialog key='dashboard' />
    </QueryClientProvider>
  )
  expect(screen.queryByText(/kele33669901/)).toBeNull()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(post).toHaveBeenCalledTimes(1)
})

it('keeps the contact and admin notice in the bell when the welcome dialog has expired', async () => {
  // jsdom has no Web Animations API; the real notification scroll area checks it after opening.
  if (!HTMLElement.prototype.getAnimations) {
    Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
      configurable: true,
      value: () => [],
    })
    onTestFinished(() => {
      Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
    })
  }
  openPage()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { visible: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <WelcomeContactDialog />
      <Archive />
    </QueryClientProvider>
  )
  await waitFor(() =>
    expect(client.getQueryData(['welcome-contact-visit', 23, 'session'])).toBe(
      false
    )
  )
  expect(screen.queryByRole('dialog', { name: /notice|通知/i })).toBeNull()
  expect(await screen.findByText(/kele33669901/)).toBeVisible()
  expect(await screen.findByText('Existing admin notice')).toBeVisible()
})
