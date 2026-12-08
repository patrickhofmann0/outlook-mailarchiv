import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import FolderPicker from './FolderPicker'
import type { FolderNode } from './api'

vi.mock('./api', async (orig) => ({
  ...(await orig<typeof import('./api')>()),
  api: { accountFolders: vi.fn(), refreshFolders: vi.fn(), saveFolders: vi.fn() },
}))
import { api } from './api'

const node = (over: Partial<FolderNode>): FolderNode => ({
  graph_id: '',
  parent_id: '',
  display_name: '',
  name: '',
  system: false,
  selected: true,
  count: 0,
  ...over,
})

const tree = {
  setup_done: false,
  folders: [
    node({ graph_id: 'in', display_name: 'Posteingang' }),
    node({ graph_id: 'a', parent_id: 'in', display_name: 'Rechnungen' }),
    node({ graph_id: 'b', parent_id: 'in', display_name: 'Privat' }),
    node({ graph_id: 'junk', display_name: 'Junk-E-Mail', system: true, selected: false }),
  ],
}

beforeEach(() => {
  vi.mocked(api.accountFolders).mockResolvedValue(tree)
  vi.mocked(api.saveFolders).mockResolvedValue({})
})

async function open(onSaved = vi.fn()) {
  render(<FolderPicker accountId={1} email="max@outlook.de" onClose={() => {}} onSaved={onSaved} />)
  await screen.findByRole('checkbox', { name: 'Posteingang' })
  return onSaved
}

describe('FolderPicker', () => {
  it('marks system folders as excluded and disabled', async () => {
    await open()
    expect(screen.getByRole('checkbox', { name: /Junk-E-Mail/ })).toBeDisabled()
    expect(screen.getByText('ausgeschlossen')).toBeInTheDocument()
  })

  it('toggling a parent deselects all subfolders', async () => {
    await open()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Posteingang' }))
    expect(screen.getByRole('checkbox', { name: 'Posteingang' })).not.toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Rechnungen' })).not.toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'Privat' })).not.toBeChecked()
  })

  it('shows an indeterminate parent when only some subfolders are selected', async () => {
    await open()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Privat' }))
    const parent = screen.getByRole('checkbox', { name: 'Posteingang' }) as HTMLInputElement
    expect(parent.indeterminate).toBe(true)
    expect(parent).not.toBeChecked()
  })

  it('saves the selection of selectable folders only', async () => {
    const onSaved = await open()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Rechnungen' }))
    await userEvent.click(screen.getByRole('button', { name: /Speichern/ }))
    await waitFor(() => expect(onSaved).toHaveBeenCalled())
    expect(api.saveFolders).toHaveBeenCalledWith(1, { in: true, a: false, b: true })
  })

  it('"Keine" clears everything', async () => {
    await open()
    await userEvent.click(screen.getByRole('button', { name: 'Keine' }))
    for (const name of ['Posteingang', 'Rechnungen', 'Privat']) {
      expect(screen.getByRole('checkbox', { name })).not.toBeChecked()
    }
  })

  it('shows the error when saving fails and stays open', async () => {
    vi.mocked(api.saveFolders).mockRejectedValue(new Error('Interner Fehler'))
    const onSaved = await open()
    await userEvent.click(screen.getByRole('button', { name: /Speichern/ }))
    expect(await screen.findByText('Interner Fehler')).toBeInTheDocument()
    expect(onSaved).not.toHaveBeenCalled()
  })
})
