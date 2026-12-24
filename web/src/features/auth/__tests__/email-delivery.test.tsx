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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { Toaster } from '@/components/ui/sonner'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { ForgotPassword } from '../forgot-password'
import { SignUp } from '../sign-up'
import type { SystemStatus } from '../types'

// input-otp 会探测密码管理器是否遮住输入框，jsdom 没有布局命中测试。
Object.defineProperty(document, 'elementFromPoint', {
  configurable: true,
  value: () => null,
})

/** 使用真实的注册路由 ID，让分站注册能够读取路由上下文及邀请参数。 */
async function renderAuthPage(page: typeof SignUp, status: SystemStatus) {
  const client = new QueryClient()
  client.setQueryData(STATUS_QUERY_KEY, status)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '(auth)' })
  const path = page === SignUp ? 'sign-up' : 'forgot-password'
  const child = createRoute({
    getParentRoute: () => auth,
    path,
    component: page,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([child])]),
    history: createMemoryHistory({ initialEntries: [`/${path}`] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
      <Toaster />
    </QueryClientProvider>
  )
  await screen.findByRole('heading', { level: 2 })
}

afterEach(() => {
  vi.unstubAllGlobals()
})

it('hides registration and email delivery when registration is closed', async () => {
  await renderAuthPage(SignUp, {
    register_enabled: false,
    email_verification: true,
    github_oauth: true,
  })
  expect(
    screen.queryByRole('button', { name: 'Send verification code' })
  ).toBeNull()
  expect(screen.queryByRole('button', { name: 'Create account' })).toBeNull()
  expect(screen.queryByRole('button', { name: /GitHub/ })).toBeNull()
  expect(screen.getByRole('link', { name: 'Sign in' })).toBeVisible()
})

it('keeps third-party registration available when password registration is closed', async () => {
  await renderAuthPage(SignUp, {
    register_enabled: true,
    password_register_enabled: false,
    email_verification: true,
    github_oauth: true,
  })
  expect(
    screen.queryByRole('button', { name: 'Send verification code' })
  ).toBeNull()
  expect(screen.queryByRole('button', { name: 'Create account' })).toBeNull()
  expect(screen.getByRole('button', { name: /GitHub/ })).toBeEnabled()
})

/** 同时开启邮箱和第三方注册时，用户无需先发邮件才能同意条款并选择第三方。 */
it('allows OAuth consent before the email challenge', async () => {
  await renderAuthPage(SignUp, {
    register_enabled: true,
    password_register_enabled: true,
    email_verification: true,
    github_oauth: true,
    user_agreement_enabled: true,
  })
  const github = screen.getByRole('button', { name: /GitHub/ })
  expect(github).toBeDisabled()
  await userEvent.setup().click(screen.getByRole('checkbox'))
  expect(github).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Send verification code' })
  ).toBeVisible()
})

it('allows registration without sending mail when email verification is off', async () => {
  await renderAuthPage(SignUp, { email_verification: false })
  expect(
    screen.queryByRole('button', { name: 'Send verification code' })
  ).toBeNull()
  expect(screen.getByRole('button', { name: 'Create account' })).toBeEnabled()
})

it('does not offer a reset email on a direct visit when password login is off', async () => {
  await renderAuthPage(ForgotPassword, { password_login_enabled: false })
  expect(screen.queryByRole('button', { name: 'Send reset email' })).toBeNull()
  expect(screen.getByRole('link', { name: 'Sign in' })).toBeVisible()
})

it('shows a conditional notice and cooldown for an accepted registration email request', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, message: '' },
  })
  await renderAuthPage(SignUp, { email_verification: true })
  await user.type(
    screen.getByRole('combobox', { name: /email/i }),
    'user@example.org'
  )
  await user.click(
    screen.getByRole('button', { name: 'Send verification code' })
  )
  expect(await screen.findByRole('button', { name: /Resend/ })).toBeDisabled()
  expect(
    await screen.findByText(/If this email is available for registration/)
  ).toBeVisible()
})

