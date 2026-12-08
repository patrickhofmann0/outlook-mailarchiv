import { useCallback, useEffect, useRef, useState } from 'react'
import { Account, api, EmailList, Folder, formatDate, SessionInfo, SyncStatus } from './api'
import AccountsModal from './AccountsModal'
import AdminModal from './AdminModal'
import AuthScreen from './AuthScreen'
import MailList from './MailList'
import MailView from './MailView'
import PasswordModal from './PasswordModal'

export default function App() {
  const [info, setInfo] = useState<SessionInfo | null>(null)
  const loadSession = useCallback(() => {
    api
      .session()
      .then(setInfo)
      .catch(() => setInfo(null))
  }, [])
  useEffect(loadSession, [loadSession])

  if (!info) return <div className="p-6 text-slate-500">Lade …</div>
  if (!info.user) return <AuthScreen info={info} onDone={loadSession} />
  const logout = async () => {
    await api.logout()
    loadSession()
  }
  if (info.user.must_change_password) {
    return (
      <div className="h-full bg-slate-100 dark:bg-slate-950">
        <PasswordModal onClose={() => {}} forced={{ resetAt: info.user.reset_by_admin_at, onChanged: loadSession, onLogout: logout }} />
      </div>
    )
  }
  return <Main info={info} onLogout={logout} />
}

