import { ReactNode } from 'react'

export default function Modal({
  title,
  onClose,
  closable = true,
  children,
}: {
  title: string
  onClose: () => void
  closable?: boolean
  children: ReactNode
}) {
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onMouseDown={closable ? onClose : undefined}>
      <div
        className="max-h-[90vh] w-full max-w-lg overflow-auto rounded-lg bg-white p-5 shadow-xl dark:bg-slate-800"
        onMouseDown={(e) => e.stopPropagation()}
      >
        <div className="mb-4 flex items-center justify-between">
          <h2 className="text-lg font-semibold">{title}</h2>
          {closable && (
            <button
              className="text-2xl leading-none text-slate-500 hover:text-slate-900 dark:hover:text-white"
              onClick={onClose}
              aria-label="Schließen"
            >
              ×
            </button>
          )}
        </div>
        {children}
      </div>
    </div>
  )
}
