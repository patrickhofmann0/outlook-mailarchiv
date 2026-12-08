import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import MailView from './MailView'
import type { EmailDetail } from './api'

vi.mock('./api', async (orig) => ({
  ...(await orig<typeof import('./api')>()),
  api: {
    email: vi.fn(),
    rawUrl: (id: number) => `/api/emails/${id}/raw`,
    attachmentUrl: (id: number, i: number) => `/api/emails/${id}/attachments/${i}`,
  },
}))
import { api } from './api'

const mail = (over: Partial<EmailDetail> = {}): EmailDetail => ({
  id: 7,
  account_id: 1,
  folder: 'Posteingang',
  subject: 'Rechnung',
  from_name: 'Max',
  from_addr: 'max@example.com',
  to: 'me@example.com',
  cc: '',
  date: 1700000000,
  deleted_in_source: false,
  text: 'Klartext',
  html: '<p>Hallo</p>',
  attachments: [],
  ...over,
})

function setMail(m: EmailDetail) {
  vi.mocked(api.email).mockResolvedValue(m)
}

const frame = () => screen.getByTitle('E-Mail') as HTMLIFrameElement

beforeEach(() => {
  vi.mocked(api.email).mockReset()
})

describe('MailView', () => {
  it('renders HTML mails in a fully sandboxed iframe', async () => {
    setMail(mail())
    render(<MailView id={7} onBack={() => {}} />)
    await screen.findByText('Rechnung')
    expect(frame().getAttribute('sandbox')).toBe('')
    expect(frame().getAttribute('srcdoc')).toContain('<p>Hallo</p>')
  })

  it('blocks remote images until the user allows them', async () => {
    setMail(mail({ html: '<img src="https://tracker.example/pixel.gif">' }))
    render(<MailView id={7} onBack={() => {}} />)
    await screen.findByText('Rechnung')
    expect(frame().getAttribute('srcdoc')).toContain('img-src data:;')
    await userEvent.click(screen.getByRole('button', { name: 'Externe Bilder laden' }))
    expect(frame().getAttribute('srcdoc')).toContain('img-src data: https: http:;')
    expect(screen.queryByRole('button', { name: 'Externe Bilder laden' })).not.toBeInTheDocument()
  })

  it('does not offer remote images for mails without them', async () => {
    setMail(mail({ html: '<img src="data:image/png;base64,AAAA">' }))
    render(<MailView id={7} onBack={() => {}} />)
    await screen.findByText('Rechnung')
    expect(screen.queryByRole('button', { name: 'Externe Bilder laden' })).not.toBeInTheDocument()
  })

  it('detects remote images in CSS url()', async () => {
    setMail(mail({ html: '<div style="background:url(https://x.example/a.png)"></div>' }))
    render(<MailView id={7} onBack={() => {}} />)
    expect(await screen.findByRole('button', { name: 'Externe Bilder laden' })).toBeInTheDocument()
  })

  it('shows plain text without an iframe when there is no HTML', async () => {
    setMail(mail({ html: '' }))
    render(<MailView id={7} onBack={() => {}} />)
    expect(await screen.findByText('Klartext')).toBeInTheDocument()
    expect(screen.queryByTitle('E-Mail')).not.toBeInTheDocument()
  })

  it('switches between HTML and text', async () => {
    setMail(mail())
    render(<MailView id={7} onBack={() => {}} />)
    await screen.findByText('Rechnung')
    await userEvent.click(screen.getByRole('button', { name: 'Text' }))
    expect(screen.getByText('Klartext')).toBeInTheDocument()
    expect(screen.queryByTitle('E-Mail')).not.toBeInTheDocument()
  })

  it('hides inline images from the attachment list but lists real attachments', async () => {
    setMail(
      mail({
        attachments: [
          { index: 0, name: 'logo.png', content_type: 'image/png', size: 10, inline: true },
          { index: 1, name: 'rechnung.pdf', content_type: 'application/pdf', size: 2048, inline: false },
        ],
      }),
    )
    render(<MailView id={7} onBack={() => {}} />)
    await screen.findByText('Rechnung')
    expect(screen.queryByText(/logo\.png/)).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: /rechnung\.pdf/ })).toHaveAttribute('href', '/api/emails/7/attachments/1')
  })

  it('warns about mails deleted in the mailbox', async () => {
    setMail(mail({ deleted_in_source: true }))
    render(<MailView id={7} onBack={() => {}} />)
    expect(await screen.findByText(/im Postfach gelöscht/)).toBeInTheDocument()
  })

  it('shows the error message when loading fails', async () => {
    vi.mocked(api.email).mockImplementation(() => Promise.reject(new Error('E-Mail nicht gefunden')))
    render(<MailView id={7} onBack={() => {}} />)
    expect(await screen.findByText('E-Mail nicht gefunden')).toBeInTheDocument()
  })
})
