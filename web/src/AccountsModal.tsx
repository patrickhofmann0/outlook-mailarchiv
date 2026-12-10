import { useEffect, useRef, useState } from 'react'
import { Account, api, ConnectStart, formatDate } from './api'
import FolderPicker from './FolderPicker'
import Modal from './Modal'

export default function AccountsModal({
  accounts,
  clientIdSet,
  onClose,
  onChanged,
}: {
  accounts: Account[]
  clientIdSet: boolean
  onClose: () => void
  onChanged: () => void
}) {
  const [flow, setFlow] = useState<ConnectStart | null>(null)
  const [msg, setMsg] = useState('')
  const [err, setErr] = useState('')
  const [pick, setPick] = useState<{ id: number; email: string } | null>(null)
  const timer = useRef<number | undefined>(undefined)

  useEffect(() => () => window.clearInterval(timer.current), [])

  async function start() {
    setErr('')
    setMsg('')
    try {
      const f = await api.connect()
      setFlow(f)
      window.clearInterval(timer.current)
      timer.current = window.setInterval(async () => {
        try {
          const s = await api.connectStatus(f.flow_id)
          if (s.status === 'pending') return
          window.clearInterval(timer.current)
          setFlow(null)
          if (s.status === 'done') {
            onChanged()
            setPick({ id: s.account_id, email: s.email })
          } else setErr(s.error)
        } catch (e) {
          window.clearInterval(timer.current)
          setFlow(null)
          setErr((e as Error).message)
        }
      }, 3000)
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  async function remove(a: Account) {
    if (!confirm(`Konto ${a.email} und alle ${a.email_count} archivierten E-Mails endgültig aus dem Archiv löschen?`)) return
    try {
      await api.deleteAccount(a.id)
      onChanged()
    } catch (e) {
      setErr((e as Error).message)
    }
  }

  if (pick) {
    return (
      <FolderPicker
        accountId={pick.id}
        email={pick.email}
        onClose={() => {
          setPick(null)
          onChanged()
        }}
        onSaved={() => {
          setPick(null)
          setMsg('Ordnerauswahl gespeichert. Die Synchronisation startet jetzt.')
          onChanged()
        }}
      />
    )
  }

  return (
    <Modal title="Microsoft-Konten" onClose={onClose}>
      {flow ? (
        <div className="space-y-3">
          <p className="text-sm">
            1. Öffne{' '}
            <a className="text-blue-600 underline" href={flow.verification_uri} target="_blank" rel="noreferrer">
              {flow.verification_uri}
            </a>
          </p>
          <p className="text-sm">2. Gib diesen Code ein:</p>
          <div className="flex items-center gap-2">
            <code className="rounded bg-slate-100 px-4 py-2 text-2xl font-bold tracking-widest dark:bg-slate-700">{flow.user_code}</code>
            <button className="btn" onClick={() => navigator.clipboard?.writeText(flow.user_code)}>
              Kopieren
            </button>
          </div>
          <p className="text-sm text-slate-500">
            3. Melde dich an und bestätige den Zugriff (nur Lesen). Dieses Fenster aktualisiert sich automatisch …
          </p>
          <button
            className="btn"
            onClick={() => {
              window.clearInterval(timer.current)
              setFlow(null)
            }}
          >
            Abbrechen
          </button>
        </div>
      ) : (
        <div className="space-y-3">
          {accounts.length === 0 && <p className="text-sm text-slate-500">Noch kein Konto verknüpft.</p>}
          {accounts.map((a) => (
            <div key={a.id} className="flex items-start justify-between gap-2 rounded border border-slate-200 p-2 dark:border-slate-700">
              <div className="min-w-0 text-sm">
                <div className="truncate font-medium">{a.email}</div>
                <div className="text-xs text-slate-500">
                  {a.email_count.toLocaleString('de-DE')} E-Mails · letzter Sync:{' '}
                  {a.last_sync_at ? formatDate(a.last_sync_at, true) : 'noch nie'}
                </div>
                {!a.setup_done && (
                  <div className="text-xs text-amber-600">⚙ Ordnerauswahl ausstehend – es wird noch nichts synchronisiert</div>
                )}
                {a.last_error && <div className="text-xs text-red-600">{a.last_error}</div>}
              </div>
              <div className="flex shrink-0 flex-col gap-1">
                <button className={`btn ${a.setup_done ? '' : 'btn-primary'}`} onClick={() => setPick({ id: a.id, email: a.email })}>
                  Ordner
                </button>
                <button className="btn btn-danger" onClick={() => remove(a)}>
                  Entfernen
                </button>
              </div>
            </div>
          ))}
          {!clientIdSet && (
            <p className="rounded bg-amber-100 p-2 text-sm text-amber-900">
              Es ist keine CLIENT_ID konfiguriert. Siehe README („Microsoft-App registrieren“).
            </p>
          )}
          {msg && <p className="text-sm text-green-600">{msg}</p>}
          {err && <p className="text-sm text-red-600">{err}</p>}
          <button className="btn btn-primary" disabled={!clientIdSet} onClick={start}>
            + Microsoft-Konto hinzufügen
          </button>
        </div>
      )}
    </Modal>
  )
}
