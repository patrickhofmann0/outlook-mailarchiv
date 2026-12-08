import { FormEvent, useCallback, useEffect, useState } from 'react'
import { AdminUser, api } from './api'
import Modal from './Modal'

export default function AdminModal({ meId, onClose }: { meId: number; onClose: () => void }) {
  const [users, setUsers] = useState<AdminUser[]>([])
  const [name, setName] = useState('')
  const [pw, setPw] = useState('')
  const [err, setErr] = useState('')

  const load = useCallback(() => {
    api
      .users()
      .then(setUsers)
      .catch((e) => setErr(e.message))
  }, [])
  useEffect(load, [load])

  async function wrap(fn: () => Promise<unknown>) {
    setErr('')
    try {
      await fn()
      load()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  function create(e: FormEvent) {
    e.preventDefault()
    wrap(async () => {
      await api.createUser(name, pw)
      setName('')
      setPw('')
    })
  }

  return (
    <Modal title="Benutzerverwaltung" onClose={onClose}>
      <div className="space-y-3">
        {users.map((u) => (
          <div
            key={u.id}
            className="flex items-center justify-between gap-2 rounded border border-slate-200 p-2 text-sm dark:border-slate-700"
          >
            <div>
              <div className="font-medium">
                {u.username} {u.is_admin && <span className="text-xs text-blue-600">Admin</span>}
              </div>
              <div className="text-xs text-slate-500">{u.account_count} Konto/Konten</div>
            </div>
            <div className="flex gap-1">
              {u.id !== meId && (
                <button
                  className="btn"
                  onClick={() => {
                    const p = prompt(
                      `Vorläufiges Passwort für ${u.username} (mind. 8 Zeichen). Der Benutzer muss es beim nächsten Login ändern:`,
                    )
                    if (p) wrap(() => api.resetPassword(u.id, p))
                  }}
                >
                  Passwort zurücksetzen
                </button>
              )}
              {u.id !== meId && (
                <button
                  className="btn btn-danger"
                  onClick={() => {
                    if (confirm(`Benutzer ${u.username} samt allen Konten und archivierten E-Mails löschen?`))
                      wrap(() => api.deleteUser(u.id))
                  }}
                >
                  Löschen
                </button>
              )}
            </div>
          </div>
        ))}
        <form onSubmit={create} className="space-y-2 border-t border-slate-200 pt-3 dark:border-slate-700">
          <div className="text-sm font-medium">Neuen Benutzer anlegen</div>
          <input className="input" placeholder="Benutzername" value={name} onChange={(e) => setName(e.target.value)} />
          <input
            className="input"
            type="password"
            placeholder="Passwort (mind. 8 Zeichen)"
            autoComplete="new-password"
            value={pw}
            onChange={(e) => setPw(e.target.value)}
          />
          <button className="btn btn-primary" disabled={!name || !pw}>
            Anlegen
          </button>
        </form>
        {err && <p className="text-sm text-red-600">{err}</p>}
      </div>
    </Modal>
  )
}
