import { useEffect, useMemo, useRef, useState } from 'react'
import { api, FolderNode } from './api'
import Modal from './Modal'

type Sel = Record<string, boolean>

function Check({ state, disabled, onChange }: { state: 'on' | 'off' | 'some'; disabled?: boolean; onChange: () => void }) {
  const ref = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = state === 'some'
  }, [state])
  return <input ref={ref} type="checkbox" className="h-4 w-4" disabled={disabled} checked={state === 'on'} onChange={onChange} />
}

export default function FolderPicker({
  accountId,
  email,
  onClose,
  onSaved,
}: {
  accountId: number
  email: string
  onClose: () => void
  onSaved: () => void
}) {
  const [folders, setFolders] = useState<FolderNode[] | null>(null)
  const [sel, setSel] = useState<Sel>({})
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({})
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [setupDone, setSetupDone] = useState(true)

  function apply(tree: { setup_done: boolean; folders: FolderNode[] }, keep?: Sel) {
    const s: Sel = {}
    for (const f of tree.folders) if (!f.system) s[f.graph_id] = keep && f.graph_id in keep ? keep[f.graph_id] : f.selected
    setFolders(tree.folders)
    setSel(s)
    setSetupDone(tree.setup_done)
  }

  useEffect(() => {
    api
      .accountFolders(accountId)
      .then((t) => apply(t))
      .catch((e) => setErr(e.message))
  }, [accountId])

  const children = useMemo(() => {
    const m: Record<string, FolderNode[]> = {}
    const ids = new Set((folders ?? []).map((f) => f.graph_id))
    for (const f of folders ?? []) {
      const p = ids.has(f.parent_id) ? f.parent_id : ''
      ;(m[p] ??= []).push(f)
    }
    return m
  }, [folders])

  const descendants = (id: string): FolderNode[] => (children[id] ?? []).flatMap((c) => [c, ...descendants(c.graph_id)])

  function stateOf(f: FolderNode): 'on' | 'off' | 'some' {
    const all = [f, ...descendants(f.graph_id)].filter((x) => !x.system)
    if (all.length === 0) return 'off'
    const on = all.filter((x) => sel[x.graph_id]).length
    return on === 0 ? 'off' : on === all.length ? 'on' : 'some'
  }

  function toggle(f: FolderNode) {
    const group = [f, ...descendants(f.graph_id)].filter((x) => !x.system)
    const hasChildren = group.length > 1
    const value = hasChildren ? stateOf(f) !== 'on' : !sel[f.graph_id]
    const next = { ...sel }
    for (const x of hasChildren ? group : [f]) next[x.graph_id] = value
    setSel(next)
  }

  function setAll(v: boolean) {
    const next: Sel = {}
    for (const k of Object.keys(sel)) next[k] = v
    setSel(next)
  }

  async function refresh() {
    setErr('')
    setBusy(true)
    try {
      apply(await api.refreshFolders(accountId), sel)
    } catch (e) {
      setErr((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  async function save() {
    setErr('')
    setBusy(true)
    try {
      await api.saveFolders(accountId, sel)
      onSaved()
    } catch (e) {
      setErr((e as Error).message)
      setBusy(false)
    }
  }

  function render(f: FolderNode, depth: number) {
    const kids = children[f.graph_id] ?? []
    const open = !collapsed[f.graph_id]
    return (
      <div key={f.graph_id}>
        <div
          className="flex items-center gap-1 rounded px-1 py-0.5 hover:bg-slate-100 dark:hover:bg-slate-700"
          style={{ paddingLeft: depth * 18 + 4 }}
        >
          <button
            className={`w-4 text-xs text-slate-500 ${kids.length ? '' : 'invisible'}`}
            onClick={() => setCollapsed({ ...collapsed, [f.graph_id]: open })}
            aria-label="Auf-/Zuklappen"
          >
            {open ? '▾' : '▸'}
          </button>
          <label
            className={`flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-sm ${f.system ? 'cursor-not-allowed opacity-50' : ''}`}
          >
            <Check state={f.system ? 'off' : stateOf(f)} disabled={f.system} onChange={() => toggle(f)} />
            <span className="truncate">{f.display_name}</span>
            {f.system && <span className="shrink-0 text-xs text-slate-500">ausgeschlossen</span>}
            {!f.system && f.count > 0 && !sel[f.graph_id] && (
              <span className="shrink-0 text-xs text-amber-600">nicht mehr synchronisiert</span>
            )}
          </label>
          {f.count > 0 && <span className="shrink-0 text-xs text-slate-500">{f.count.toLocaleString('de-DE')}</span>}
        </div>
        {open && kids.map((k) => render(k, depth + 1))}
      </div>
    )
  }

  return (
    <Modal title={`Ordner synchronisieren – ${email}`} onClose={onClose}>
      <div className="space-y-3">
        {!setupDone && (
          <p className="text-sm text-slate-600 dark:text-slate-300">
            Wähle die Ordner, die archiviert werden sollen. Es wird erst nach dem Speichern synchronisiert.
          </p>
        )}
        <p className="text-xs text-slate-500">
          Spam, Gelöschte Elemente, Entwürfe und Postausgang werden nie synchronisiert. Neue Ordner übernehmen die Einstellung ihres
          übergeordneten Ordners. Bereits archivierte Mails bleiben auch bei abgewählten Ordnern erhalten.
        </p>
        {!folders && !err && <p className="text-sm text-slate-500">Lade Ordner aus dem Postfach …</p>}
        {folders && (
          <>
            <div className="flex gap-2">
              <button className="btn" onClick={() => setAll(true)}>
                Alle
              </button>
              <button className="btn" onClick={() => setAll(false)}>
                Keine
              </button>
              <button className="btn" onClick={refresh} disabled={busy} title="Ordnerliste neu aus dem Postfach laden">
                ⟳ Aktualisieren
              </button>
            </div>
            <div className="max-h-[50vh] overflow-auto rounded border border-slate-200 p-1 dark:border-slate-700">
              {(children[''] ?? []).map((f) => render(f, 0))}
              {folders.length === 0 && <p className="p-2 text-sm text-slate-500">Keine Ordner gefunden.</p>}
            </div>
          </>
        )}
        {err && <p className="text-sm text-red-600">{err}</p>}
        <div className="flex justify-end gap-2">
          <button className="btn" onClick={onClose}>
            Abbrechen
          </button>
          <button className="btn btn-primary" onClick={save} disabled={busy || !folders}>
            Speichern &amp; synchronisieren
          </button>
        </div>
      </div>
    </Modal>
  )
}
