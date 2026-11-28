// What the specs of the module operations and of the module 3 break-glass share on the API side (Phase 7, chunk C13, specs part 4: admin-modules, admin-modules-a11y, admin-breakglass): the break-glass
// CANARY, a module 3 account that holds it, and the small reads of the admin API the three specs make again and again. The browser side is support/modules-ui.ts.
//
// THE CANARY. The stage minted ONE SMTP password for the run (tests/harness/e2e/stage.sh e2e_mint_canary: 'bgcanary-' and 32 hexadecimal digits, masked, in no compose file, no env file and no container's
// environment) and wrote it into the fixtures file. The specs give it to the module 3 account they make, ask the break-glass screen to reveal it, and look for it EVERYWHERE ELSE: on every other page and
// response, in the audit log and its export, in the page's address, title, storage and console, and (the stage does this after the run) in the logs of the platform, the TLS edge, module 3, its workers and GoTrue
// and in every artifact. This file is the ONE place that reads it from the fixtures file (a gate in tests/harness/e2e/stage-selftest.sh holds it to that).
//
// WHAT THIS FILE MUST NEVER DO: print the canary, put it in an assertion message, or build a message from it. A spec compares it as a BOOLEAN (`value === canaryPassword()`), and a failing assertion then says what the
// boolean means ("the revealed password is the one the account was made with"), never the value (the stage refuses a run whose output holds it).
//
// THE ACCOUNT IS MADE WITH A REQUEST CONTEXT THE SPEC OPENED ITSELF (support/modules-ui.ts `openApi`), never with the `request` fixture: the fixture's calls are recorded in the trace of a failed test, and the
// request that made the account carries the canary. The three specs also switch their traces and failure pictures off (`test.use`), so no artifact holds it; the stage empties the artifacts directory when one does.
import type { APIRequestContext } from '@playwright/test'
import type { AccountEvent, AccountEventsPage, AccountsPage, AccountsQuery, ConfigList, ModuleAccount, ModulePool, ModulesHealth, OperatedModule, PoolsPage } from '../../src/api/adminTypesModules.ts'
import type { AdminApi, Query } from './admin.ts'
import { ALIGNED_DOMAIN, accountAt, addAccount, removeAccount } from './m3-accounts.ts'
import { CANARY_SHAPE, totpAgeSeconds } from './modules-text.ts'
import { fixtures, ready, user } from './users.ts'

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// the canary
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** The run's break-glass canary (an SMTP password) from the fixtures file. Throws, naming the rule and never the value, when the file has none or one of another shape. */
export function canaryPassword(): string {
  const v = (fixtures() as unknown as { breakglassCanary?: unknown }).breakglassCanary
  if (typeof v !== 'string' || !CANARY_SHAPE.test(v)) {
    throw new Error("the fixtures file has no break-glass canary of the minted shape ('bgcanary-' and 32 hexadecimal digits): the stage that wrote it predates the break-glass specs (tests/harness/e2e/stage.sh e2e_mint_canary)")
  }
  return v
}

/** Does the text hold the canary? A boolean, so that a failure can never quote the text (which may be a whole page). */
export const holdsCanary = (text: string): boolean => text.includes(canaryPassword())

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// a module 3 account that holds the canary
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** A module 3 account of user a that holds the canary as its SMTP password. Everything here is non-secret (the canary is read with `canaryPassword()`). */
export interface CanaryAccount {
  /** module 3's own id of the account: the one the admin API, the console and the break-glass name */
  id: string
  /** the id the user API gave it (the same account: the specs remove it with this one) */
  userApiId: string
  /** the owner: user a */
  ownerId: string
  fromAddress: string
  host: string
  port: number
  username: string
  /** the tag that made its From address and username unique to the spec and the run */
  tag: string
}

/**
 * Makes a module 3 account for user a through the USER API, with the canary as its SMTP password, and finds it in the operator API (the only place its module 3 id is certain). `request` must be a context the
 * spec opened itself (see the header); `admin` is the administrator's API (an aal2 token).
 */
