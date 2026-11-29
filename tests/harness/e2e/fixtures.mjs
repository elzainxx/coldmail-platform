// fixtures.mjs — writes the fixtures file the specs read (stdout), from what the stage made, and refuses to write one that is not what the specs rely on.
//
//   E2E_TAGS="a b c s" E2E_APP_URL=... E2E_AUTH_URL=... E2E_ISSUER=... E2E_SINK_URL=... E2E_M3_SINK_HOST=... E2E_SINK_SMTP_PORT=1025 \
//   E2E_ID_a=<uuid> E2E_EMAIL_a=<address> E2E_PW_a=<password> E2E_LINK_a=<invite link> E2E_FUNDED_a=1|0 E2E_M2ACCOUNT_a=<id or empty> ... \
//   E2E_ADMINS="a b nomfa disabled" E2E_ADMIN_ID_a=<uuid> E2E_ADMIN_EMAIL_a=<address> E2E_ADMIN_PW_a=<password> E2E_ADMIN_NAME_a=<display name> E2E_ADMIN_STATE_a=active|disabled E2E_ADMIN_MFA_a=enrol|never E2E_ADMIN_CODESTATE_a=live|expired|none E2E_ADMIN_CODE_a=<32 hex digits or empty> ... \
//   E2E_BREAKGLASS_CANARY=<bgcanary- and 32 hex digits> \
//   node fixtures.mjs > fixtures.json
//
// The values come through the ENVIRONMENT of this one process, never through arguments (an argument is visible to every process of the host), and nothing is printed but the document itself: a refusal
// names the variable and the rule, never a value. The stage writes the document with `umask 077` (mode 600) into a directory the runner container mounts read-only; the document holds passwords and invite
// links of THIS run's throw-away stack, and web/e2e/README.md says so.
//
// The shape (the spec helpers, web/e2e/support/users.ts, read exactly this):
//   { "version": 1, "urls": { "app", "auth", "issuer", "sink", "m3_sink_host", "sink_smtp_port" },
//     "users": { "<tag>": { "tag", "id", "email", "password", "invite_link", "funded", "m2_account_id" } },
//     "admins": { "<tag>": { "tag", "id", "email", "display_name", "password", "active", "mfa", "code", "enrolment_code" } },
//     "breakglassCanary": "bgcanary-<32 hex digits>" }
// (Phase 7: the administrators are logins that sign in with a password at once and are rows of platform.admins; "active" is false for the one whose disabled_at the stage set; "mfa" is "enrol" for an
// administrator who may enrol a second step and "never" for the one that must never have one. Phase 8: "code" says what the stage wrote for the administrator in platform.admin_enrolment_codes ("live": a code that
// is valid now, "expired": one whose end has passed, "none": no row) and "enrolment_code" is that code as the stage minted it (32 lower-case hexadecimal characters, the platform's canonical form; the platform keeps
// only its hash), or "" when there is none. A code is single use and the stack is thrown away, but it is still a credential of the run: the stage reads every log for it. The users and the administrators are all logins: no id, address or password is shared between any two.
// "breakglassCanary" is the one SMTP password the break-glass specs give their module 3 account and look for everywhere else (web/e2e/admin-breakglass.spec.ts; the stage minted it, tests/harness/e2e/stage.sh
// e2e_mint_canary, and reads every log and artifact for it): it is in this file and in no compose file, env file or container environment, and it is never a login's password.)
// Exit status: 0 wrote the document; 1 a variable is missing or breaks its rule; 2 usage.
const env = process.env
const problems = []
const bad = (name, rule) => problems.push(`${name}: ${rule}`)
const need = (name) => {
  const v = env[name]
  if (v === undefined || v === '') {
    bad(name, 'is not set')
    return ''
  }
  return v
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/
const EMAIL = /^[a-z0-9][a-z0-9._+-]*@[a-z0-9.-]+\.[a-z]+$/
const tags = (env.E2E_TAGS ?? '').split(/\s+/).filter(Boolean)
if (tags.length === 0) {
  console.error('fixtures.mjs: E2E_TAGS names no user')
  process.exit(2)
}

const url = (name, scheme) => {
  const v = need(name)
  if (v && !new RegExp(`^${scheme}://[a-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$`).test(v)) bad(name, `must be a ${scheme} address without a query, a fragment or credentials`)
  return v.replace(/\/+$/, '')
}
const urls = {
  app: url('E2E_APP_URL', 'https'),
  auth: url('E2E_AUTH_URL', 'https'),
  issuer: url('E2E_ISSUER', 'https'),
  sink: url('E2E_SINK_URL', 'http'),
  m3_sink_host: need('E2E_M3_SINK_HOST'),
  sink_smtp_port: Number(need('E2E_SINK_SMTP_PORT')),
}
if (!Number.isInteger(urls.sink_smtp_port) || urls.sink_smtp_port < 1 || urls.sink_smtp_port > 65535) bad('E2E_SINK_SMTP_PORT', 'must be a port number')

const users = {}
const seen = { id: new Set(), email: new Set(), password: new Set() }
for (const tag of tags) {
  if (!/^[a-z][a-z0-9]*$/.test(tag)) {
    bad('E2E_TAGS', `the tag '${tag}' must be lower case letters and digits, starting with a letter`)
    continue
  }
  const id = need(`E2E_ID_${tag}`)
  const email = need(`E2E_EMAIL_${tag}`)
  const password = need(`E2E_PW_${tag}`)
  const link = need(`E2E_LINK_${tag}`)
  const funded = need(`E2E_FUNDED_${tag}`)
  if (id && !UUID.test(id)) bad(`E2E_ID_${tag}`, 'must be a lower-case uuid')
  if (email && !EMAIL.test(email)) bad(`E2E_EMAIL_${tag}`, 'must be a lower-case address')
  if (password && password.length < 16) bad(`E2E_PW_${tag}`, 'must be at least 16 characters (a minted password, never a literal)')
  if (link && !(link.startsWith(`${urls.issuer}/verify?`) && link.includes('type=invite'))) bad(`E2E_LINK_${tag}`, `must be an invite link under ${urls.issuer}/verify (GoTrue did not take API_EXTERNAL_URL, or the link is not an invite)`)
  if (funded && funded !== '1' && funded !== '0') bad(`E2E_FUNDED_${tag}`, 'must be 1 or 0')
  for (const [kind, v] of [['id', id], ['email', email], ['password', password]]) {
    if (v && seen[kind].has(v)) bad(`E2E_${kind === 'password' ? 'PW' : kind.toUpperCase()}_${tag}`, `equals another user's ${kind}: the users must be different`)
    if (v) seen[kind].add(v)
  }
  const account = env[`E2E_M2ACCOUNT_${tag}`] ?? ''
  if (funded === '1' && account === '') bad(`E2E_M2ACCOUNT_${tag}`, 'is empty for a funded user: module 2 has no sending account of this user')
  if (funded === '0' && account !== '') bad(`E2E_M2ACCOUNT_${tag}`, 'is set for a user who is not funded')
  users[tag] = { tag, id, email, password, invite_link: link, funded: funded === '1', m2_account_id: account === '' ? null : account }
}
if (!tags.some((t) => users[t]?.funded) || !tags.some((t) => users[t] && !users[t].funded)) bad('E2E_FUNDED_*', 'the fixtures need at least one funded user and one user without credits (the second is what the error-state specs sign in as)')

const adminTags = (env.E2E_ADMINS ?? '').split(/\s+/).filter(Boolean)
if (adminTags.length === 0) bad('E2E_ADMINS', "names no administrator: the admin console's specs have nobody to sign in as")
const admins = {}
const names = new Set()
const codes = new Set()
for (const tag of adminTags) {
  if (!/^[a-z][a-z0-9]*$/.test(tag)) {
    bad('E2E_ADMINS', `the tag '${tag}' must be lower case letters and digits, starting with a letter`)
    continue
  }
  if (admins[tag] !== undefined) {
    bad('E2E_ADMINS', `the tag '${tag}' is named twice`)
    continue
  }
  const id = need(`E2E_ADMIN_ID_${tag}`)
  const email = need(`E2E_ADMIN_EMAIL_${tag}`)
  const password = need(`E2E_ADMIN_PW_${tag}`)
  const displayName = need(`E2E_ADMIN_NAME_${tag}`)
  const state = need(`E2E_ADMIN_STATE_${tag}`)
  const mfa = need(`E2E_ADMIN_MFA_${tag}`)
  const codeState = need(`E2E_ADMIN_CODESTATE_${tag}`)
  const enrolmentCode = env[`E2E_ADMIN_CODE_${tag}`] ?? ''
  if (id && !UUID.test(id)) bad(`E2E_ADMIN_ID_${tag}`, 'must be a lower-case uuid')
  if (email && !EMAIL.test(email)) bad(`E2E_ADMIN_EMAIL_${tag}`, 'must be a lower-case address')
  if (password && password.length < 16) bad(`E2E_ADMIN_PW_${tag}`, 'must be at least 16 characters (a minted password, never a literal)')
  if (displayName && displayName.trim() === '') bad(`E2E_ADMIN_NAME_${tag}`, 'must not be blank (platform.admins refuses a blank display name)')
  if (displayName && names.has(displayName)) bad(`E2E_ADMIN_NAME_${tag}`, "equals another administrator's display name: the audit log could not tell them apart")
  if (displayName) names.add(displayName)
  if (state && state !== 'active' && state !== 'disabled') bad(`E2E_ADMIN_STATE_${tag}`, 'must be active or disabled')
  if (mfa && mfa !== 'enrol' && mfa !== 'never') bad(`E2E_ADMIN_MFA_${tag}`, 'must be enrol or never')
  if (codeState && !['live', 'expired', 'none'].includes(codeState)) bad(`E2E_ADMIN_CODESTATE_${tag}`, 'must be live, expired or none')
  if (codeState === 'none' && enrolmentCode !== '') bad(`E2E_ADMIN_CODE_${tag}`, 'is set for an administrator who has no code')
  if (codeState && codeState !== 'none' && !/^[0-9a-f]{32}$/.test(enrolmentCode)) bad(`E2E_ADMIN_CODE_${tag}`, 'must be 32 lower-case hexadecimal characters (a minted code, never a literal) for an administrator who has one')
  if (codeState && codeState !== 'none' && state === 'disabled') bad(`E2E_ADMIN_CODESTATE_${tag}`, 'a disabled administrator cannot have a code (the table refuses it)')
  if (mfa === 'enrol' && state === 'active' && codeState && codeState !== 'live') bad(`E2E_ADMIN_CODESTATE_${tag}`, 'an administrator who may enrol needs a live code')
  if (enrolmentCode !== '') {
    if (codes.has(enrolmentCode)) bad(`E2E_ADMIN_CODE_${tag}`, "equals another administrator's code: a code is for one administrator")
    codes.add(enrolmentCode)
  }
  for (const [kind, v] of [['id', id], ['email', email], ['password', password]]) {
    if (v && seen[kind].has(v)) bad(`E2E_ADMIN_${kind === 'password' ? 'PW' : kind.toUpperCase()}_${tag}`, `equals another login's ${kind}: the logins must be different`)
    if (v) seen[kind].add(v)
  }
  admins[tag] = { tag, id, email, display_name: displayName, password, active: state === 'active', mfa, code: codeState, enrolment_code: enrolmentCode }
}
const adminList = Object.values(admins)
if (adminList.filter((a) => a.active && a.mfa === 'enrol').length < 2) bad('E2E_ADMIN_*', 'the fixtures need at least two active administrators who may enrol a second step (one acts, the other reads the audit log and is the second name in it)')
if (!adminList.some((a) => a.active && a.mfa === 'never')) bad('E2E_ADMIN_*', 'the fixtures need an active administrator who never enrols a second step (an aal1 session must be refused the admin area)')
if (!adminList.some((a) => !a.active)) bad('E2E_ADMIN_*', 'the fixtures need a disabled administrator (a disabled admin must be refused whatever its token)')
// Phase 8: the proofs of the enrolment need an administrator whose code has expired, one who has a password and no code at all, and at least two more who may enrol with a live code than the two the helpers take
if (adminList.filter((a) => a.active && a.code === 'live').length < 4) bad('E2E_ADMIN_*', 'the fixtures need at least four active administrators with a live enrolment code (two for the helpers, two for the proofs of what a code does and does not do)')
if (!adminList.some((a) => a.active && a.code === 'expired')) bad('E2E_ADMIN_*', 'the fixtures need an active administrator whose enrolment code has expired (an expired code must be refused like a wrong one)')
if (adminList.filter((a) => a.active && a.code === 'none').length < 2) bad('E2E_ADMIN_*', 'the fixtures need at least two active administrators with a password and no enrolment code (the one that never enrols, and the one whose password an attacker knows)')

// the break-glass canary: a minted SMTP password of the right shape, and not the password of any login (a canary that equals a password could not tell a leak of the one from a leak of the other)
const breakglassCanary = need('E2E_BREAKGLASS_CANARY')
if (breakglassCanary && !/^bgcanary-[0-9a-f]{32}$/.test(breakglassCanary)) bad('E2E_BREAKGLASS_CANARY', "must be 'bgcanary-' and 32 lower-case hexadecimal digits (a minted canary, never a literal)")
for (const a of adminList) if (a.enrolment_code !== '' && seen.password.has(a.enrolment_code)) bad(`E2E_ADMIN_CODE_${a.tag}`, "equals a login's password: a code must be a value of its own")
if (breakglassCanary && seen.password.has(breakglassCanary)) bad('E2E_BREAKGLASS_CANARY', "equals a login's password: the canary must be a value of its own")

if (problems.length > 0) {
  for (const p of problems) console.error(`fixtures.mjs: ${p}`)
  process.exit(1)
}
process.stdout.write(`${JSON.stringify({ version: 1, urls, users, admins, breakglassCanary }, null, 2)}\n`)
