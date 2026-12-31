import { create } from 'zustand'

import { retailOrigin } from '@/lib/retail-search'

import { useAuthStore, type AuthUser } from './auth-store'

export const analyticsProviders = ['umami', 'baidu', 'rum', 'ga4'] as const
export type AnalyticsProvider = (typeof analyticsProviders)[number]

// 登录和注册表单允许匿名 PV，但不得关联账号，RUM 还需暂停该页面的性能和交互采集。
export const analyticsAuthRoute =
  /^\/(?:sign-in|sign-up|login|register)(?:\/|$)/i
const preferencePrefix = 'luobo:analytics:link:v1:'

// 只在正式零售站关联。默认开启属于产品配置，不写入任何表示用户已同意的记录。
export const useRetailAnalytics = create(() => ({
  retailSite: false,
  revision: 0,
}))

/** 通知本页和其他标签页重新读取选择，不在事件或状态里复制账号、凭据。 */
function refreshPreferences(): void {
  useRetailAnalytics.setState((state) => ({ revision: state.revision + 1 }))
}

if (typeof window !== 'undefined' && location.origin === retailOrigin) {
  window.addEventListener('storage', (event) => {
    if (event.key === null || event.key.startsWith(preferencePrefix)) {
      refreshPreferences()
    }
  })
}

/**
 * 只保存用户主动关闭的服务。存储不可用或读到未知值时保持匿名。
 * @param account 本站账号编号，仅用于分隔同一设备上的偏好。
 * @param provider 接收访问标识的统计服务。
 * @return 当前浏览器是否允许该账号关联这家服务，发送时还需检查登录状态和 DNT。
 */
export function isAccountLinkEnabled(
  account: number,
  provider: AnalyticsProvider
): boolean {
  try {
    return (
      localStorage.getItem(`${preferencePrefix + account}:${provider}`) === null
    )
  } catch {
    return false
  }
}

/**
 * 仅接受普通账号名。邮箱、手机号、长数字和密钥形态的用户名不外发。
 * @param username 当前账号的登录名，不回退到昵称或邮箱。
 * @return 允许用作统计标识的用户名。
 */
export function shareableUsername(username: string): boolean {
  return (
    typeof username === 'string' &&
    /^[\p{L}\p{N}_.-]{1,20}$/u.test(username) &&
    /\p{L}/u.test(username) &&
    !/^(?:sk-|pk-|key-|bearer|ghp_|eyJ)/i.test(username) &&
    !/\d{7}/.test(username.replaceAll(/[._-]/g, ''))
  )
}

/**
 * 开启偏好与实际发送都要校验当前会话。过期标签页不能为下次登录预先开启关联。
 * @return 已完成登录恢复且站点允许关联的当前用户，不能使用缓存的个人资料替代。
 */
function activeAnalyticsUser(): AuthUser | undefined {
  const { user, session, accessToken, accessExpiresAt, bootstrapState } =
    useAuthStore.getState().auth
  const now = Date.now() / 1000
  if (
    location.origin !== retailOrigin ||
    navigator.doNotTrack === '1' ||
    !useRetailAnalytics.getState().retailSite ||
    bootstrapState !== 'complete' ||
    !accessToken ||
    !accessExpiresAt ||
    accessExpiresAt <= now ||
    !session?.current ||
    !(session.expires_at > now) ||
    !user ||
    !Number.isSafeInteger(user.id) ||
    user.id < 1
  ) {
    return
  }
  return user
}

/**
 * 仅在发送时从当前登录状态派生标识，禁止从 SDK 载荷、缓存的用户资料或地址栏取值。
 * @param provider 每个接收方单独判断。Google 仅使用站内数字编号，不能用可识别个人的用户名。
 * @return 会话有效且该服务未关闭时的标识，否则不附加任何身份字段。
 */
export function analyticsIdentity(
  provider: AnalyticsProvider
): string | undefined {
  const user = activeAnalyticsUser()
  if (!user || !isAccountLinkEnabled(user.id, provider)) return
  if (provider === 'ga4') return String(user.id)
  if (shareableUsername(user.username)) return user.username
}

/**
 * 只保存单个平台的关闭偏好。会话过期时仍可关闭关联，不影响匿名统计。
 * @param account 打开设置时的账号，切换后不能修改另一个账号的偏好。
 * @param provider 用户操作的服务。
 * @param enabled 此次明确选择。
 * @return 写入并回读成功才更新界面。
 */
export function setAccountLinkEnabled(
  account: number,
  provider: AnalyticsProvider,
  enabled: boolean
): boolean {
  const { user } = useAuthStore.getState().auth
  if (location.origin !== retailOrigin || user?.id !== account) return false
  if (
    enabled &&
    (!activeAnalyticsUser() ||
      (provider !== 'ga4' && !shareableUsername(user.username)))
  ) {
    return false
  }

  try {
    const key = `${preferencePrefix + account}:${provider}`
    // 关闭必须落盘，否则下一次恢复登录时会再次使用默认值。
    if (enabled) localStorage.removeItem(key)
    else localStorage.setItem(key, '0')
    refreshPreferences()
    return isAccountLinkEnabled(account, provider) === enabled
  } catch {
    return false
  }
}
