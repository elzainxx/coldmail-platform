// The banner that is ALWAYS visible while an administrator views the app as a user (Phase 7, decision 12). It sits in AppFrame, above the navigation of every page (the admin pages too), so no
// screen can hide it. It says in words WHO is being viewed, that the view is READ-ONLY and how long is left, and has the End button.
//
//   - The countdown is drawn every 30 seconds and is not announced (aria-live off); a separate polite line says "5 minutes left" and "less than a minute left" once each, so a screen reader
//     hears two sentences in a window, not one per tick.
//   - Every tick also asks the platform whether the window is still open (GET /v1/admin/impersonations/current): a window that ran out by the DATABASE's clock, or that was ended in another
//     tab, is dropped here (the header goes off, a notice says so, and the administrator is back at /admin/users). The browser's clock only draws the countdown; it never ends a view.
//   - After a reload the view is gone from memory: once per sign-in, for an administrator whose session is aal2, the platform is asked whether a window is open and, if so, it is taken up
//     again (pages/admin/monitor/impersonation.ts). The page tree is keyed by the view (ImpersonationKey, wrapped by shell/Layout.tsx), so every screen then asks again as the user.
//   - End calls POST .../end and only then turns the header off, so a failed end leaves the view (and the banner) as they were, with the reason shown.
import { useEffect, useRef, useState } from 'react'
import { adminImpersonationApi } from '../api/adminImpersonation.ts'
import { isAbortError, type ApiError } from '../api/errors.ts'
import { useAdminStatus } from '../auth/useAdmin.ts'
import { useSession } from '../auth/useSession.ts'
import { errorReference, errorText, t } from '../copy/index.ts'
import { dismissImpersonationNotice, endBecauseInvalid, finishImpersonation, restoreImpersonation, useImpersonation } from '../pages/admin/monitor/impersonation.ts'
import { asApiError } from '../pages/jobs/useRemote.ts'
import { navigate } from '../router.tsx'
import { Button, StatusDot } from '../ui/index.ts'

/** How often the countdown is drawn and the platform is asked whether the window is still open. */
export const BANNER_TICK_MS = 30_000

/** Minutes left, rounded up (a window of 30 minutes starts at 30); 0 once the time has run out. */
function minutesLeft(expiresAt: string, now: number): number {
  const end = Date.parse(expiresAt)
  if (Number.isNaN(end)) return 0
  return Math.max(0, Math.ceil((end - now) / 60_000))
}

function remainingText(minutes: number): string {
  if (minutes <= 0) return t('admin.impersonation.banner.expired')
  if (minutes <= 1) return t('admin.impersonation.banner.lessThanOne')
  return t('admin.impersonation.banner.remaining', { n: minutes })
}

function ActiveBanner({ id, email, expiresAt }: { id: string; email: string; expiresAt: string }) {
  const [now, setNow] = useState(() => Date.now())
  const [announcement, setAnnouncement] = useState('')
  const [ending, setEnding] = useState(false)
  const [error, setError] = useState<ApiError | null>(null)
  const endingRef = useRef(false)
  const minutes = minutesLeft(expiresAt, now)

  // the tick: draw the countdown, and ask the platform whether the window is still the one open
  useEffect(() => {
    const controller = new AbortController()
    const timer = setInterval(() => {
      setNow(Date.now())
      adminImpersonationApi.current({ signal: controller.signal }).then(
        (answer) => {
          if (controller.signal.aborted || endingRef.current) return
          if ((answer?.impersonation ?? null)?.id !== id) endBecauseInvalid()
        },
        () => {
          // the question could not be asked or was refused: the window is left as it is, and the next tick asks again
        },
      )
    }, BANNER_TICK_MS)
    return () => {
      clearInterval(timer)
      controller.abort()
    }
  }, [id])

  // two announcements in a window, not one per tick: when it first reaches 5 minutes, and when it first reaches the last minute
  const previous = useRef<number | null>(null)
  useEffect(() => {
    const before = previous.current
    previous.current = minutes
    if (before === null) return
    if (minutes <= 1 && before > 1) setAnnouncement(t('admin.impersonation.banner.announce1'))
    else if (minutes <= 5 && before > 5) setAnnouncement(t('admin.impersonation.banner.announce5'))
  }, [minutes])

  const end = async () => {
    if (endingRef.current) return // one request at a time
    endingRef.current = true
    setEnding(true)
    setError(null)
    try {
      await adminImpersonationApi.end(id)
    } catch (e) {
      if (isAbortError(e)) {
        endingRef.current = false
        setEnding(false)
        return
      }
      const err = asApiError(e)
      // a window the platform no longer knows (it ran out, or was ended in another tab) is over: that is what End was for
      if (err.status !== 404) {
        endingRef.current = false
        setEnding(false)
        setError(err)
        return
      }
    }
    finishImpersonation('ended')
    navigate('/admin/users')
  }

  return (
    <div
      role="status"
      // a status region is read whole when anything in it changes, unless it says otherwise: only the line put in the polite part below is to be read
      aria-atomic="false"
      data-testid="impersonation-banner"
      className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-status-risky-dot bg-status-risky-bg px-6 py-3 text-base text-status-risky"
    >
      <p className="flex items-center gap-2 font-semibold">
        <StatusDot status="risky" size={10} />
        {t('admin.impersonation.banner.viewing', { email })}
      </p>
      <p>{t('admin.impersonation.banner.readOnly')}</p>
      <p aria-live="off">{remainingText(minutes)}</p>
      {/* in the banner from the start and empty: what is put in it at 5 minutes and at the last minute is read out politely */}
      <span aria-live="polite" className="sr-only">
        {announcement}
      </span>
      {error !== null && (
        <span role="alert">
          {errorText(error)} {errorReference(error)}
        </span>
      )}
      <Button size="sm" className="ml-auto" onClick={() => void end()} busy={ending}>
        {t('admin.impersonation.banner.end')}
      </Button>
    </div>
  )
}

function EndedNotice() {
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b border-hairline bg-surface-sunk px-6 py-3 text-base text-ink">
      <p>{t('admin.impersonation.ended.notice')}</p>
      <Button size="sm" className="ml-auto" onClick={dismissImpersonationNotice}>
        {t('admin.impersonation.ended.dismiss')}
      </Button>
    </div>
  )
}

export function ImpersonationBanner() {
  const view = useImpersonation()
  const { aal } = useSession()
  const { isAdmin } = useAdminStatus()

  // Once per sign-in, for an administrator who has passed the second factor: is a view already open (a reload forgets it)? Only the first call does anything.
  useEffect(() => {
    if (aal === 'aal2' && isAdmin) void restoreImpersonation()
  }, [aal, isAdmin])

  if (view.current !== null) {
    // keyed by the window: another view starts its countdown and its announcements from nothing
    return <ActiveBanner key={view.current.id} id={view.current.id} email={view.current.user.email} expiresAt={view.current.expires_at} />
  }
  return view.notice === 'ended' ? <EndedNotice /> : null
}
