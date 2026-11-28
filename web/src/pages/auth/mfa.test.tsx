// The second step: the enrol screen, the verify screen and the gate that picks between them. The real session over a fake client of the /session routes.
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StrictMode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { session } from '../../auth/session.ts'
import { AuthError, type FactorInfo, type SessionClient } from '../../auth/sessionClient.ts'
import { t } from '../../copy/index.ts'
import { fakeClient, fakeGrant, resetForTest, signInForTest } from '../../test/helpers.tsx'
import { MfaEnrollScreen } from './MfaEnrollScreen.tsx'
import { MfaGate } from './MfaGate.tsx'
import { MfaVerifyScreen } from './MfaVerifyScreen.tsx'

const VERIFIED: FactorInfo[] = [{ id: 'factor-1', type: 'totp', status: 'verified' }]
const SECRET = 'JBSWY3DPEHPK3PXP'
const SVG = '<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><rect id="qr-sentinel" width="4" height="4"/></svg>'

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
const type = (el: HTMLElement, value: string) => fireEvent.change(el, { target: { value } })

describe('the enrol screen', () => {
  it('makes ONE factor (even when the page renders twice), shows the picture as an <img>, the secret as text and one labelled code field', async () => {
    const client = await signedIn({ mfaEnroll: vi.fn(async () => ({ factorId: 'factor-9', secret: SECRET, uri: 'otpauth://totp/x', qrSvg: SVG })) })
    render(
      <StrictMode>
        <MfaEnrollScreen reason="admin" />
      </StrictMode>,
    )
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })).toBeInTheDocument()
    expect(await screen.findByTestId('mfa-secret')).toHaveTextContent(SECRET)
    expect(client.mfaEnroll).toHaveBeenCalledTimes(1)
    // the picture is an image whose address is the SVG, never markup of this page
    const img = screen.getByAltText(t('auth.mfa.enroll.qrAlt'))
    expect(img.tagName).toBe('IMG')
    expect(img.getAttribute('src')!.startsWith('data:image/svg+xml;utf8,')).toBe(true)
    expect(document.getElementById('qr-sentinel')).toBeNull()
    expect(document.body.innerHTML).not.toContain('qr-sentinel"') // not as an element, not as an attribute of one
    // the secret has its label, and is plain text a person can copy
    expect(screen.getByText(t('auth.mfa.enroll.secretLabel'))).toBeInTheDocument()
    expect(screen.getByText(t('auth.mfa.enroll.secretHint'))).toBeInTheDocument()
    // the code field
    const field = codeField()
    expect(field).toHaveAttribute('autocomplete', 'one-time-code')
    expect(field).toHaveAttribute('inputmode', 'numeric')
    expect(field).toBeRequired()
    expect(screen.getAllByLabelText(t('auth.mfa.code.label'), { exact: false })).toHaveLength(1)
  })

  it('says why it is asking, with the sentence of the reason', async () => {
    await signedIn()
    const { unmount } = render(<MfaEnrollScreen reason="admin" />)
    expect(await screen.findByText(t('auth.mfa.reason.admin'))).toBeInTheDocument()
    unmount()
    render(<MfaEnrollScreen reason="fresh" />)
    expect(await screen.findByText(t('auth.mfa.reason.fresh'))).toBeInTheDocument()
  })

  it('a picture the platform sent that is not a safe image is left out, and the secret is still there to type', async () => {
    await signedIn({ mfaEnroll: vi.fn(async () => ({ factorId: 'f', secret: SECRET, uri: 'u', qrSvg: 'javascript:alert(1)' })) })
    render(<MfaEnrollScreen reason="admin" />)
    expect(await screen.findByTestId('mfa-secret')).toHaveTextContent(SECRET)
    expect(screen.queryByAltText(t('auth.mfa.enroll.qrAlt'))).not.toBeInTheDocument()
  })

  it('the first code verifies the factor: the platform is asked with the factor and the six digits, onVerified is called, the session is aal2', async () => {
    const onVerified = vi.fn()
    const client = await signedIn({ mfaEnroll: vi.fn(async () => ({ factorId: 'factor-9', secret: SECRET, uri: 'u', qrSvg: SVG })) })
    render(<MfaEnrollScreen reason="admin" onVerified={onVerified} />)
    await screen.findByTestId('mfa-secret')
    type(codeField(), '123 456') // as the app shows it, in two groups
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    await waitFor(() => expect(onVerified).toHaveBeenCalledTimes(1))
    expect(client.mfaVerify).toHaveBeenCalledWith(expect.any(String), 'factor-9', '123456')
    expect(session.getSnapshot().aal).toBe('aal2')
    expect(session.getSnapshot().factors).toEqual(VERIFIED)
  })

  it('paired control: a wrong code shows the catalogue\'s line, empties the field, keeps the screen, and calls onVerified for nobody', async () => {
    const onVerified = vi.fn()
    await signedIn({ mfaVerify: vi.fn(async () => Promise.reject(new AuthError('mfa_invalid_code', 400))) })
    render(<MfaEnrollScreen reason="admin" onVerified={onVerified} />)
    await screen.findByTestId('mfa-secret')
    type(codeField(), '000000')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.mfa_invalid_code'))
    expect(codeField()).toHaveValue('')
    expect(codeField()).toHaveAttribute('aria-invalid', 'true')
    expect(onVerified).not.toHaveBeenCalled()
    expect(session.getSnapshot().aal).toBe('aal1')
    expect(document.body.textContent).not.toMatch(/\b[a-z]+_[a-z0-9_]+\b/) // no code word on the page
  })

  it('a code that is not six digits is not sent', async () => {
    const client = await signedIn()
    render(<MfaEnrollScreen reason="admin" />)
    await screen.findByTestId('mfa-secret')
    for (const bad of ['', '12345', '1234567', 'abcdef', '12 34']) {
      type(codeField(), bad)
      fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
      expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.mfa.code.missing'))
    }
    expect(client.mfaVerify).not.toHaveBeenCalled()
  })

  it('when the factor cannot be made the screen says so in words and Try again makes one', async () => {
    const enroll = vi.fn<SessionClient['mfaEnroll']>()
    enroll.mockRejectedValueOnce(new AuthError('auth_unavailable', 503))
    enroll.mockResolvedValueOnce({ factorId: 'f', secret: SECRET, uri: 'u', qrSvg: SVG })
    await signedIn({ mfaEnroll: enroll })
    render(<MfaEnrollScreen reason="admin" />)
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.mfa.enroll.failed'))
    expect(screen.getByRole('alert')).toHaveTextContent(t('auth.error.auth_unavailable'))
    expect(screen.queryByTestId('mfa-secret')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: t('common.retry') }))
    expect(await screen.findByTestId('mfa-secret')).toBeInTheDocument()
    expect(enroll).toHaveBeenCalledTimes(2)
  })

  it('the secret and the code are in no storage, no address and no console line', async () => {
    const logs = (['log', 'info', 'warn', 'error', 'debug'] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}))
    const setItem = vi.spyOn(Storage.prototype, 'setItem')
    await signedIn({ mfaEnroll: vi.fn(async () => ({ factorId: 'f', secret: SECRET, uri: 'otpauth://totp/x?secret=' + SECRET, qrSvg: SVG })) })
    render(<MfaEnrollScreen reason="admin" />)
    await screen.findByTestId('mfa-secret')
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.enroll.submit') }))
    await waitFor(() => expect(session.getSnapshot().aal).toBe('aal2'))
    expect(setItem).not.toHaveBeenCalled()
    expect(window.location.href).not.toContain(SECRET)
    expect(window.location.href).not.toContain('123456')
    expect(logs.flatMap((s) => s.mock.calls).flat().join(' ')).not.toMatch(new RegExp(`${SECRET}|123456`))
    for (const s of logs) s.mockRestore()
    setItem.mockRestore()
  })
})

