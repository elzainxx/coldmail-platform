import { afterEach, describe, expect, it, vi } from 'vitest'
import { AuthError } from './sessionClient.ts'
import { qrImageSrc, verifiedTotpFactor, verifyFreshMfa } from './mfa.ts'
import { session } from './session.ts'
import { fakeClient, fakeGrant, resetForTest, signInForTest } from '../test/helpers.tsx'

afterEach(() => {
  resetForTest()
})

describe('verifiedTotpFactor', () => {
  it('is the first TOTP factor that is verified', () => {
    expect(
      verifiedTotpFactor([
        { id: 'a', type: 'totp', status: 'unverified' },
        { id: 'b', type: 'phone', status: 'verified' },
        { id: 'c', type: 'totp', status: 'verified' },
        { id: 'd', type: 'totp', status: 'verified' },
      ]),
    ).toEqual({ id: 'c', type: 'totp', status: 'verified' })
  })

  it('paired control: none when there is no factor, or only unverified ones, or only another type', () => {
    expect(verifiedTotpFactor([])).toBeNull()
    expect(verifiedTotpFactor([{ id: 'a', type: 'totp', status: 'unverified' }])).toBeNull()
    expect(verifiedTotpFactor([{ id: 'b', type: 'phone', status: 'verified' }])).toBeNull()
  })
})

describe('qrImageSrc: what may go in <img src>', () => {
  const SVG = '<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><rect width="10" height="10"/></svg>'

  it('an SVG document becomes an SVG data URI that decodes back to the same document', () => {
    const src = qrImageSrc(SVG)!
    expect(src.startsWith('data:image/svg+xml;utf8,')).toBe(true)
    expect(decodeURIComponent(src.slice('data:image/svg+xml;utf8,'.length))).toBe(SVG)
    expect(qrImageSrc(`  \n${SVG}\n`)).toBe(src) // surrounding space is dropped
    expect(qrImageSrc(`<?xml version="1.0"?>${SVG}`)).not.toBeNull()
  })

  it('an SVG data URI is used as it is, in each of its common forms', () => {
    for (const uri of ['data:image/svg+xml;utf8,%3Csvg%3E%3C/svg%3E', 'data:image/svg+xml;base64,PHN2Zy8+', 'data:image/svg+xml,%3Csvg%3E', 'data:image/svg+xml;charset=utf-8,%3Csvg%3E']) {
      expect(qrImageSrc(uri), uri).toBe(uri)
    }
  })

  it('paired control: anything else is refused, so it can never be an address the browser follows or a page it runs', () => {
    for (const bad of [
      '',
      '   ',
      'javascript:alert(1)',
      'https://evil.example.test/qr.svg',
      '//evil.example.test/qr.svg',
      '/qr.svg',
      'data:text/html,<script>alert(1)</script>',
      'data:image/png;base64,AAAA',
      'data:image/svg+xml', // no comma: not a data URI of the form this takes
      '<img src=x onerror=alert(1)>',
      '<div><svg></svg></div>',
      'text <svg></svg>',
    ]) {
      expect(qrImageSrc(bad), bad).toBeNull()
    }
  })

  it('markup with a script in it still only ever becomes an image address (an <img> runs no script); the value is encoded, not interpreted', () => {
    const hostile = '<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>'
    const src = qrImageSrc(hostile)!
    expect(src.startsWith('data:image/svg+xml;utf8,')).toBe(true)
    expect(src).not.toContain('<')
    expect(src).not.toContain('"')
  })
})

describe('verifyFreshMfa', () => {
  it('calls the verify route with the factor and the code, and REPLACES the token set in memory (the next call carries the new token)', async () => {
    const client = await signInForTest()
    const before = session.getAccessToken()
    vi.mocked(client.mfaVerify).mockResolvedValueOnce(fakeGrant({ aal: 'aal2', factors: [{ id: 'f1', type: 'totp', status: 'verified' }] }))
    await verifyFreshMfa('f1', '654321')
    expect(client.mfaVerify).toHaveBeenCalledWith(before, 'f1', '654321')
    expect(session.getAccessToken()).not.toBe(before)
    expect(session.getSnapshot()).toMatchObject({ aal: 'aal2', factors: [{ id: 'f1', type: 'totp', status: 'verified' }] })
  })

  it('paired control: a wrong code is rejected as mfa_invalid_code and the token set is untouched', async () => {
    const client = await signInForTest(fakeClient({ mfaVerify: vi.fn(async () => Promise.reject(new AuthError('mfa_invalid_code', 400))) }))
    const before = session.getAccessToken()
    await expect(verifyFreshMfa('f1', '000000')).rejects.toMatchObject({ kind: 'mfa_invalid_code' })
    expect(session.getAccessToken()).toBe(before)
    expect(session.getSnapshot().aal).toBe('aal1')
    expect(client.mfaVerify).toHaveBeenCalledTimes(1)
  })
})
