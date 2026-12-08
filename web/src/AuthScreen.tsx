import { FormEvent, useState } from 'react'
import { api, SessionInfo } from './api'

export default function AuthScreen({ info, onDone }: { info: SessionInfo; onDone: () => void }) {
  const setup = info.setup_required
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [key, setKey] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setErr('')
    try {
      if (setup) await api.setup(username, password, key)
      else await api.login(username, password)
      onDone()
    } catch (ex) {
      setErr((ex as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex h-full items-center justify-center bg-slate-100 p-4 dark:bg-slate-950">
      <form onSubmit={submit} className="w-full max-w-sm space-y-4 rounded-lg bg-white p-6 shadow dark:bg-slate-800">
        <h1 className="text-xl font-semibold">Mailarchiv</h1>
        {setup && (
          <p className="text-sm text-slate-600 dark:text-slate-300">
            Ersteinrichtung: Lege den Administrator an. Dieser Benutzer verwaltet weitere Benutzer.
          </p>
        )}
        <input
          className="input"
          placeholder="Benutzername"
          autoFocus
          autoComplete="username"
          value={username}
          onChange={(e) => setUsername(e.target.value)}
        />
        <input
          className="input"
          type="password"
          placeholder={setup ? 'Passwort (mind. 8 Zeichen)' : 'Passwort'}
          autoComplete={setup ? 'new-password' : 'current-password'}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
        {setup && info.setup_key_required && (
          <input
            className="input"
            type="password"
            placeholder="Einrichtungsschlüssel (ADMIN_PASSWORD)"
            value={key}
            onChange={(e) => setKey(e.target.value)}
          />
        )}
        {err && <p className="text-sm text-red-600">{err}</p>}
        <button className="btn btn-primary w-full" disabled={busy || !username || !password}>
          {setup ? 'Administrator anlegen' : 'Anmelden'}
        </button>
      </form>
    </div>
  )
}
