import { FormEvent, useState } from 'react'
import { api, formatDate } from './api'
import Modal from './Modal'

interface Props {
  onClose: () => void
  /** Set when the user has to choose a new password before using the app. */
  forced?: { resetAt: number; onChanged: () => void; onLogout: () => void }
}

export default function PasswordModal({ onClose, forced }: Props) {
  const [oldPw, setOld] = useState('')
  const [newPw, setNew] = useState('')
  const [msg, setMsg] = useState('')
  const [err, setErr] = useState('')

  async function submit(e: FormEvent) {
    e.preventDefault()
    setErr('')
    try {
      await api.changePassword(oldPw, newPw)
      setOld('')
      setNew('')
      if (forced) forced.onChanged()
      else setMsg('Passwort geändert. Alle anderen Sitzungen wurden abgemeldet.')
    } catch (ex) {
      setErr((ex as Error).message)
    }
  }

  return (
    <Modal title={forced ? 'Neues Passwort festlegen' : 'Passwort ändern'} onClose={onClose} closable={!forced}>
      <form onSubmit={submit} className="space-y-3">
        {forced && (
          <p className="rounded bg-amber-100 p-2 text-sm text-amber-900">
            {forced.resetAt > 0
              ? `Dein Passwort wurde am ${formatDate(forced.resetAt, true)} vom Administrator zurückgesetzt. `
              : 'Dein Konto wurde vom Administrator angelegt. '}
            Bitte lege jetzt ein eigenes Passwort fest (das bisherige ist dem Administrator bekannt).
          </p>
        )}
        <input
          className="input"
          type="password"
          placeholder={forced ? 'Vorläufiges Passwort' : 'Aktuelles Passwort'}
          autoComplete="current-password"
          value={oldPw}
          onChange={(e) => setOld(e.target.value)}
        />
        <input
          className="input"
          type="password"
          placeholder="Neues Passwort (mind. 8 Zeichen)"
          autoComplete="new-password"
          value={newPw}
          onChange={(e) => setNew(e.target.value)}
        />
        {msg && <p className="text-sm text-green-600">{msg}</p>}
        {err && <p className="text-sm text-red-600">{err}</p>}
        <div className="flex gap-2">
          <button className="btn btn-primary" disabled={!oldPw || !newPw}>
            Speichern
          </button>
          {forced && (
            <button type="button" className="btn" onClick={forced.onLogout}>
              Abmelden
            </button>
          )}
        </div>
      </form>
    </Modal>
  )
}
