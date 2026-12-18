import { useEffect, useMemo, useState } from 'react'
import { Folder } from './api'

interface Node {
  name: string
  path: string
  count: number
  total: number
  children: Node[]
}

const STORAGE_KEY = 'folderTreeOpen'

export function buildTree(folders: Folder[]): Node[] {
  const root: Node = { name: '', path: '', count: 0, total: 0, children: [] }
  const byPath = new Map<string, Node>()
  for (const f of folders) {
    let parent = root
    let path = ''
    for (const part of f.name.split('/')) {
      path = path ? `${path}/${part}` : part
      let node = byPath.get(path)
      if (!node) {
        node = { name: part, path, count: 0, total: 0, children: [] }
        byPath.set(path, node)
        parent.children.push(node)
      }
      parent = node
    }
    parent.count += f.count
  }
  const sum = (n: Node): number => (n.total = n.count + n.children.reduce((s, c) => s + sum(c), 0))
  root.children.forEach(sum)
  return root.children
}

function loadOpen(): Set<string> {
  try {
    return new Set(JSON.parse(localStorage.getItem(STORAGE_KEY) || '[]'))
  } catch {
    return new Set()
  }
}

interface Props {
  folders: Folder[]
  selected: string
  onPick: (path: string) => void
  btnClass: (active: boolean) => string
}

export default function FolderTree({ folders, selected, onPick, btnClass }: Props) {
  const tree = useMemo(() => buildTree(folders), [folders])
  const [open, setOpen] = useState<Set<string>>(loadOpen)

  useEffect(() => {
    if (!selected) return
    const parts = selected.split('/')
    const ancestors = parts.slice(0, -1).map((_, i) => parts.slice(0, i + 1).join('/'))
    if (ancestors.some((p) => !open.has(p))) setOpen((o) => new Set([...o, ...ancestors]))
  }, [selected]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify([...open]))
  }, [open])

  function toggle(path: string) {
    setOpen((o) => {
      const n = new Set(o)
      if (n.has(path)) n.delete(path)
      else n.add(path)
      return n
    })
  }

  const render = (nodes: Node[], depth: number) =>
    nodes.map((n) => {
      const isOpen = open.has(n.path)
      const hasChildren = n.children.length > 0
      return (
        <div key={n.path}>
          <div className={btnClass(selected === n.path)} style={{ paddingLeft: `${depth * 0.75 + 0.25}rem` }}>
            <span
              className={`w-4 shrink-0 select-none text-center text-xs text-slate-500 ${hasChildren ? 'cursor-pointer' : ''}`}
              onClick={() => hasChildren && toggle(n.path)}
            >
              {hasChildren ? (isOpen ? '▾' : '▸') : ''}
            </span>
            <button className="min-w-0 flex-1 truncate text-left" onClick={() => onPick(n.path)} title={n.path}>
              {n.name}
            </button>
            <span className="ml-1 text-xs text-slate-500" title={hasChildren && !isOpen ? 'inkl. Unterordner' : undefined}>
              {(hasChildren && !isOpen ? n.total : n.count).toLocaleString('de-DE')}
            </span>
          </div>
          {hasChildren && isOpen && render(n.children, depth + 1)}
        </div>
      )
    })

  return <>{render(tree, 0)}</>
}
