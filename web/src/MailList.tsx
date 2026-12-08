import { EmailList, formatDate } from './api'

function Snippet({ s }: { s: string }) {
  const parts = s.replace(/\s+/g, ' ').split(/(\x01[^\x02]*\x02)/)
  return (
    <>
      {parts.map((p, i) =>
        p.startsWith('\x01') ? (
          <mark key={i} className="rounded bg-yellow-200 px-0.5 text-inherit dark:bg-yellow-700/60">
            {p.slice(1, -1)}
          </mark>
        ) : (
          <span key={i}>{p}</span>
        ),
      )}
    </>
  )
}

export default function MailList({
  data,
  loading,
  selected,
  onSelect,
  onPage,
}: {
  data: EmailList | null
  loading: boolean
  selected: number | null
  onSelect: (id: number) => void
  onPage: (p: number) => void
}) {
  if (!data) return <div className="p-4 text-slate-500">Lade …</div>
  const pages = Math.max(1, Math.ceil(data.total / data.page_size))
  return (
    <div className="flex h-full flex-col">
      <div className="min-h-0 flex-1 overflow-auto">
        {data.items.length === 0 && <div className="p-4 text-slate-500">{loading ? 'Lade …' : 'Keine E-Mails gefunden.'}</div>}
        {data.items.map((m) => (
          <button
            key={m.id}
            onClick={() => onSelect(m.id)}
            className={`block w-full border-b border-slate-200 px-3 py-2 text-left dark:border-slate-700 ${
              selected === m.id ? 'bg-blue-50 dark:bg-blue-950' : 'hover:bg-slate-50 dark:hover:bg-slate-800'
            } ${m.deleted_in_source ? 'opacity-70' : ''}`}
          >
            <div className="flex items-baseline justify-between gap-2">
              <span className="truncate text-sm font-semibold">{m.from_name || m.from_addr || '(Unbekannt)'}</span>
              <span className="shrink-0 text-xs text-slate-500">{formatDate(m.date)}</span>
            </div>
            <div className="truncate text-sm">
              {m.has_attachments && '📎 '}
              {m.subject || '(Kein Betreff)'}
            </div>
            <div className="line-clamp-2 text-xs text-slate-500 dark:text-slate-400">
              <Snippet s={m.snippet} />
            </div>
            <div className="mt-0.5 flex gap-1 text-[10px] text-slate-500">
              <span className="rounded bg-slate-200 px-1 dark:bg-slate-700">{m.folder}</span>
              {m.deleted_in_source && <span className="rounded bg-amber-200 px-1 text-amber-900">gelöscht</span>}
            </div>
          </button>
        ))}
      </div>
      <div className="flex items-center justify-between border-t border-slate-200 px-3 py-2 text-sm dark:border-slate-700">
        <button className="btn" disabled={data.page <= 1} onClick={() => onPage(data.page - 1)}>
          ‹
        </button>
        <span className="text-slate-500">
          {data.total.toLocaleString('de-DE')} Treffer · Seite {data.page}/{pages}
        </span>
        <button className="btn" disabled={data.page >= pages} onClick={() => onPage(data.page + 1)}>
          ›
        </button>
      </div>
    </div>
  )
}
