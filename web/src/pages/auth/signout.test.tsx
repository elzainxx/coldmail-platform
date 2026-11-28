// The sign-in page after a sign out the platform never confirmed (Docs/session-api.md, POST /session/logout): the httpOnly cookie is cleared by the platform's answer and by nothing else,
// so a logout that never got there leaves the cookie, and a reload would sign the user straight back in. The page says so, in plain words, and offers "Sign out again". The real session
// over a fake client of the /session routes; the timers are fake so that the one retry does not take a second of the test.
import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SIGN_IN_PATH } from '../../auth/paths.ts'
import { session } from '../../auth/session.ts'
import { AuthError, type SessionClient } from '../../auth/sessionClient.ts'
import { t } from '../../copy/index.ts'
import { fakeClient, renderApp, resetForTest, signInForTest } from '../../test/helpers.tsx'

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  resetForTest()
})
afterEach(() => {
  vi.useRealTimers()
  resetForTest()
})

const NOTICE = () => t('auth.notice.signOutUnconfirmed')
const AGAIN = () => t('auth.signOutAgain.button')

/** Sign in with a client whose logout is `logout`, sign out (the retry included), and show the sign-in page. */
async function signedOutPage(logout: SessionClient['logout']): Promise<SessionClient> {
  const client = await signInForTest(fakeClient({ logout: vi.fn(logout) }))
  const done = session.signOut()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(5_000)
  })
  await done
  renderApp(SIGN_IN_PATH)
  return client
}

const dropped = async () => {
  throw new AuthError('network', 0)
}

describe('the sign-in page after a sign out that was not confirmed', () => {
  it('says so in plain words, offers "Sign out again", and still shows the sign-in form', async () => {
    const client = await signedOutPage(dropped)
    expect(client.logout).toHaveBeenCalledTimes(2) // the ask and its one retry
    expect(await screen.findByText(NOTICE())).toBeInTheDocument()
    expect(NOTICE()).toBe(
      'We could not confirm that you were signed out on this device. Someone using this browser may still be signed in. Connect to the internet and sign out again.',
    )
    expect(screen.getByRole('button', { name: AGAIN() })).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 1, name: t('auth.signIn.title') })).toBeInTheDocument()
    expect(screen.getByLabelText(t('auth.field.email'), { exact: false })).toBeInTheDocument()
    expect(session.getAccessToken()).toBeNull()
    expect(screen.queryByText(t('auth.notice.sessionEnded'))).toBeNull() // it is not the "your session ended" notice
  })

  it('paired control: after a CONFIRMED logout there is no notice and no button', async () => {
    const client = await signedOutPage(async () => {})
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.signIn.title') })).toBeInTheDocument()
    expect(screen.queryByText(NOTICE())).toBeNull()
    expect(screen.queryByRole('button', { name: AGAIN() })).toBeNull()
  })

  it('a dropped request that succeeds on the retry shows no notice either (paired control)', async () => {
    const client = await signInForTest(fakeClient({ logout: vi.fn().mockRejectedValueOnce(new AuthError('network', 0)).mockResolvedValue(undefined) }))
    const done = session.signOut()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_000)
    })
    await done
    renderApp(SIGN_IN_PATH)
    expect(client.logout).toHaveBeenCalledTimes(2)
    expect(await screen.findByRole('heading', { level: 1, name: t('auth.signIn.title') })).toBeInTheDocument()
    expect(screen.queryByText(NOTICE())).toBeNull()
  })

  it('the notice appears on a page that is already open, as soon as the retry gives up (the user is sent to the sign-in page at once, the answer comes later)', async () => {
    const client = await signInForTest(fakeClient({ logout: vi.fn(dropped) }))
    void session.signOut()
    renderApp(SIGN_IN_PATH) // what the sign-out button does: the page is shown at once
    expect(screen.queryByText(NOTICE())).toBeNull()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000)
    })
    expect(await screen.findByText(NOTICE())).toBeInTheDocument()
    expect(client.logout).toHaveBeenCalledTimes(2)
  })

  it('"Sign out again" asks the platform once more, and a 204 removes the notice and the button', async () => {
    const client = await signedOutPage(dropped)
    vi.mocked(client.logout).mockReset()
    vi.mocked(client.logout).mockResolvedValueOnce(undefined)
    fireEvent.click(await screen.findByRole('button', { name: AGAIN() }))
    await waitFor(() => expect(screen.queryByText(NOTICE())).toBeNull())
    expect(client.logout).toHaveBeenCalledTimes(1)
    expect(client.logout).toHaveBeenCalledWith() // the cookie alone authenticates it: no token, no argument
    expect(screen.queryByRole('button', { name: AGAIN() })).toBeNull()
    expect(session.getSnapshot().endedBecause).toBeNull()
  })

  it('a 401 no_session answer removes the notice too (there is no session to end)', async () => {
    const client = await signedOutPage(dropped)
    vi.mocked(client.logout).mockReset()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('no_session', 401))
    fireEvent.click(await screen.findByRole('button', { name: AGAIN() }))
    await waitFor(() => expect(screen.queryByText(NOTICE())).toBeNull())
  })

  it('when the platform cannot be reached again the notice STAYS, says so, and the button is usable once more; the next success removes it', async () => {
    const client = await signedOutPage(dropped)
    vi.mocked(client.logout).mockReset()
    vi.mocked(client.logout).mockRejectedValueOnce(new AuthError('network', 0)).mockResolvedValueOnce(undefined)
    fireEvent.click(await screen.findByRole('button', { name: AGAIN() }))
    expect(await screen.findByText(t('auth.signOutAgain.failed'))).toBeInTheDocument()
    expect(screen.getByText(NOTICE())).toBeInTheDocument()
    const button = screen.getByRole('button', { name: AGAIN() })
    expect(button).not.toHaveAttribute('aria-busy')
    fireEvent.click(button)
    await waitFor(() => expect(screen.queryByText(NOTICE())).toBeNull())
    expect(screen.queryByText(t('auth.signOutAgain.failed'))).toBeNull()
    expect(client.logout).toHaveBeenCalledTimes(2)
  })

  it('while the ask is out the button is busy and a second click asks nobody', async () => {
    const client = await signedOutPage(dropped)
    vi.mocked(client.logout).mockReset()
    let answer: () => void = () => {}
    vi.mocked(client.logout).mockImplementationOnce(() => new Promise<void>((resolve) => (answer = resolve)))
    fireEvent.click(await screen.findByRole('button', { name: AGAIN() }))
    const busy = await screen.findByRole('button', { name: t('auth.signOutAgain.working') })
    expect(busy).toHaveAttribute('aria-busy', 'true')
    fireEvent.click(busy)
    expect(client.logout).toHaveBeenCalledTimes(1)
    await act(async () => {
      answer()
    })
    await waitFor(() => expect(screen.queryByText(NOTICE())).toBeNull())
  })

  it('signing in removes the notice (the sign-in page is the same page)', async () => {
    await signedOutPage(dropped)
    expect(await screen.findByText(NOTICE())).toBeInTheDocument()
    await act(async () => {
      await session.signIn('person@example.test', 'a long enough password')
    })
    await waitFor(() => expect(screen.queryByText(NOTICE())).toBeNull())
  })

  it('nothing is stored for it: the notice is in memory, and no marker is written for a reload to find (session.test.ts: a new session starts with no notice)', async () => {
    await signedOutPage(dropped)
    expect(await screen.findByText(NOTICE())).toBeInTheDocument()
    expect(localStorage.length + sessionStorage.length).toBe(0)
    expect(document.cookie).toBe('')
  })
})
