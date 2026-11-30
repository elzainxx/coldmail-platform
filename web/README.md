# web: the customer app

React 19, TypeScript, Tailwind 4, Vite, Vitest. No UI kit, no router, no state library, no fetch wrapper from outside: all of it is in `src/` (decision 3 of
`Docs/phase-6-spec.md`). The platform serves the built app and the API from one origin, under a strict CSP (`script-src 'self'`).

```
npm run typecheck && npm run build && npm run check:css && npx vitest run     # what CI runs
node scripts/check-csp.mjs && node scripts/check-csp.mjs --selftest           # the built page holds no inline script (see "Build hygiene")
```

## The map

| Path | What |
|---|---|
| `src/design/tokens.css` | THE tokens: colour (light, dark, status), type, space, radius; no shadows (a card is a hairline ring). A page never writes a colour. The header of the file lists the vocabulary (`bg-ground`, `bg-surface`, `text-ink`, `text-stone`, `border-hairline`, `bg-primary`, `text-status-valid`, ...). `tokens.test.ts` and the gate `scripts/check-contrast.sh` compute WCAG contrast from it, for the pairs of `scripts/check-contrast-pairs.psv` |
| `src/design/fonts.css` | the three self-hosted faces (Instrument Serif, Inter, JetBrains Mono), from the `@fontsource` packages, woff2 only; Vite bundles them into `dist/assets` |
| `src/brand/` | the brand file: the product name (`name.ts`), the seal (`Seal.tsx`) and the wordmark (`Wordmark.tsx`). The name is written here and nowhere else under `web/` except the copy catalogue, which takes it from here (gate `scripts/check-brand.sh`) |
| `src/ui/` | the components (import from `src/ui/index.ts`) |
| `src/router.tsx`, `src/routes.ts` | the router and the route registry |
| `src/pages/<area>/` | one folder per area; `routes.ts` in each is **the only file that registers a page** |
| `src/copy/` | the catalogue: `common.ts`, `auth.ts`, `errors.ts` (mine) and one file per area (the area's agent) |
| `src/api/` | `client.ts` (`api.get/post/put/del`), `endpoints.ts` (one typed function per route), `types.ts`, `errors.ts`, `poll.ts` |
| `src/auth/` | the session (access token in memory; the refresh token is the platform's httpOnly cookie), the client of the platform's `/session/*` routes (`sessionClient.ts`: the browser never talks to the sign-in service), the guard, the second step (`mfa.ts`, `useAal`, `useIsAdmin`) |
| `src/shell/` | the frames (the left rail with the brand, the navigation and the account; the sign-in frame), the skip link, the theme (`theme.ts`, the toggle of the rail and `ThemeSwitch`, the Light / Dark / System control for the settings, kept per browser), the error boundary and the banners |
| `src/test/helpers.tsx` | `renderApp(path)`, `signInForTest()`, `mockApi({...})`, `resetForTest()`: for your page tests |

## Building a screen (areas: dashboard, jobs, newjob, accounts, suppressions, settings)

You touch **only** `src/pages/<your area>/` and `src/copy/<your area>.ts` (and your tests). Never `routes.ts` at the top, never `common.ts`, `errors.ts`, `ui/`.

1. **Register the page** in `src/pages/<area>/routes.ts` (`export const routes: RouteDef[] = []` is waiting for you):
   `{ path: '/jobs/:id', title: 'jobs.detail.title', element: JobDetailPage, protected: true }`. `title` is a copy key (a missing key does not compile).
   `element` is a component with no props (or `React.lazy`); read the URL with `useRoute().params`, `useSearchParams()`. **Every page of an area is `protected: true`**
   (a test fails otherwise); a protected route renders nothing, not even a flash, until the user is signed in. The navigation links to `/`, `/jobs`,
   `/new/verify`, `/new/send`, `/accounts`, `/suppressions`, `/settings`: register a page at the ones of your area (a test checks it as soon as your area has one page).
2. **Render the page's `<PageHeader title={...} />` at once**, before any data has loaded: it is the page's one `<h1>`, and the router focuses it on arrival
   (and scrolls to the top). A page with no `h1` is a page whose focus falls back to `<main>`.
3. **Write every sentence in `src/copy/<area>.ts`** under keys `<area>.…` and read it with `t('jobs.title', { count })`. `{name}` is filled from the second argument;
   for a plural write two keys. Rules `copy.test.ts` holds: no empty string, no snake_case token, no backtick, no internal word (`module`, `engine`, `slug`, `preview_stale`, the
   words of `src/copy/internal-words.json`), no API code. A key used in `src/**` that no copy file defines is a red test.
4. **Words that come from the API are not copy to invent**: `jobStatusText`, `resultStateText`, `resultReasonText`, `malformedReasonText`, `moduleText`, `addressReasonOf`,
   `fieldIssuesOf` (`src/copy/words.ts`) turn a status, a state, a reason into a sentence, and an unknown word into a generic one, never the word.
   `<StatusBadge status={jobStatusToken(job.status)} label={jobStatusText(job.status)} />` (`src/ui/status.ts`) colours the same state the same way everywhere.
5. **Call the API through `src/api/endpoints.ts`** (`jobsApi.list`, `suppressionsApi.add`, ...). Show a failure with `errorText(err)` (and `errorReference(err)` for the support
   reference); never `err.message`, never `err.code`. A template mistake is `templateProblem(err)`. Poll with `usePolling(fn, ms, { enabled })` (stops with the tab and the page).
   A confirm needs `newIdempotencyKey()` made **once per intent** and sent again on a retry. The CSV upload takes the `File` itself: `jobsApi.createCsv(file, { module, email_column })`.
   A download is `saveBlob(await jobsApi.resultsCsv(id), 'job.csv')`.
6. **Compose from `src/ui/`** and the tokens (`bg-surface` for a card, `bg-ground` for the page, `text-ink`, `text-stone`, `border-hairline`, `bg-accent`, `text-status-valid` ...; the older `bg-raised`, `text-fg`, `text-fg-muted`, `border-border` still work). The default Tailwind palette
   and the default shadows are removed on purpose. Wrap every input in `FormField`; every icon button has a required `label`; a row action opens a `ConfirmDialog` when it cannot be undone.
7. **Test it** with `renderApp('/jobs')` after `await signInForTest()` and `mockApi({ 'GET /v1/jobs': { jobs: [], next_cursor: null } })`. Find elements by role and
   accessible name (the words come from the catalogue: `t('jobs.title')`). `data-testid` only for the ones the spec lists (`job-row-<id>`, `job-status-<id>`,
   `balance-<module>`, `sample-<n>`, `preview-frame`, `results-row-<ordinal>`, `account-row-<id>`, `suppression-row-<n>`). Every test has a paired control.

## Contracts worth knowing

- **`src/api/types.ts` is the contract to reconcile.** Part 1 is verified against the Go views; part 2 (me, balances, template check, suppressions, module 3 accounts) follows the
  new sections of `Docs/jobs-api.md` as they were on 2026-11-28 while those routes were still being built. If an answer differs, fix `types.ts`, `endpoints.ts` and `copy/errors.ts` together.
  `copy.test.ts` reads the error table of `Docs/jobs-api.md` and is red until every code and every `not_allowed` reason in it has a customer line in `src/copy/errors.ts`.
- **The access token lives in memory only** (`src/auth/session.ts`); the refresh token is the platform's httpOnly cookie `__Host-coldmail_rt`, which the page cannot read (Docs/phase-7-spec.md
  decisions 1 to 4). No storage API is called anywhere except `src/shell/theme.ts` (the word "light" or "dark"): a scan fails otherwise. **A reload does not sign the user out**: before any
  screen is drawn the app calls `POST /session/refresh` once (a neutral loading state meanwhile, never the sign-in page); a 401 `no_session` shows the sign-in page, and a network failure or a 503
  shows a "cannot reach the service" screen with Try again, NOT the sign-in page. An expired token is refreshed silently a minute before `exp` and once more after a 401, through the same
  route; a refused refresh ends the session and the router guard sends the user to the sign-in page (which says why). Sign out clears the memory first and then calls `POST /session/logout`
  (the cookie routes carry `X-Platform-Csrf: 1`). A page restored from the back-forward cache is wiped.
- **The second step (TOTP)**: the session snapshot has `aal` and `factors`; `pages/auth/MfaGate.tsx` (reason `'admin'`) shows the enrol screen (QR picture as an `<img>`, the secret as text, one code
  field) or the verify screen and lets its children through at aal2; `verifyFreshMfa(factorId, code)` (`auth/mfa.ts`) replaces the token set with one whose latest verification is now (the
  break-glass). `useIsAdmin()` reads `is_admin` of `GET /v1/me` (a missing field is false). `setImpersonation(id | null)` (`api/client.ts`) makes every API call carry `X-Impersonation: <id>`.
- **An invite or reset link** lands with `#access_token=…&refresh_token=…&type=invite|recovery`: `main.tsx` reads it once, removes it from the address bar and keeps the tokens in memory
  (`auth/hash.ts`); the app then shows only the choose-a-password page, and posts the two tokens and the new password ONCE to `POST /session/set-password`, whose answer is the real session.
  Password rule: 12 to 72 characters (`auth/password.ts`), stated on the page.
- **The email links** (invite, reset) point where GoTrue's Site URL points: that must be the platform's public origin (the app sends no `redirect_to`), and the link carries the
  session in the URL hash, which the app reads once.
- **No `/config.json`, no key**: the app holds no address of the sign-in service and no key (Phase 7 decision 1); the page's `connect-src` is `'self'`. `npm run check:csp` fails a build that
  names the sign-in service or a key.
- **Light and dark**: the system preference decides until the user picks one with the toggle (`data-theme` on `<html>`, one stored word). A stored override that differs
  from the system can flash once before the first paint (no inline script is allowed to prevent it).

## Build hygiene (CSP)

`index.html` has no inline script and no inline handler; `vite.config.ts` sets `build.modulePreload.polyfill = false` and **fails the build** if the built page holds an inline
`<script>` body, a script without a `src`, an `on*=` attribute, a `javascript:` URL or anything from another origin (the same function as `scripts/check-csp.mjs`).
`check:css` still looks for `min-h-screen` (the class of the app's root element in `App.tsx`); do not remove it.

To run the CSP check in CI (needs `package.json` and `.github/workflows/web.yml`, which another agent owns): add the script `"check:csp": "node scripts/check-csp.mjs"` and two steps after
`check:css`: `npm run check:csp` and `node scripts/check-csp.mjs --selftest`.

## Decisions the spec did not name

Hand-written focus trap (not `<dialog>`); the router renders nothing while a guard redirects; `404`s of `/v1/me` are tolerated (the top bar shows no name); a refused refresh signs out,
a refresh that could not be made (offline) does not; `busy` is retried twice after `Retry-After` (never more than 5 s), no other 503 is; the forgot-password page says the same thing
whatever the platform answered about the address; sign out asks the platform to end this session only (it revokes it at the sign-in service and clears the cookie); job and result states get their colours from `ui/status.ts`, their words from `copy/common.ts`.

## Not checked here

A real browser (the `e2e` scope), the real CSP header of the Go service, a real GoTrue (the e2e scope mints the invite), the look of the pages (no screenshot is compared), screen reader speech
(roles, names and descriptions are asserted, not heard), `prefers-color-scheme` (jsdom has no media query: contrast is computed from the token file instead).
