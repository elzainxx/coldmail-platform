import { useEffect, useState } from 'react'
import { meApi } from '../api/endpoints.ts'
import { SIGN_IN_PATH } from '../auth/paths.ts'
import { session } from '../auth/session.ts'
import { t } from '../copy/index.ts'
import { navigate } from '../router.tsx'
import { Avatar, Button, cx } from '../ui/index.ts'
import { ThemeToggle } from './ThemeToggle.tsx'

/** The part of an address before the @: the only name the app has for a person (GET /v1/me returns the address and nothing else about them). */
export function localPart(email: string): string {
  const at = email.indexOf('@')
  return at > 0 ? email.slice(0, at) : email
}

export interface AccountProps {
  className?: string
}

/**
 * The account, at the bottom of the rail: an avatar with the initials, the name (the address's local part: `GET /v1/me` names nobody and no company, and the API is not changed
 * for the design), the sentence that says who is signed in, the theme toggle and the sign out button. It is in the page whatever the width; on a phone it is inside the opened menu.
 */
export function Account({ className }: AccountProps) {
  const [email, setEmail] = useState<string | null>(null)

  useEffect(() => {
    // GET /v1/me names the user. A service without the route (or a failure) just leaves the name out: the rail works without it.
    const controller = new AbortController()
    meApi
      .get({ signal: controller.signal })
      .then((me) => {
        if (typeof me?.email === 'string' && me.email !== '') setEmail(me.email)
      })
      .catch(() => {})
    return () => controller.abort()
  }, [])

  const signOut = () => {
    void session.signOut() // wipes the tokens at once (the platform is told afterwards) ...
    navigate(SIGN_IN_PATH, { replace: true }) // ... so the sign-in page is shown with nothing of the user left
  }

  return (
    <div className={cx('flex flex-col gap-4 border-t border-hairline px-4 py-5', className)}>
      {email !== null && (
        <div className="flex items-center gap-3 px-2">
          <Avatar name={localPart(email)} />
          <div className="min-w-0">
            <p className="truncate text-sm font-medium text-ink" title={localPart(email)}>
              {localPart(email)}
            </p>
            <p className="text-xs break-words text-stone" title={email}>
              {t('common.signedInAs', { email })}
            </p>
          </div>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <ThemeToggle />
        <Button variant="secondary" size="sm" onClick={signOut}>
          {t('common.signOut')}
        </Button>
      </div>
    </div>
  )
}