function Main({ info, onLogout }: { info: SessionInfo; onLogout: () => void }) {
  const user = info.user!
  const [accounts, setAccounts] = useState<Account[]>([])
  const [folders, setFolders] = useState<Folder[]>([])
  const [account, setAccount] = useState(0)
  const [folder, setFolder] = useState('')
  const [deleted, setDeleted] = useState('')
  const [input, setInput] = useState('')
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const [data, setData] = useState<EmailList | null>(null)
  const [loading, setLoading] = useState(false)
  const [selected, setSelected] = useState<number | null>(null)
  const [modal, setModal] = useState<'accounts' | 'admin' | 'password' | null>(null)
  const [sync, setSync] = useState<SyncStatus | null>(null)
  const [error, setError] = useState('')
  const [sidebar, setSidebar] = useState(false)
  const reqId = useRef(0)

  const loadAccounts = useCallback(() => {
    api
      .accounts()
      .then(setAccounts)
      .catch(() => {})
  }, [])
  const loadFolders = useCallback(() => {
    api
      .folders(account)
      .then(setFolders)
      .catch(() => {})
  }, [account])
  const loadList = useCallback(() => {
    const id = ++reqId.current
    setLoading(true)
    api
      .emails({ q, account, folder, page, deleted })
      .then((d) => {
        if (id === reqId.current) {
          setData(d)
          setError('')
        }
      })
      .catch((e) => {
        if (id === reqId.current) {
          setError(e.message)
          setData({ items: [], total: 0, page: 1, page_size: 50 })
        }
      })
      .finally(() => {
        if (id === reqId.current) setLoading(false)
      })
  }, [q, account, folder, page, deleted])

  useEffect(loadAccounts, [loadAccounts])
  useEffect(loadFolders, [loadFolders])
  useEffect(loadList, [loadList])

  // Poll sync status; refresh data when a run finishes.
  const wasSyncing = useRef(false)
  useEffect(() => {
    let stop = false
    const tick = async () => {
      try {
        const s = await api.status()
        if (stop) return
        setSync(s)
        if (wasSyncing.current && !s.syncing) {
          loadAccounts()
          loadFolders()
          loadList()
        }
        wasSyncing.current = s.syncing
      } catch {
        /* ignore */
      }
    }
    tick()
    const t = window.setInterval(tick, 5000)
    return () => {
      stop = true
      window.clearInterval(t)
    }
  }, [loadAccounts, loadFolders, loadList])

  useEffect(() => {
    const t = window.setTimeout(() => {
      setQ(input.trim())
      setPage(1)
    }, 300)
    return () => window.clearTimeout(t)
  }, [input])

  function pickAccount(id: number) {
    setAccount(id)
    setFolder('')
    setPage(1)
    setSidebar(false)
  }
  function pickFolder(f: string) {
    setFolder(f)
    setPage(1)
    setSidebar(false)
  }

  const sideBtn = (active: boolean) =>
    `flex w-full items-center justify-between rounded px-2 py-1 text-left text-sm ${active ? 'bg-blue-100 font-medium dark:bg-blue-900/50' : 'hover:bg-slate-200 dark:hover:bg-slate-800'}`
  const total = accounts.reduce((n, a) => n + a.email_count, 0)

  return (
    <div className="flex h-full flex-col">
      <header className="flex items-center gap-2 border-b border-slate-200 bg-white px-3 py-2 dark:border-slate-700 dark:bg-slate-900">
        <button className="btn md:hidden" onClick={() => setSidebar(!sidebar)} aria-label="Menü">
          ☰
        </button>
        <span className="hidden font-semibold sm:inline">📬 Mailarchiv</span>
        <input
          className="input max-w-xl flex-1"
          placeholder="Suchen … (Teilwörter, „exakte Phrase“)"
          value={input}
          onChange={(e) => setInput(e.target.value)}
        />
        <div className="ml-auto flex items-center gap-2">
          {sync?.syncing && (
            <span className="hidden text-xs text-slate-500 lg:inline" title={sync.folder}>
              Synchronisiere {sync.account} … ({sync.new} neu)
            </span>
          )}
          <button
            className="btn"
            onClick={() =>
              api
                .syncNow()
                .then(() => setSync({ syncing: true, account: '', folder: '', new: 0 }))
                .catch((e) => setError(e.message))
            }
            disabled={sync?.syncing}
            title="Jetzt synchronisieren"
          >
            ⟳
          </button>
          <div className="group relative">
            <button className="btn">{user.username} ▾</button>
            <div className="absolute right-0 z-40 hidden min-w-44 rounded-md border border-slate-200 bg-white py-1 shadow-lg group-focus-within:block group-hover:block dark:border-slate-700 dark:bg-slate-800">
              {user.reset_by_admin_at > 0 && (
                <div className="border-b border-slate-200 px-3 py-1.5 text-xs text-amber-700 dark:border-slate-700 dark:text-amber-300">
                  Passwort zuletzt vom Admin zurückgesetzt: {formatDate(user.reset_by_admin_at, true)}
                </div>
              )}
              <button
                className="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-100 dark:hover:bg-slate-700"
                onClick={() => setModal('password')}
              >
                Passwort ändern
              </button>
              {user.is_admin && (
                <button
                  className="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-100 dark:hover:bg-slate-700"
                  onClick={() => setModal('admin')}
                >
                  Benutzerverwaltung
                </button>
              )}
              <button className="block w-full px-3 py-1.5 text-left text-sm hover:bg-slate-100 dark:hover:bg-slate-700" onClick={onLogout}>
                Abmelden
              </button>
            </div>
          </div>
        </div>
      </header>

      <div className="relative flex min-h-0 flex-1">
        <aside
          className={`${sidebar ? 'block' : 'hidden'} absolute inset-y-0 left-0 z-30 w-64 shrink-0 overflow-auto border-r border-slate-200 bg-slate-50 p-3 md:static md:block dark:border-slate-700 dark:bg-slate-950`}
        >
          <div className="mb-1 flex items-center justify-between text-xs font-semibold uppercase text-slate-500">
            Konten
            <button className="normal-case text-blue-600 hover:underline" onClick={() => setModal('accounts')}>
              verwalten
            </button>
          </div>
          <button className={sideBtn(account === 0)} onClick={() => pickAccount(0)}>
            <span>Alle Konten</span>
            <span className="text-xs text-slate-500">{total.toLocaleString('de-DE')}</span>
          </button>
          {accounts.map((a) => (
            <button
              key={a.id}
              className={sideBtn(account === a.id)}
              onClick={() => pickAccount(a.id)}
              title={a.last_error || (!a.setup_done ? 'Ordnerauswahl ausstehend' : a.email)}
            >
              <span className="truncate">
                {a.last_error ? '⚠ ' : !a.setup_done ? '⚙ ' : ''}
                {a.email}
              </span>
              <span className="ml-1 text-xs text-slate-500">{a.email_count.toLocaleString('de-DE')}</span>
            </button>
          ))}
          <button className="btn mt-2 w-full" onClick={() => setModal('accounts')}>
            + Konto hinzufügen
          </button>

          <div className="mb-1 mt-5 text-xs font-semibold uppercase text-slate-500">Ordner</div>
          <button className={sideBtn(folder === '')} onClick={() => pickFolder('')}>
            <span>Alle Ordner</span>
          </button>
          {folders.map((f) => (
            <button key={f.name} className={sideBtn(folder === f.name)} onClick={() => pickFolder(f.name)} title={f.name}>
              <span className="truncate">{f.name}</span>
              <span className="ml-1 text-xs text-slate-500">{f.count.toLocaleString('de-DE')}</span>
            </button>
          ))}

          <div className="mb-1 mt-5 text-xs font-semibold uppercase text-slate-500">Gelöschte Mails</div>
          <select
            className="input"
            value={deleted}
            onChange={(e) => {
              setDeleted(e.target.value)
              setPage(1)
            }}
          >
            <option value="">Alle anzeigen</option>
            <option value="hide">Ausblenden</option>
            <option value="only">Nur im Postfach gelöschte</option>
          </select>
        </aside>

        <section
          className={`${selected ? 'hidden md:block' : 'block'} w-full shrink-0 border-r border-slate-200 md:w-96 dark:border-slate-700`}
        >
          {error && <div className="p-2 text-sm text-red-600">{error}</div>}
          <MailList data={data} loading={loading} selected={selected} onSelect={setSelected} onPage={setPage} />
        </section>

        <main className={`${selected ? 'block' : 'hidden md:block'} min-w-0 flex-1`}>
          {selected ? (
            <MailView id={selected} onBack={() => setSelected(null)} />
          ) : (
            <div className="flex h-full items-center justify-center text-slate-400">
              {accounts.length === 0 ? 'Verknüpfe zuerst ein Microsoft-Konto.' : 'Wähle eine E-Mail aus.'}
            </div>
          )}
        </main>
      </div>

      {modal === 'accounts' && (
        <AccountsModal
          accounts={accounts}
          clientIdSet={info.client_id_set}
          onClose={() => setModal(null)}
          onChanged={() => {
            loadAccounts()
            loadFolders()
            loadList()
          }}
        />
      )}
      {modal === 'admin' && <AdminModal meId={user.id} onClose={() => setModal(null)} />}
      {modal === 'password' && <PasswordModal onClose={() => setModal(null)} />}
    </div>
  )
}
