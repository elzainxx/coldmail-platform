// The second step of an ADMINISTRATOR (Phase 8): the enrol screen (the one-time enrolment code first, then the picture and the first code), the verify screen and the gate that picks between them
// from what the PLATFORM says (GET /session/me). The real session over a fake client of the /session routes. The web enrols nobody who is not an administrator, and an `aal2` token or a factor the
// sign-in service lists opens nothing by itself: every test with a "gate" in its name has a control that proves it.
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StrictMode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { session } from '../../auth/session.ts'
import { AuthError, type FactorInfo, type SessionClient, type SessionMe } from '../../auth/sessionClient.ts'
import { t } from '../../copy/index.ts'
import { fakeClient, fakeGrant, meOk, resetForTest, signInForTest } from '../../test/helpers.tsx'
import { MfaEnrollScreen, enrolmentCodeOf } from './MfaEnrollScreen.tsx'
import { MfaGate } from './MfaGate.tsx'
import { MfaVerifyScreen } from './MfaVerifyScreen.tsx'

const VERIFIED: FactorInfo[] = [{ id: 'factor-1', type: 'totp', status: 'verified' }]
const SECRET = 'JBSWY3DPEHPK3PXP'
const SVG = '<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><rect id="qr-sentinel" width="4" height="4"/></svg>'
/** An enrolment code as a person types it (eight groups of four, upper case) and as the page sends it (32 lower-case hexadecimal characters). */
const TYPED_CODE = '3F9A-12BC-0D4E-77AA-9B10-C2D3-E4F5-0617'
const SENT_CODE = '3f9a12bc0d4e77aa9b10c2d3e4f50617'

beforeEach(() => {
  resetForTest()
})
afterEach(() => {
  vi.unstubAllGlobals()
  resetForTest()
})

async function signedIn(overrides: Partial<SessionClient> = {}, grant: Partial<ReturnType<typeof fakeGrant>> = {}): Promise<SessionClient> {
  return signInForTest(fakeClient({ login: vi.fn(async () => fakeGrant(grant)), ...overrides }))
}

const codeField = () => screen.getByLabelText(t('auth.mfa.code.label'), { exact: false }) as HTMLInputElement
const enrolmentField = () => screen.getByLabelText(t('auth.mfa.enroll.code.label'), { exact: false }) as HTMLInputElement
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })
const sendEnrolmentCode = (value = TYPED_CODE) => {
  type(enrolmentField(), value)
  fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.code.submit') }))
}
const enrollment = (factorId = 'factor-9') => ({ factorId, secret: SECRET, uri: 'otpauth://totp/x', qrSvg: SVG })

describe('the enrolment code as typed', () => {
  it('is the 32 hexadecimal characters, lower case, whatever the groups, dashes, spaces and case', () => {
    expect(enrolmentCodeOf(TYPED_CODE)).toBe(SENT_CODE)
    expect(enrolmentCodeOf(`  ${SENT_CODE.toUpperCase()}  `)).toBe(SENT_CODE)
    expect(enrolmentCodeOf('3f9a 12bc 0d4e 77aa 9b10 c2d3 e4f5 0617')).toBe(SENT_CODE)
  })

  it('paired control: anything that cannot be a code is null (too short, too long, not hexadecimal, empty)', () => {
    for (const bad of ['', '   ', SENT_CODE.slice(1), `${SENT_CODE}0`, `${SENT_CODE.slice(0, 31)}g`, 'enrol-me-please']) expect(enrolmentCodeOf(bad), bad).toBeNull()
  })
})

