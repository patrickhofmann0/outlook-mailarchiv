import { useEffect, useMemo, useState } from 'react'
import { api, EmailDetail, formatDate, formatSize } from './api'

function buildDoc(html: string, remote: boolean): string {
  const img = remote ? 'data: https: http:' : 'data:'
  return `<!doctype html><html><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${img}; style-src 'unsafe-inline'">
<style>html{background:#fff;color:#111}body{font-family:system-ui,sans-serif;font-size:14px;margin:12px;word-wrap:break-word}img{max-width:100%;height:auto}</style>
</head><body>${html}</body></html>`
}

export default function MailView({ id, onBack }: { id: number; onBack: () => void }) {
  const [mail, setMail] = useState<EmailDetail | null>(null)
  const [err, setErr] = useState('')
  const [mode, setMode] = useState<'html' | 'text'>('html')
  const [remote, setRemote] = useState(false)

  useEffect(() => {
    setMail(null)
    setErr('')
    setRemote(false)
    api
      .email(id)
      .then((m) => {
        setMail(m)
        setMode(m.html ? 'html' : 'text')
      })
      .catch((e) => setErr(e.message))
  }, [id])

  const hasRemote = useMemo(() => !!mail && /(src|background)\s*=\s*["']?https?:|url\(\s*["']?https?:/i.test(mail.html), [mail])
  const doc = useMemo(() => (mail && mail.html ? buildDoc(mail.html, remote) : ''), [mail, remote])

  if (err) return <div className="p-6 text-red-600">{err}</div>
  if (!mail) return <div className="p-6 text-slate-500">Lade …</div>

  const files = mail.attachments.filter((a) => !a.inline || !a.content_type.startsWith('image/') || mail.html === '')

  return (
    <div className="flex h-full flex-col">
      <div className="space-y-2 border-b border-slate-200 p-4 dark:border-slate-700">
        <div className="flex items-start justify-between gap-2">
          <h2 className="text-lg font-semibold break-words">{mail.subject || '(Kein Betreff)'}</h2>
          <button className="btn md:hidden" onClick={onBack}>
            ← Zurück
          </button>
        </div>
        <div className="text-sm text-slate-600 dark:text-slate-300">
          <div>
            <b>Von:</b> {mail.from_name ? `${mail.from_name} <${mail.from_addr}>` : mail.from_addr}
          </div>
          {mail.to && (
            <div className="break-words">
              <b>An:</b> {mail.to}
            </div>
          )}
          {mail.cc && (
            <div className="break-words">
              <b>Cc:</b> {mail.cc}
            </div>
          )}
          <div>
            <b>Datum:</b> {formatDate(mail.date, true)} · <b>Ordner:</b> {mail.folder}
          </div>
        </div>
        {mail.deleted_in_source && (
          <div className="rounded bg-amber-100 px-2 py-1 text-sm text-amber-900 dark:bg-amber-900/40 dark:text-amber-200">
            Diese E-Mail wurde im Postfach gelöscht und ist nur noch im Archiv vorhanden.
          </div>
        )}
        <div className="flex flex-wrap items-center gap-2">
          <a className="btn" href={api.rawUrl(mail.id)}>
            ⬇ Original (.eml)
          </a>
          {mail.html && (
            <div className="inline-flex overflow-hidden rounded-md border border-slate-300 dark:border-slate-600">
              <button className={`px-3 py-1.5 text-sm ${mode === 'html' ? 'bg-blue-600 text-white' : ''}`} onClick={() => setMode('html')}>
                HTML
              </button>
              <button className={`px-3 py-1.5 text-sm ${mode === 'text' ? 'bg-blue-600 text-white' : ''}`} onClick={() => setMode('text')}>
                Text
              </button>
            </div>
          )}
          {mode === 'html' && hasRemote && !remote && (
            <button className="btn" onClick={() => setRemote(true)}>
              Externe Bilder laden
            </button>
          )}
        </div>
        {files.length > 0 && (
          <div className="flex flex-wrap gap-2">
            {files.map((a) => (
              <a key={a.index} className="btn" href={api.attachmentUrl(mail.id, a.index)} title={a.content_type}>
                📎 {a.name} <span className="text-slate-500">({formatSize(a.size)})</span>
              </a>
            ))}
          </div>
        )}
      </div>
      <div className="min-h-0 flex-1">
        {mode === 'html' && mail.html ? (
          <iframe title="E-Mail" sandbox="" srcDoc={doc} className="h-full w-full border-0 bg-white" />
        ) : (
          <pre className="h-full overflow-auto whitespace-pre-wrap break-words p-4 font-sans text-sm">{mail.text || '(Kein Inhalt)'}</pre>
        )}
      </div>
    </div>
  )
}