export async function createCanaryAccount(request: APIRequestContext, admin: AdminApi, tag: string): Promise<CanaryAccount> {
  const session = await ready(request, 'a')
  const owner = user('a')
  const draft = accountAt(tag, ALIGNED_DOMAIN, canaryPassword())
  const made = await addAccount(request, session, draft)
  const found = (await listModuleAccounts(admin, 'm3', { user_id: owner.id })).find((a) => a.from_address === draft.from_address)
  if (found === undefined) throw new Error(`the module 3 account of the tag '${tag}' is in no list of the operator API after the user API made it`)
  return { id: found.id, userApiId: made.id, ownerId: owner.id, fromAddress: draft.from_address, host: draft.smtp_host, port: draft.smtp_port, username: draft.smtp_username, tag }
}

/** Removes the account through the user API; an account that is already gone is fine. */
export async function removeCanaryAccount(request: APIRequestContext, account: CanaryAccount): Promise<void> {
  await removeAccount(request, await ready(request, 'a'), account.userApiId)
}

// ---------------------------------------------------------------------------------------------------------------------------------------------------
// reading the operator API
// ---------------------------------------------------------------------------------------------------------------------------------------------------

/** Every account of the module that the query matches, page after page (at most 20 pages of 200). */
export async function listModuleAccounts(a: AdminApi, module: OperatedModule, query: AccountsQuery = {}): Promise<ModuleAccount[]> {
  const out: ModuleAccount[] = []
  let cursor: string | undefined
  for (let n = 0; n < 20; n++) {
    const q: Query = { limit: 200 }
    for (const [k, v] of Object.entries(query)) if (v !== undefined && k !== 'cursor' && k !== 'limit') q[k] = v as string | number | boolean
    if (cursor !== undefined && cursor !== '') q['cursor'] = cursor
    const page = await a.getJson<AccountsPage>(`/v1/admin/modules/${module}/accounts`, q)
    out.push(...page.items)
    if (page.next_cursor === '') return out
    cursor = page.next_cursor
  }
  throw new Error(`the accounts of module ${module.slice(1)} did not end after 20 pages of 200: narrow the query`)
}

export async function moduleAccount(a: AdminApi, module: OperatedModule, id: string): Promise<ModuleAccount> {
  return (await a.getJson<{ account: ModuleAccount }>(`/v1/admin/modules/${module}/accounts/${id}`)).account
}

/** The module's own history of the account, oldest first (every page). */
export async function accountEvents(a: AdminApi, module: OperatedModule, id: string): Promise<AccountEvent[]> {
  const out: AccountEvent[] = []
  let cursor: string | undefined
  for (let n = 0; n < 20; n++) {
    const page = await a.getJson<AccountEventsPage>(`/v1/admin/modules/${module}/accounts/${id}/events`, cursor === undefined || cursor === '' ? { limit: 200 } : { limit: 200, cursor })
    out.push(...page.items)
    if (page.next_cursor === '') return out
    cursor = page.next_cursor
  }
  throw new Error('the history of the account did not end after 20 pages of 200')
}

/** The pools of module 2 that the query matches (one page of up to 200: the stack holds a handful). */
export async function m2Pools(a: AdminApi, query: Query = {}): Promise<ModulePool[]> {
  return (await a.getJson<PoolsPage>('/v1/admin/modules/m2/pools', { limit: 200, ...query })).items
}

/** The settings of a module as the operator API lists them (not paged). */
export async function moduleConfig(a: AdminApi, module: OperatedModule): Promise<ConfigList['items']> {
  return (await a.getJson<ConfigList>(`/v1/admin/modules/${module}/config`)).items
}

export async function moduleHealth(a: AdminApi): Promise<ModulesHealth> {
  return a.getJson<ModulesHealth>('/v1/admin/modules/health')
}

export { totpAgeSeconds }