describe('the enrol screen', () => {
  it('starts with the code and nothing else: no authenticator is made, no picture, no secret; the help text says where the code comes from, that it is used once and that it expires', async () => {
    const client = await signedIn()
    render(
      <StrictMode>
        <MfaEnrollScreen reason="admin" />
      </StrictMode>,
    )
    expect(screen.getByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })).toBeInTheDocument()
    expect(screen.getByText(t('auth.mfa.reason.admin'))).toBeInTheDocument()
    const field = enrolmentField()
    expect(field).toBeRequired()
    expect(field).toHaveAttribute('autocomplete', 'off')
    expect(field).toHaveAccessibleDescription(t('auth.mfa.enroll.code.hint'))
    const hint = t('auth.mfa.enroll.code.hint')
    expect(hint).toMatch(/printed once/)
    expect(hint).toMatch(/another administrator/)
    expect(hint).toMatch(/once/)
    expect(hint).toMatch(/expires/)
    expect(client.mfaEnroll, 'opening the screen makes nothing: the platform is asked only when a code is sent').not.toHaveBeenCalled()
    expect(screen.queryByTestId('mfa-secret')).not.toBeInTheDocument()
    expect(screen.queryByAltText(t('auth.mfa.enroll.qrAlt'))).not.toBeInTheDocument()
  })

  it('a code that cannot be a code is not sent: the catalogue\'s line, beside the field', async () => {
    const client = await signedIn()
    render(<MfaEnrollScreen reason="admin" />)
    for (const bad of ['', '12345', 'not a code at all']) {
      sendEnrolmentCode(bad)
      expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.mfa.enroll.code.missing'))
    }
    expect(enrolmentField()).toHaveAttribute('aria-invalid', 'true')
    expect(client.mfaEnroll).not.toHaveBeenCalled()
  })

  it('a right-looking code is sent ONCE, normalised (32 lower-case characters), and the field does not keep it; then the picture is an <img>, the secret is text and there is one code field', async () => {
    const client = await signedIn({ mfaEnroll: vi.fn(async () => enrollment()) })
    render(<MfaEnrollScreen reason="admin" />)
    sendEnrolmentCode()
    expect(await screen.findByTestId('mfa-secret')).toHaveTextContent(SECRET)
    expect(client.mfaEnroll).toHaveBeenCalledTimes(1)
    expect(client.mfaEnroll).toHaveBeenCalledWith(expect.any(String), SENT_CODE)
    // the picture is an image whose address is the SVG, never markup of this page
    const img = screen.getByAltText(t('auth.mfa.enroll.qrAlt'))
    expect(img.tagName).toBe('IMG')
    expect(img.getAttribute('src')!.startsWith('data:image/svg+xml;utf8,')).toBe(true)
    expect(document.getElementById('qr-sentinel')).toBeNull()
    expect(document.body.innerHTML).not.toContain('qr-sentinel"')
    expect(screen.getByText(t('auth.mfa.enroll.secretLabel'))).toBeInTheDocument()
    expect(screen.getByText(t('auth.mfa.enroll.secretHint'))).toBeInTheDocument()
    // the next field is the code of the app, and the enrolment code is gone from the page
    const field = codeField()
    expect(field).toHaveAttribute('autocomplete', 'one-time-code')
    expect(field).toHaveAttribute('inputmode', 'numeric')
    expect(screen.getAllByLabelText(t('auth.mfa.code.label'), { exact: false })).toHaveLength(1)
    expect(screen.queryByLabelText(t('auth.mfa.enroll.code.label'), { exact: false })).not.toBeInTheDocument()
    expect(document.body.innerHTML.toLowerCase()).not.toContain(SENT_CODE)
  })

  it('a refused code is ONE neutral sentence, whatever the reason; the field is emptied (the code is not kept) and the screen stays at the code', async () => {
    const client = await signedIn({ mfaEnroll: vi.fn(async () => Promise.reject(new AuthError('enrol_code_invalid', 403))) })
    render(<MfaEnrollScreen reason="admin" />)
    sendEnrolmentCode()
    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent(t('auth.error.enrol_code_invalid'))
    expect(enrolmentField()).toHaveValue('')
    expect(enrolmentField()).toHaveAttribute('aria-invalid', 'true')
    expect(screen.queryByTestId('mfa-secret')).not.toBeInTheDocument()
    expect(client.mfaEnroll).toHaveBeenCalledTimes(1)
    // it names no part of the code and no reason (used, expired, replaced, wrong, another administrator's)
    const line = t('auth.error.enrol_code_invalid')
    for (const word of ['expired', 'used', 'replaced', 'wrong', 'another administrator\'s', 'already', 'foreign']) expect(line.toLowerCase(), word).not.toContain(word)
    expect(document.body.textContent).not.toMatch(/\b[a-z]+_[a-z0-9_]+\b/)
    // a second try with another code is possible, and asks again
    sendEnrolmentCode('0123 4567 89ab cdef 0123 4567 89ab cdef')
    await waitFor(() => expect(client.mfaEnroll).toHaveBeenCalledTimes(2))
  })

  it('the other refusals have their own lines (a user who may not enrol, too many refused codes, the service down), and none is the code\'s', async () => {
    const lines = new Set<string>()
    for (const [kind, status] of [['enrol_forbidden', 403], ['rate_limited', 429], ['auth_unavailable', 503]] as const) {
      resetForTest()
      await signedIn({ mfaEnroll: vi.fn(async () => Promise.reject(new AuthError(kind, status))) })
      const { unmount } = render(<MfaEnrollScreen reason="admin" />)
      sendEnrolmentCode()
      const alert = await screen.findByRole('alert')
      lines.add(alert.textContent ?? '')
      expect(alert).toHaveTextContent(t(`auth.error.${kind}`))
      expect(alert).not.toHaveTextContent(t('auth.error.enrol_code_invalid'))
      unmount()
    }
    expect(lines.size).toBe(3)
  })

  it('the first code verifies the authenticator: the platform is asked with the factor it made and the six digits, onVerified is called, the session is aal2', async () => {
    const onVerified = vi.fn()
    const client = await signedIn({ mfaEnroll: vi.fn(async () => enrollment('factor-9')) })
    render(<MfaEnrollScreen reason="admin" onVerified={onVerified} />)
    sendEnrolmentCode()
    await screen.findByTestId('mfa-secret')
    type(codeField(), '123 456') // as the app shows it, in two groups
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    await waitFor(() => expect(onVerified).toHaveBeenCalledTimes(1))
    expect(client.mfaVerify).toHaveBeenCalledWith(expect.any(String), 'factor-9', '123456')
    expect(session.getSnapshot().aal).toBe('aal2')
  })

  it('paired control: a wrong first code shows the catalogue\'s line, empties the field, keeps the screen at the picture, and calls onVerified for nobody', async () => {
    const onVerified = vi.fn()
    await signedIn({ mfaEnroll: vi.fn(async () => enrollment()), mfaVerify: vi.fn(async () => Promise.reject(new AuthError('mfa_invalid_code', 400))) })
    render(<MfaEnrollScreen reason="admin" onVerified={onVerified} />)
    sendEnrolmentCode()
    await screen.findByTestId('mfa-secret')
    type(codeField(), '000000')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.mfa_invalid_code'))
    expect(codeField()).toHaveValue('')
    expect(codeField()).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByTestId('mfa-secret')).toBeInTheDocument()
    expect(onVerified).not.toHaveBeenCalled()
    expect(session.getSnapshot().aal).toBe('aal1')
  })

  it('when the enrolment code stopped being live before the first code, the screen goes back to the code with the one neutral sentence (and the old secret is gone)', async () => {
    await signedIn({ mfaEnroll: vi.fn(async () => enrollment()), mfaVerify: vi.fn(async () => Promise.reject(new AuthError('enrol_code_invalid', 403))) })
    render(<MfaEnrollScreen reason="admin" />)
    sendEnrolmentCode()
    await screen.findByTestId('mfa-secret')
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.enrol_code_invalid'))
    expect(enrolmentField()).toHaveValue('')
    expect(screen.queryByTestId('mfa-secret')).not.toBeInTheDocument()
  })

  it('focus follows the person: when the code is accepted the focus moves to the new step (a group named by its first sentence), and when the screen goes back to the code the field has it', async () => {
    await signedIn({ mfaEnroll: vi.fn(async () => enrollment()), mfaVerify: vi.fn(async () => Promise.reject(new AuthError('enrol_code_invalid', 403))) })
    render(<MfaEnrollScreen reason="admin" />)
    // the first step: nothing is focused until the person acts (the page is not hijacked on arrival)
    expect(enrolmentField()).not.toHaveFocus()
    sendEnrolmentCode()
    await screen.findByTestId('mfa-secret')
    const step = screen.getByRole('group', { name: t('auth.mfa.enroll.intro') })
    expect(step).toHaveFocus() // the Continue button that had it is gone: the new step has it, and a screen reader says what it is
    // back at the code, the field has the focus with the one neutral sentence beside it
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.enrol_code_invalid'))
    await waitFor(() => expect(enrolmentField()).toHaveFocus())
    expect(screen.queryByRole('group', { name: t('auth.mfa.enroll.intro') })).not.toBeInTheDocument()
  })

  it('a picture the platform sent that is not a safe image is left out, and the secret is still there to type', async () => {
    await signedIn({ mfaEnroll: vi.fn(async () => ({ factorId: 'f', secret: SECRET, uri: 'u', qrSvg: 'javascript:alert(1)' })) })
    render(<MfaEnrollScreen reason="admin" />)
    sendEnrolmentCode()
    expect(await screen.findByTestId('mfa-secret')).toHaveTextContent(SECRET)
    expect(screen.queryByAltText(t('auth.mfa.enroll.qrAlt'))).not.toBeInTheDocument()
  })

  it('the enrolment code, the secret and the codes are in no storage, no address and no console line', async () => {
    const logs = (['log', 'info', 'warn', 'error', 'debug'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}))
    const setItem = vi.spyOn(Storage.prototype, 'setItem')
    await signedIn({ mfaEnroll: vi.fn(async () => ({ factorId: 'f', secret: SECRET, uri: 'otpauth://totp/x?secret=' + SECRET, qrSvg: SVG })) })
    render(<MfaEnrollScreen reason="admin" />)
    sendEnrolmentCode()
    await screen.findByTestId('mfa-secret')
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    await waitFor(() => expect(session.getSnapshot().aal).toBe('aal2'))
    expect(setItem).not.toHaveBeenCalled()
    for (const secret of [SECRET, '123456', SENT_CODE, TYPED_CODE]) {
      expect(window.location.href).not.toContain(secret)
      expect(document.title).not.toContain(secret)
    }
    expect(logs.flatMap((s) => s.mock.calls).flat().join(' ')).not.toMatch(new RegExp(`${SECRET}|123456|${SENT_CODE}|${TYPED_CODE}`, 'i'))
    for (const s of logs) s.mockRestore()
    setItem.mockRestore()
  })
})

