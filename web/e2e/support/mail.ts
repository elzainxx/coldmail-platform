// The mail GoTrue sends in the e2e stack, read as a person's mail client would: the invite the admin console just sent, the recovery mail of "forgot password".
//
// WHERE THE MAIL GOES. GoTrue (Supabase Auth) sends ITS mail (invite, recovery, ...) by SMTP, and the invite of the admin console is such a mail: the platform asks GoTrue's admin route (POST /invite) to invite an
// address, and GoTrue mails the link. In this stack GoTrue's SMTP host is `e2e-mail` (tests/harness/docker-compose.e2e.yml), a Mailpit of its own, plain SMTP on 1025 with no TLS and no credential, and its
// HTTP API is `E2E_MAIL_URL` (http://e2e-mail:8025), on the private network only. It receives nothing but GoTrue's mail. It is NOT the modules' sink (support/sink.ts: modules 2 and 3 deliver to the controllable
// sink smtp-ctl; Mailpit `smtp-sink` is module 3's own): a spec that wants an unsubscribe link reads the controllable sink, a spec that wants an invite or a recovery link reads THIS.
//
// The stage's own users (a, b, c, s and the admin cast) do NOT arrive here: the stage makes them with GoTrue's admin routes, which send no mail (`invite_link` of the fixtures is minted by generate_link). Only
// what the platform asks GoTrue to mail during the run does.
//
//   const before = await mailCount(request, address)         BEFORE the click that sends the mail
//   ... the console invites `address` ...
//   const link = await actionLink(request, address, 'invite', { after: before })      the link of the mail that came after, opened with page.goto(link)
//
// GoTrue writes the link into an HTML part (`<a href="...">`) with the ampersands entity-escaped (it is a Go html/template): `linkOf` decodes them. The link is a SECRET of the run (it signs a user in): it is
// returned to the spec and never put in an error message, an assertion message or a log line (the stage refuses a run whose output holds a JWT-shaped string, and the link's token is opened by the browser).
import type { APIRequestContext } from '@playwright/test'
import { authUrl, need } from './env.ts'

/** Mailpit's HTTP API (plain http, private network only). */
export const mailUrl = (): string => need('E2E_MAIL_URL').replace(/\/+$/, '')

export interface MailAddress {
  Name?: string
  Address: string
}

/** One message as Mailpit lists it (the list answers no body: `readMail` fetches it). Field names are Mailpit's. */
interface MailpitSummary {
  ID: string
  Subject: string
  Created: string
  To?: MailAddress[]
}

/** One message, read. `to` lower case. */
export interface Mail {
  id: string
  to: string[]
  subject: string
  /** the instant Mailpit received it (ISO 8601) */
  created: string
  /** the HTML part as Mailpit decoded it ('' when the message has none) */
  html: string
  /** the text part ('' when the message has none: GoTrue's default templates are HTML only) */
  text: string
}

async function mailGet<T>(request: APIRequestContext, path: string, params?: Record<string, string | number>): Promise<T> {
  const res = await request.get(`${mailUrl()}${path}`, params === undefined ? {} : { params })
  if (res.status() !== 200) throw new Error(`the mail sink answered ${res.status()} to GET ${path.replace(/\/[^/]*$/, '/…')}: it is not the Mailpit the stage started (E2E_MAIL_URL)`)
  return (await res.json()) as T
}

/** The summaries of the messages addressed to `address` (case-insensitive), NEWEST first, whatever their number (paged by 100, at most 1000 scanned). */
async function summariesTo(request: APIRequestContext, address: string): Promise<MailpitSummary[]> {
  const want = address.trim().toLowerCase()
  const out: MailpitSummary[] = []
  for (let start = 0; start < 1000; start += 100) {
    const body = await mailGet<{ messages?: MailpitSummary[] }>(request, '/api/v1/messages', { start, limit: 100 })
    const page = body.messages ?? []
    out.push(...page.filter((m) => (m.To ?? []).some((t) => t.Address.toLowerCase() === want)))
    if (page.length < 100) break
  }
  return out
}

/** How many messages have reached the address so far: take it BEFORE the action that sends one, and pass it as `after`. */
export async function mailCount(request: APIRequestContext, address: string): Promise<number> {
  return (await summariesTo(request, address)).length
}