describe('the verify screen', () => {
  it('asks for one code, with a label, a numeric keyboard and the one-time-code hint; the right code calls the platform with the factor and onVerified', async () => {
    const onVerified = vi.fn()
    const client = await signedIn({}, { factors: VERIFIED })
    render(<MfaVerifyScreen reason="admin" onVerified={onVerified} />)
    expect(screen.getByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
    expect(screen.getByText(t('auth.mfa.reason.admin'))).toBeInTheDocument()
    const field = codeField()
    expect(field).toHaveAttribute('autocomplete', 'one-time-code')
    expect(field).toHaveAttribute('inputmode', 'numeric')
    expect(field).toHaveAccessibleDescription(t('auth.mfa.code.hint'))
    type(field, '654321')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    await waitFor(() => expect(onVerified).toHaveBeenCalledTimes(1))
    expect(client.mfaVerify).toHaveBeenCalledWith(expect.any(String), 'factor-1', '654321')
  })

  it('uses the factor it is given, else the first verified TOTP factor of the session', async () => {
    const client = await signedIn({}, { factors: [{ id: 'unverified', type: 'totp', status: 'unverified' }, { id: 'the-one', type: 'totp', status: 'verified' }] })
    const { unmount } = render(<MfaVerifyScreen reason="fresh" />)
    type(codeField(), '111111')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    await waitFor(() => expect(client.mfaVerify).toHaveBeenCalledTimes(1))
    expect(vi.mocked(client.mfaVerify).mock.calls[0]![1]).toBe('the-one')
    unmount()
    render(<MfaVerifyScreen reason="fresh" factorId="given" />)
    type(codeField(), '222222')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    await waitFor(() => expect(client.mfaVerify).toHaveBeenCalledTimes(2))
    expect(vi.mocked(client.mfaVerify).mock.calls[1]![1]).toBe('given')
  })

  it('paired control: a wrong code is the catalogue\'s line, the field is emptied and nothing changed; the "fresh" reason has its own sentence', async () => {
    const onVerified = vi.fn()
    await signedIn({ mfaVerify: vi.fn(async () => Promise.reject(new AuthError('mfa_invalid_code', 400))) }, { factors: VERIFIED, aal: 'aal2' })
    const before = session.getAccessToken()
    render(<MfaVerifyScreen reason="fresh" onVerified={onVerified} />)
    expect(screen.getByText(t('auth.mfa.reason.fresh'))).toBeInTheDocument()
    type(codeField(), '000000')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.mfa_invalid_code'))
    expect(codeField()).toHaveValue('')
    expect(onVerified).not.toHaveBeenCalled()
    expect(session.getAccessToken()).toBe(before)
  })

  it('a user with no factor cannot be asked: it says the generic line instead of calling the platform', async () => {
    const client = await signedIn()
    render(<MfaVerifyScreen reason="admin" />)
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    expect(await screen.findByRole('alert')).toHaveTextContent(t('auth.error.unknown'))
    expect(client.mfaVerify).not.toHaveBeenCalled()
  })
})

describe('the gate', () => {
  it('no verified factor: the enrol screen, and the children are NOT rendered', async () => {
    const client = await signedIn()
    render(
      <MfaGate reason="admin">
        <p>the admin area</p>
      </MfaGate>,
    )
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })).toBeInTheDocument()
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    expect(client.mfaEnroll).toHaveBeenCalledTimes(1)
  })

  it('a factor that is only unverified is still "no factor": it enrols', async () => {
    await signedIn({}, { factors: [{ id: 'f', type: 'totp', status: 'unverified' }] })
    render(<MfaGate reason="admin" />)
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.mfa.enroll.title') })).toBeInTheDocument()
  })

  it('a verified factor at aal1: the verify screen, no factor is made, the children are NOT rendered', async () => {
    const client = await signedIn({}, { factors: VERIFIED })
    render(
      <MfaGate reason="admin">
        <p>the admin area</p>
      </MfaGate>,
    )
    expect(screen.getByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    expect(client.mfaEnroll).not.toHaveBeenCalled()
  })

  it('a verified code opens it: onVerified is called ONCE, and the children appear', async () => {
    const onVerified = vi.fn()
    await signedIn({}, { factors: VERIFIED })
    render(
      <MfaGate reason="admin" onVerified={onVerified}>
        <p>the admin area</p>
      </MfaGate>,
    )
    expect(onVerified).not.toHaveBeenCalled()
    type(codeField(), '123456')
    fireEvent.click(screen.getByRole('button', { name: t('auth.mfa.verify.submit') }))
    expect(await screen.findByText('the admin area')).toBeInTheDocument()
    expect(onVerified).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).not.toBeInTheDocument()
  })

  it('an aal2 session goes straight through (and calls onVerified at once), with no screen and no call', async () => {
    const onVerified = vi.fn()
    const client = await signedIn({}, { factors: VERIFIED, aal: 'aal2' })
    render(
      <MfaGate reason="admin" onVerified={onVerified}>
        <p>the admin area</p>
      </MfaGate>,
    )
    expect(screen.getByText('the admin area')).toBeInTheDocument()
    await waitFor(() => expect(onVerified).toHaveBeenCalledTimes(1))
    expect(client.mfaEnroll).not.toHaveBeenCalled()
    expect(client.mfaVerify).not.toHaveBeenCalled()
    expect(screen.queryByLabelText(t('auth.mfa.code.label'), { exact: false })).not.toBeInTheDocument()
  })

  it('a new sign in starts at aal1 again: the gate closes, and it asks again', async () => {
    await signedIn({}, { factors: VERIFIED, aal: 'aal2' })
    render(
      <MfaGate reason="admin">
        <p>the admin area</p>
      </MfaGate>,
    )
    expect(screen.getByText('the admin area')).toBeInTheDocument()
    await act(async () => {
      await session.signOut()
      await signInForTest(fakeClient({ login: vi.fn(async () => fakeGrant({ factors: VERIFIED })) }))
    })
    expect(screen.queryByText('the admin area')).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1, name: t('auth.mfa.verify.title') })).toBeInTheDocument()
  })
})