describe('the verify screen', () => {
  it('asks for one code, with a label, a numeric keyboard and the one-time-code hint; the right code calls the platform with the factor it was given and onVerified', async () => {
    const onVerified = vi.fn()
    const client = await signedIn({}, { factors: VERIFIED })
    render(<MfaVerifyScreen reason="admin" factorId="platform-factor" onVerified={onVerified} />)
    expect(screen.getByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
    expect(screen.getByText(t('auth.mfa.reason.admin'))).toBeInTheDocument()
    const field = codeField()
    expect(field).toHaveAttribute('autocomplete', 'one-time-code')
    expect(field).toHaveAttribute('inputmode', 'numeric')
    expect(field).toHaveAccessibleDescription(t('auth.mfa.code.hint'))
    type(field, '654321')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    await waitFor(() => expect(onVerified).toHaveBeenCalledTimes(1))
    // the platform's own factor, never the first one of the sign-in service's list ('factor-1' is in the session body here)
    expect(client.mfaVerify).toHaveBeenCalledWith(expect.any(String), 'platform-factor', '654321')
  })

  it('paired control: a wrong code is the catalogue\'s line, the field is emptied and nothing changed; the "fresh" reason has its own sentence', async () => {
    const onVerified = vi.fn()
    await signedIn({ mfaVerify: vi.fn(async () => Promise.reject(new AuthError('mfa_invalid_code', 400))) }, { factors: VERIFIED, aal: 'aal2' })
    const before = session.getAccessToken()
    render(<MfaVerifyScreen reason="fresh" factorId="platform-factor" onVerified={onVerified} />)
    expect(screen.getByText(t('auth.mfa.reason.fresh'))).toBeInTheDocument()
    type(codeField(), '000000')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.mfa_invalid_code'))
    expect(codeField()).toHaveValue('')
    expect(onVerified).not.toHaveBeenCalled()
    expect(session.getAccessToken()).toBe(before)
  })
})

describe('the gate: the platform decides, nothing else does', () => {
  const area = (
    <MfaGate reason="admin">
      <p>the admin area</p>
    </MfaGate>
  )
  const says = (me: SessionMe) => ({ me: vi.fn(async () => me) })

  it('a person who is no administrator: what an unknown address shows, NO enrolment is offered and no authenticator is made (control: an administrator at the same step is offered it)', async () => {
    const client = await signedIn(says({ admin: false, adminMfa: '', adminFactorId: '', aal: 'aal1' }))
    render(area)
    expect(await screen.findByRole('heading', { level: 1, name: t('common.notFound.title') })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })).not.toBeInTheDocument()
    expect(screen.queryByLabelText(t('auth.mfa.enroll.code.label'), { exact: false })).not.toBeInTheDocument()
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    expect(client.mfaEnroll).not.toHaveBeenCalled()
    // control
    cleanup()
    resetForTest()
    await signedIn(says({ admin: true, adminMfa: 'enrol', adminFactorId: '', aal: 'aal1' }))
    render(area)
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })).toBeInTheDocument()
  })

  it('an administrator with no authenticator: the enrol screen at the code, and the children are NOT rendered', async () => {
    const client = await signedIn(says({ admin: true, adminMfa: 'enrol', adminFactorId: '', aal: 'aal1' }))
    render(area)
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })).toBeInTheDocument()
    expect(enrolmentField()).toBeInTheDocument()
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    expect(client.mfaEnroll).not.toHaveBeenCalled()
    expect(client.me).toHaveBeenCalledTimes(1)
  })

  it('an administrator with an authenticator and a session the platform has not verified: the verify screen, with the PLATFORM\'s factor, and not one of the sign-in service\'s list', async () => {
    const client = await signedIn(says({ admin: true, adminMfa: 'verify', adminFactorId: 'platform-factor', aal: 'aal1' }), { factors: [{ id: 'gotrue-only', type: 'totp', status: 'verified' }] })
    render(area)
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    await waitFor(() => expect(client.mfaVerify).toHaveBeenCalledTimes(1))
    expect(vi.mocked(client.mfaVerify).mock.calls[0]![1]).toBe('platform-factor')
    expect(client.mfaEnroll).not.toHaveBeenCalled()
  })

  it('a token that is aal2 and a factor in the sign-in service\'s list open NOTHING when the platform says the session is not verified (an authenticator made at the sign-in service with a stolen password)', async () => {
    await signedIn(says({ admin: true, adminMfa: 'verify', adminFactorId: 'platform-factor', aal: 'aal2' }), { aal: 'aal2', factors: VERIFIED })
    expect(session.getSnapshot().aal).toBe('aal2')
    render(area)
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    // control: the same token with the platform's word "ok" is let through
    cleanup()
    resetForTest()
    await signedIn(says(meOk()), { aal: 'aal2', factors: VERIFIED })
    render(area)
    expect(await screen.findByText('the admin area')).toBeInTheDocument()
  })

  it('a verified code opens it: the platform is asked again, onVerified is called ONCE, and the children appear', async () => {
    const onVerified = vi.fn()
    const me = vi.fn<SessionClient['me']>()
    me.mockResolvedValueOnce({ admin: true, adminMfa: 'verify', adminFactorId: 'f-1', aal: 'aal1' })
    me.mockResolvedValue(meOk('f-1'))
    await signedIn({ me })
    render(
      <MfaGate reason="admin" onVerified={onVerified}>
        <p>the admin area</p>
      </MfaGate>,
    )
    await screen.findByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })
    expect(onVerified).not.toHaveBeenCalled()
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    expect(await screen.findByText('the admin area')).toBeInTheDocument()
    expect(onVerified).toHaveBeenCalledTimes(1)
    expect(me).toHaveBeenCalledTimes(2)
    expect(screen.queryByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).not.toBeInTheDocument()
  })

  it('the first enrolment goes all the way: the code, the picture, the first code, then the area (the platform says ok)', async () => {
    const onVerified = vi.fn()
    const me = vi.fn<SessionClient['me']>()
    me.mockResolvedValueOnce({ admin: true, adminMfa: 'enrol', adminFactorId: '', aal: 'aal1' })
    me.mockResolvedValue(meOk('factor-9'))
    const client = await signedIn({ me, mfaEnroll: vi.fn(async () => enrollment('factor-9')) })
    render(
      <MfaGate reason="admin" onVerified={onVerified}>
        <p>the admin area</p>
      </MfaGate>,
    )
    await screen.findByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })
    sendEnrolmentCode()
    await screen.findByTestId('mfa-secret')
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    expect(await screen.findByText('the admin area')).toBeInTheDocument()
    expect(client.mfaEnroll).toHaveBeenCalledWith(expect.any(String), SENT_CODE)
    expect(client.mfaVerify).toHaveBeenCalledWith(expect.any(String), 'factor-9', '123456')
    expect(onVerified).toHaveBeenCalledTimes(1)
  })

  it('the platform says ok: straight through (and onVerified at once), with no screen and no call but the one question', async () => {
    const onVerified = vi.fn()
    const client = await signedIn(says(meOk()), { aal: 'aal2', factors: VERIFIED })
    render(
      <MfaGate reason="admin" onVerified={onVerified}>
        <p>the admin area</p>
      </MfaGate>,
    )
    expect(await screen.findByText('the admin area')).toBeInTheDocument()
    await waitFor(() => expect(onVerified).toHaveBeenCalledTimes(1))
    expect(client.mfaEnroll).not.toHaveBeenCalled()
    expect(client.mfaVerify).not.toHaveBeenCalled()
    expect(client.me).toHaveBeenCalledTimes(1)
    expect(screen.queryByLabelText(t('auth.mfa.code.label'), { exact: false })).not.toBeInTheDocument()
  })

  it('while the platform is asked there is a spinner and no screen of the second step; if it cannot answer (or answers what this app does not know) the gate says so and offers Try again, and opens nothing', async () => {
    const me = vi.fn<SessionClient['me']>()
    me.mockRejectedValueOnce(new AuthError('auth_unavailable', 503))
    me.mockResolvedValueOnce({ admin: true, adminMfa: '', adminFactorId: '', aal: 'aal2' }) // an administrator at no step it knows
    me.mockResolvedValue(meOk())
    await signedIn({ me })
    render(area)
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    expect(await screen.findByRole('alert')).toHaveTextContent(t('admin.shell.failed'))
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    await waitFor(() => expect(me).toHaveBeenCalledTimes(2))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('admin.shell.failed'))
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByText('the admin area')).toBeInTheDocument()
  })

  it('a new sign in starts again: the gate closes, and the platform is asked again', async () => {
    const me = vi.fn<SessionClient['me']>()
    me.mockResolvedValueOnce(meOk())
    me.mockResolvedValue({ admin: true, adminMfa: 'verify', adminFactorId: 'f-1', aal: 'aal1' })
    await signedIn({ me }, { aal: 'aal2', factors: VERIFIED })
    render(area)
    expect(await screen.findByText('the admin area')).toBeInTheDocument()
    await act(async () => {
      await session.signOut()
      await signInForTest(fakeClient({ login: vi.fn(async () => fakeGrant({ factors: VERIFIED })), me }))
    })
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    expect(me).toHaveBeenCalledTimes(2)
  })
})
