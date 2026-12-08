export interface User {
  id: number
  username: string
  is_admin: boolean
  must_change_password: boolean
  reset_by_admin_at: number
}
export interface SessionInfo {
  user: User | null
  setup_required: boolean
  setup_key_required: boolean
  client_id_set: boolean
}
export interface Account {
  id: number
  email: string
  display_name: string
  created_at: number
  last_sync_at: number
  last_error: string
  email_count: number
  setup_done: boolean
}
export interface FolderNode {
  graph_id: string
  parent_id: string
  display_name: string
  name: string
  system: boolean
  selected: boolean
  count: number
}
export interface FolderTree {
  setup_done: boolean
  folders: FolderNode[]
}
export interface Folder {
  name: string
  count: number
}
export interface EmailRow {
  id: number
  account_id: number
  folder: string
  from_name: string
  from_addr: string
  to: string
  subject: string
  date: number
  size: number
  has_attachments: boolean
  deleted_in_source: boolean
  snippet: string
}
export interface EmailList {
  items: EmailRow[]
  total: number
  page: number
  page_size: number
}
export interface Attachment {
  index: number
  name: string
  content_type: string
  size: number
  inline: boolean
}
export interface EmailDetail {
  id: number
  account_id: number
  folder: string
  subject: string
  from_name: string
  from_addr: string
  to: string
  cc: string
  date: number
  deleted_in_source: boolean
  text: string
  html: string
  attachments: Attachment[]
}
export interface SyncStatus {
  syncing: boolean
  account: string
  folder: string
  new: number
}
export interface ConnectStart {
  flow_id: string
  user_code: string
  verification_uri: string
  expires_in: number
}
export interface ConnectStatus {
  status: 'pending' | 'done' | 'error'
  error: string
  email: string
  account_id: number
}
export interface AdminUser extends User {
  account_count: number
}

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

async function req<T>(method: string, url: string, body?: unknown): Promise<T> {
  const res = await fetch(url, {
    method,
    headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new ApiError(res.status, data.error || `Fehler ${res.status}`)
  return data as T
}

export const api = {
  session: () => req<SessionInfo>('GET', '/api/session'),
  setup: (username: string, password: string, setup_key: string) => req('POST', '/api/setup', { username, password, setup_key }),
  login: (username: string, password: string) => req('POST', '/api/login', { username, password }),
  logout: () => req('POST', '/api/logout'),
  changePassword: (old_password: string, new_password: string) => req('PUT', '/api/me/password', { old_password, new_password }),

  accounts: () => req<Account[]>('GET', '/api/accounts'),
  connect: () => req<ConnectStart>('POST', '/api/accounts/connect'),
  connectStatus: (id: string) => req<ConnectStatus>('GET', `/api/connect/${id}`),
  deleteAccount: (id: number) => req('DELETE', `/api/accounts/${id}`),
  accountFolders: (id: number) => req<FolderTree>('GET', `/api/accounts/${id}/folders`),
  refreshFolders: (id: number) => req<FolderTree>('POST', `/api/accounts/${id}/folders/refresh`),
  saveFolders: (id: number, selection: Record<string, boolean>) => req('PUT', `/api/accounts/${id}/folders`, { selection }),
  syncNow: () => req('POST', '/api/sync'),
  status: () => req<SyncStatus>('GET', '/api/status'),

  folders: (account: number) => req<Folder[]>('GET', `/api/folders${account ? `?account=${account}` : ''}`),
  emails: (p: { q: string; account: number; folder: string; page: number; deleted: string }) => {
    const sp = new URLSearchParams()
    if (p.q) sp.set('q', p.q)
    if (p.account) sp.set('account', String(p.account))
    if (p.folder) sp.set('folder', p.folder)
    if (p.deleted) sp.set('deleted', p.deleted)
    sp.set('page', String(p.page))
    return req<EmailList>('GET', `/api/emails?${sp}`)
  },
  email: (id: number) => req<EmailDetail>('GET', `/api/emails/${id}`),
  rawUrl: (id: number) => `/api/emails/${id}/raw`,
  attachmentUrl: (id: number, idx: number) => `/api/emails/${id}/attachments/${idx}`,

  users: () => req<AdminUser[]>('GET', '/api/admin/users'),
  createUser: (username: string, password: string) => req('POST', '/api/admin/users', { username, password }),
  deleteUser: (id: number) => req('DELETE', `/api/admin/users/${id}`),
  resetPassword: (id: number, password: string) => req('PUT', `/api/admin/users/${id}/password`, { password }),
}

export function formatDate(ts: number, long = false): string {
  if (!ts) return ''
  const d = new Date(ts * 1000)
  if (long) return d.toLocaleString('de-DE', { dateStyle: 'full', timeStyle: 'short' })
  const now = new Date()
  if (d.toDateString() === now.toDateString()) return d.toLocaleTimeString('de-DE', { timeStyle: 'short' })
  if (d.getFullYear() === now.getFullYear()) return d.toLocaleDateString('de-DE', { day: '2-digit', month: 'short' })
  return d.toLocaleDateString('de-DE')
}

export function formatSize(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}
