import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { Settings } from '../settings'

// A server may still return the old restriction. Applying an ID-only draft must not silently send it back.
test('applies a session ID without a session key and preserves the independent failure filter', async () => {
  const old = {
    failures: true,
    failure_key: 9,
    session: 'older',
    session_key: 7,
  }
  const put = vi.spyOn(api, 'put').mockResolvedValue({ data: {} })
  const saved = vi.fn()
  render(<Settings initial={old} onSaved={saved} />)
  expect(screen.getAllByRole('spinbutton')).toHaveLength(1)
  const id = screen.getByRole('textbox')
  const apply = screen.getByRole('button', { name: 'Apply settings' })
  fireEvent.change(id, { target: { value: ' ' } })
  expect(apply).toBeDisabled()
  fireEvent.change(id, { target: { value: ' session-b ' } })
  fireEvent.click(apply)
  await waitFor(() => expect(saved).toHaveBeenCalledOnce())
  expect(put).toHaveBeenCalledWith('/api/log/capture', {
    failures: true,
    failure_key: 9,
    session: 'session-b',
  })
})
