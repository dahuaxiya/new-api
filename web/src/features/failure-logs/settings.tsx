import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'

export type Policy = {
  failures: boolean
  failure_key: number
  session: string
  session_key: number
}

/** Edit a local draft. Closing the dialog discards changes that were never applied. */
export function Settings(props: { initial: Policy; onSaved: () => void }) {
  const { t } = useTranslation()
  const [policy, setPolicy] = useState(props.initial)
  const [sessionOn, setSessionOn] = useState(Boolean(policy.session))
  const [saving, setSaving] = useState(false)
  /** Saving waits for the server to install the new policy before reporting success. */
  async function save() {
    setSaving(true)
    try {
      await api.put('/api/log/capture', {
        ...policy,
        session: sessionOn ? policy.session : '',
        session_key: sessionOn ? policy.session_key : 0,
      })
      props.onSaved()
      toast.success(t('Capture settings applied'))
    } catch (error) {
      handleServerError(error, t('Could not apply capture settings'))
    } finally {
      setSaving(false)
    }
  }
  return (
    <fieldset disabled={saving} className='space-y-3 rounded-lg border p-3'>
      <label className='flex items-center justify-between gap-3'>
        {t('Save failed requests')}
        <Switch
          checked={policy.failures}
          onCheckedChange={(failures) => setPolicy({ ...policy, failures })}
        />
      </label>
      {policy.failures && (
        <label className='block text-sm'>
          {t('Key number (empty for all keys)')}
          <Input
            type='number'
            min={1}
            value={policy.failure_key || ''}
            onChange={(e) =>
              setPolicy({ ...policy, failure_key: Number(e.target.value) })
            }
          />
        </label>
      )}
      <label className='flex items-center justify-between gap-3'>
        {t('Save requests and responses for a session')}
        <Switch checked={sessionOn} onCheckedChange={setSessionOn} />
      </label>
      {sessionOn && (
        <div className='grid gap-2 sm:grid-cols-[1fr_2fr]'>
          <label>
            {t('API key number')}
            <Input
              type='number'
              min={1}
              value={policy.session_key || ''}
              onChange={(e) =>
                setPolicy({
                  ...policy,
                  session_key: Number(e.target.value),
                })
              }
            />
          </label>
          <label>
            {t('Session ID')}
            <Input
              value={policy.session}
              maxLength={128}
              onChange={(e) =>
                setPolicy({ ...policy, session: e.target.value })
              }
            />
          </label>
        </div>
      )}
      <Button
        size='sm'
        disabled={
          saving ||
          policy.failure_key < 0 ||
          (sessionOn && (!policy.session.trim() || policy.session_key <= 0))
        }
        onClick={() => void save()}
      >
        {t('Apply settings')}
      </Button>
    </fieldset>
  )
}
