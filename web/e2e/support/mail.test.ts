// The unit tests of the pure part of the mail helper (web/e2e/support/mail.ts): how a link is found in the HTML GoTrue mails and how it is judged. The Mailpit calls themselves need the stack and run
// in the e2e scope; what is here needs nothing but text, so a wrong entity table or a link check that lets a link under the wrong host through is red on every push. Each property has a control.
import { beforeAll, describe, expect, it } from 'vitest'
import { decodeEntities, linkOf, mailUrl } from './mail.ts'

const GOTRUE = 'https://auth.harness.test/auth/v1'

beforeAll(() => {
  process.env['E2E_GOTRUE_URL'] = GOTRUE
  process.env['E2E_MAIL_URL'] = 'http://e2e-mail:8025/'
})

/** What GoTrue's default invite template makes (a Go html/template: the ampersands of the href are entity-escaped). */
const inviteHtml = (href: string): string => `<h2>You've been invited</h2><p>Follow the link below to accept.</p><p><a href="${href}">Accept invitation</a></p>`

describe('mail: entities', () => {
  it('decodes what Go html/template writes into an attribute', () => {
    expect(decodeEntities('a&amp;b')).toBe('a&b')
    expect(decodeEntities('1&#43;2')).toBe('1+2')
    expect(decodeEntities('1&#x2B;2')).toBe('1+2')
    expect(decodeEntities('&lt;x&gt; &quot;y&quot; &apos;z&apos;')).toBe('<x> "y" \'z\'')
  })

  it('decodes once: an escaped entity stays an entity', () => {
    expect(decodeEntities('&amp;lt;')).toBe('&lt;')
    expect(decodeEntities('&amp;amp;')).toBe('&amp;')
  })

  it('CONTROL: text with no entity is returned as it is', () => {
    expect(decodeEntities('https://x/verify?token=abc&type=invite')).toBe('https://x/verify?token=abc&type=invite')
  })
})

describe('mail: the link of a message', () => {
  const good = `${GOTRUE}/verify?token=t0k3n&amp;type=invite&amp;redirect_to=https://app.harness.test`

  it('finds the invite link and decodes it', () => {
    expect(linkOf(inviteHtml(good), 'invite')).toBe(`${GOTRUE}/verify?token=t0k3n&type=invite&redirect_to=https://app.harness.test`)
  })

  it('skips an anchor that is not GoTrue (the first anchor of a mail may be a footer link)', () => {
    const html = `<p><a href="https://app.harness.test/u/abc">Unsubscribe</a></p>${inviteHtml(good)}`
    expect(linkOf(html, 'invite')).toContain('/verify?token=t0k3n')
  })

  it('reads the kind: a recovery link is not an invite link, and the other way round', () => {
    const recovery = `${GOTRUE}/verify?token=r3c&amp;type=recovery&amp;redirect_to=https://app.harness.test`
    expect(linkOf(inviteHtml(recovery), 'recovery')).toContain('type=recovery')
    expect(() => linkOf(inviteHtml(recovery), 'invite')).toThrow('holds no invite link')
    expect(() => linkOf(inviteHtml(good), 'recovery')).toThrow('holds no recovery link')
  })

  it('CONTROL: a mail with no anchor to /verify has no link', () => {
    expect(() => linkOf('<p>Nothing to follow here</p>', 'invite')).toThrow('holds no invite link')
    expect(() => linkOf('', 'invite')).toThrow('holds no invite link')
  })

  it('refuses a link under another host (GoTrue was given another external URL) and does not repeat it', () => {
    const wrong = 'https://auth.harness.test/verify?token=SECRETTOKEN&amp;type=invite'
    let message = ''
    try {
      linkOf(inviteHtml(wrong), 'invite')
    } catch (e) {
      message = e instanceof Error ? e.message : String(e)
    }
    expect(message).toContain('does not start with the GoTrue address')
    expect(message).not.toContain('SECRETTOKEN')
  })

  it('accepts the type in any position of the query', () => {
    const html = inviteHtml(`${GOTRUE}/verify?type=invite&amp;token=t0k3n`)
    expect(linkOf(html, 'invite')).toBe(`${GOTRUE}/verify?type=invite&token=t0k3n`)
  })
})

describe('mail: the sink address', () => {
  it('has no trailing slash', () => {
    expect(mailUrl()).toBe('http://e2e-mail:8025')
  })
})
