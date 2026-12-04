import { createFileRoute, redirect } from '@tanstack/react-router'

import { FailureLogs } from '@/features/failure-logs'
import { ROLE } from '@/lib/roles'
import { statusQueryOptions } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/failure-logs')({
  beforeLoad: async ({ context }) => {
    const user = useAuthStore.getState().auth.user
    if (!user || user.role < ROLE.ADMIN) throw redirect({ to: '/403' })
    const status = await context.queryClient.fetchQuery(statusQueryOptions)
    if (status?.site_mode !== 'retail') throw redirect({ to: '/403' })
  },
  component: FailureLogs,
})