/** One message with its parts. */
export async function readMail(request: APIRequestContext, id: string): Promise<Mail> {
  if (!/^[A-Za-z0-9_-]{1,64}$/.test(id)) throw new Error('the mail sink gave a message id of a shape this helper does not read')
  const m = await mailGet<{ ID: string; Subject?: string; Created?: string; Date?: string; To?: MailAddress[]; HTML?: string; Text?: string }>(request, `/api/v1/message/${id}`)
  return { id: m.ID, to: (m.To ?? []).map((t) => t.Address.toLowerCase()), subject: m.Subject ?? '', created: m.Created ?? m.Date ?? '', html: m.HTML ?? '', text: m.Text ?? '' }
}

export interface WaitOptions {
  /** the count of messages the address had BEFORE the action (`mailCount`): only a message beyond it counts. Default 0: any message. */
  after?: number
  /** a pattern the subject must match (default: any) */
  subject?: RegExp
  timeoutMs?: number
}

/** Polls until a message beyond `after` (and matching `subject`) has reached the address, and returns the NEWEST such message, read. Throws, naming the address's count and never a body, on the deadline. */
export async function waitForMail(request: APIRequestContext, address: string, options: WaitOptions = {}): Promise<Mail> {
  const after = options.after ?? 0
  const deadline = Date.now() + (options.timeoutMs ?? 30_000)
  let seen = 0
  for (;;) {
    const all = await summariesTo(request, address) // newest first
    seen = all.length
    const fresh = all.slice(0, Math.max(0, all.length - after)) // the ones that came after the first `after`
    const hit = fresh.find((m) => options.subject === undefined || options.subject.test(m.Subject))
    if (hit !== undefined) return readMail(request, hit.ID)
    if (Date.now() > deadline) {
      throw new Error(
        `no new message reached the address within ${options.timeoutMs ?? 30_000} ms (it had ${after} before, ${seen} now): GoTrue's mail did not arrive at the mail sink (GOTRUE_SMTP_HOST of the stack's GoTrue, or the platform's invite/recovery call failed)`,
      )
    }
    await new Promise((r) => setTimeout(r, 400))
  }
}

/** The HTML entities Go's html/template writes into an attribute: `&amp;`, `&#43;`, `&#39;`, `&#34;`, `&lt;`, `&gt;`, and any numeric one. */
export function decodeEntities(s: string): string {
  return s
    .replace(/&#x([0-9a-f]+);/gi, (_, h: string) => String.fromCodePoint(parseInt(h, 16)))
    .replace(/&#(\d+);/g, (_, d: string) => String.fromCodePoint(parseInt(d, 10)))
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&apos;/g, "'")
    .replace(/&amp;/g, '&')
}

export type LinkKind = 'invite' | 'recovery'

/**
 * The link of the given kind in a message's HTML: the `href` of an anchor whose address is GoTrue's `/verify?token=...&type=<kind>...`. It must start with the GoTrue address the stack publishes
 * (E2E_GOTRUE_URL, `https://auth.harness.test/auth/v1`): a link under another host means GoTrue was told another external URL. Throws (naming the kind, never the link) when there is none.
 */
export function linkOf(html: string, kind: LinkKind): string {
  const hrefs = [...html.matchAll(/href\s*=\s*"([^"]+)"/gi)].map((m) => decodeEntities(m[1] ?? ''))
  const link = hrefs.find((h) => /\/verify\?/.test(h) && new RegExp(`[?&]type=${kind}(&|$)`).test(h))
  if (link === undefined) throw new Error(`the message holds no ${kind} link (an anchor to GoTrue's /verify with type=${kind})`)
  if (!link.startsWith(`${authUrl()}/verify?`)) {
    throw new Error(`the ${kind} link does not start with the GoTrue address of the stack (E2E_GOTRUE_URL): GoTrue built it from another external URL or mailer path`)
  }
  return link
}

/** Waits for the mail that came after `after` and returns its `kind` link (the one a user would click). */
export async function actionLink(request: APIRequestContext, address: string, kind: LinkKind, options: WaitOptions = {}): Promise<string> {
  const mail = await waitForMail(request, address, options)
  return linkOf(mail.html !== '' ? mail.html : mail.text, kind)
}