it('lets existing users request a reset when registration and Turnstile are off', async () => {
  const user = userEvent.setup()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue({ data: { success: true } })
  await renderAuthPage(ForgotPassword, {
    register_enabled: false,
    password_login_enabled: true,
    turnstile_check: false,
  })
  expect(screen.queryByRole('link', { name: 'Sign up' })).toBeNull()
  await user.type(
    screen.getByRole('textbox', { name: /email/i }),
    'user@example.org{Enter}'
  )
  expect(await screen.findByRole('button', { name: /Resend/ })).toBeDisabled()
  expect(await screen.findByText(/If this email is registered/)).toBeVisible()
  expect(get).toHaveBeenCalledExactlyOnceWith('/api/reset_password', {
    params: { email: 'user@example.org', turnstile: '' },
  })
})

it('blocks email and explains a missing site key when Turnstile is enabled', async () => {
  await renderAuthPage(ForgotPassword, {
    turnstile_check: true,
    turnstile_site_key: '',
  })
  expect(
    screen.getByRole('button', { name: 'Send reset email' })
  ).toBeDisabled()
  expect(screen.getByRole('alert')).toHaveTextContent(/Turnstile/)
})

it('waits for a pending Turnstile script after navigating to password recovery', async () => {
  const script = document.createElement('script')
  script.id = 'cf-turnstile'
  document.head.append(script)
  try {
    await renderAuthPage(ForgotPassword, {
      turnstile_check: true,
      turnstile_site_key: 'test-site',
    })
    const send = screen.getByRole('button', { name: 'Send reset email' })
    expect(send).toBeDisabled()
    vi.stubGlobal('turnstile', {
      render: (
        _element: HTMLElement,
        options: { callback: (token: string) => void }
      ) => {
        options.callback('verified')
      },
    })
    act(() => {
      script.dispatchEvent(new Event('load'))
    })
    expect(send).toBeEnabled()
  } finally {
    script.remove()
  }
})

it.each([
  { page: SignUp, name: 'Send verification code', path: '/api/verification' },
  {
    page: ForgotPassword,
    name: 'Send reset email',
    path: '/api/reset_password',
  },
])(
  'requires a fresh Turnstile token for $path after expiry or a failed request',
  async ({ page, name, path }) => {
    const user = userEvent.setup()
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: false } })
    const renderWidget = vi.fn<
      (
        element: HTMLElement,
        options: {
          callback: (token: string) => void
          'expired-callback': () => void
        }
      ) => void
    >()
    vi.stubGlobal('turnstile', { render: renderWidget })
    await renderAuthPage(page, {
      email_verification: true,
      turnstile_check: true,
      turnstile_site_key: 'test-site',
    })
    await user.type(
      screen.getByRole(page === SignUp ? 'combobox' : 'textbox', {
        name: /email/i,
      }),
      'user@example.org'
    )
    const send = screen.getByRole('button', { name })
    expect(send).toBeDisabled()
    const widget = renderWidget.mock.calls[0][1]
    act(() => widget.callback('expired'))
    expect(send).toBeEnabled()
    act(() => widget['expired-callback']())
    expect(send).toBeDisabled()
    act(() => widget.callback('first'))
    await user.click(send)
    await waitFor(() =>
      expect(get).toHaveBeenCalledWith(path, {
        params: { email: 'user@example.org', turnstile: 'first' },
      })
    )
    expect(await screen.findByRole('button', { name })).toBeDisabled()
    const nextWidget = renderWidget.mock.calls[1][1]
    act(() => nextWidget.callback('second'))
    await user.click(send)
    await waitFor(() =>
      expect(get).toHaveBeenLastCalledWith(path, {
        params: { email: 'user@example.org', turnstile: 'second' },
      })
    )
  }
)
