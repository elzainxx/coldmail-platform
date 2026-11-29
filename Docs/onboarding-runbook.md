# Onboarding runbook: the first hand-picked customers

**Status:** written in Phase 8 (chunk C2) for the first few customers, whom the owner picks by hand and whom the operator walks through the product. The screens are described from the app's own wording (its copy catalogue) and from the admin API; nothing here has been done with a real customer yet, and this page is corrected after the first one. Companion pages: [`go-live-checklist.md`](go-live-checklist.md) (do not invite anyone before its items 1 to 51 are ticked), [`runbook.md`](runbook.md), [`terms-disclosures-draft.md`](terms-disclosures-draft.md), [`unsubscribe.md`](unsubscribe.md), [`admin-api.md`](admin-api.md), [`jobs-api.md`](jobs-api.md).

You do this one customer at a time, with the customer on the telephone or in a chat for the first job. The aim is that their first job ends well and that you have seen, in the console, exactly what they saw. All names and numbers below are examples (`ann@example.test`).

## 1. Before you invite anyone

- The go-live checklist is complete up to the invitation, and the terms and disclosures are the **approved** text, not the draft ([`terms-disclosures-draft.md`](terms-disclosures-draft.md)).
- **Send the customer the approved terms and disclosures first and keep their acceptance.** The platform has no sign-up page and does not record that a customer agreed to anything: that record is yours, outside the app.
- Decide with the customer what they need. The three services are separate and a customer can have any of them:
  - **Verification** (module 1): checks a list of addresses. Uses credits.
  - **Managed sending** (module 2): sends their campaign from the platform's own mail servers. Uses credits, one per message.
  - **Their own SMTP** (module 3): sends through the customer's own mailboxes. Uses **no credits**; the operator switches it on per customer, optionally until a date.
- Know the prices ([section 4](#4-credits)) before you say a number to the customer.

## 2. The invitation

In the admin console (sign in with your password and your six-digit code): **Users**, then **Invite user**, enter the customer's email address and give a reason (3 to 500 characters, for example "first customer, agreed by the owner"), then **Send invitation**. The console says an invitation was sent and that the person can sign in as soon as they choose a password. If the address already is a user it says so and nothing is sent.

**What the customer receives.** One email from the login service (Supabase Auth, using the mail template you set up in the go-live checklist, item 5) with a link to the app. The link opens the app at **Welcome. Choose your password**; they choose a password (the page states the rule) and are signed in. A customer does **not** have a second factor; only administrators do. If the link has run out by the time they use it, they can use **Forgot password** on the sign-in page with the same address and get a new link; nothing needs to be re-sent from the console.

**What you check.** The customer is in the Users list (search by a part of the address). The audit log has a `user.invite` row under your name and the reason you gave. Their first screen, the **Dashboard**, shows their balances (all zero) and, for their own SMTP, "Not switched on for your account".

If the console answers that invitations are not available, the platform has no service key for the login service (the checklist's item 19): the invitation was not made. If it says the login was created and the account was not saved, the log names the login under the request id and [`admin-api.md`](admin-api.md) ("Invitations") says how to repair it.

## 3. Disable, if you must

Users, the user, **Disable this user** (a reason is required): the customer is refused on their next request. Nothing is revoked at the login service and nothing they own is deleted: their credits, results and suppression list stay. **Enable** puts them back. An administrator cannot disable themselves.

## 4. Credits

Credits are **per module** (module 1 and module 2 each have their own balance) and **never transferable**. Module 3 holds no credits.

**The price of one unit** (Unit costs in the console; a change needs a reason and is recorded; a job freezes its prices when it is confirmed, so a change never touches a job already confirmed):

| Unit | What is charged | Default |
|---|---|---|
| module 1, our own checks | an address verified by module 1's own infrastructure | 1 |
| module 1, answered from the cache | an address answered from a previous check | 1 |
| module 1, the outside vendor | an address the paid vendor answered (only where the vendor is switched on, and only for customers who have not opted out) | set by the owner, above 1 (the seed is 2, a placeholder) |
| module 2, accepted | a message the receiving server accepted | 1 |
| module 2, bounced | a message the receiving server rejected | 1 |

**Not charged:** anything that failed on our side, an address that is malformed (it is never sent and is counted and left out), an item that was cancelled or expired, an unknown answer caused by our side or that cannot be proved to be the recipient's, a customer's own mail server refusing the login, a message that never left. A repeated address in one verification is checked and charged once. The rule is: a credit is charged for an answer, or for a message that reached the outside world.

**Grant credits.** Users, the user, **Grant credits**: choose the module (module 1 or module 2), the amount (a whole number from 1 to 1,000,000,000) and a reason of 3 to 500 characters (at most 1,000 bytes). Optionally an idempotency key: the same key with the same request is a replay and does not grant twice. How many is the owner's decision. A sensible first grant is enough for the customer's first real list plus a little over; it is easy to grant again and every grant is visible. (Suggestion, not a rule: 1 credit is one address or one message, so a list of 5,000 addresses needs about 5,000 credits at price 1.)

**How it shows.** In the customer's **Dashboard**, *Your balances*: **Available** and **Set aside for jobs** (credits held for jobs that are running or scheduled; what a job does not use comes back). In the console, Users, the user, **Ledger**: a row of kind `grant`, the module, the credits, your name and your reason. Every money row is there and nothing can be changed or removed from it. The audit log has a `credits.grant` row under your name with your reason (an adjustment writes its own `ledger.adjustment` row).

**Correct a mistake.** **Remove credits** (an adjustment) takes away credits that are still **available**, with a reason; more than the customer has is refused with the numbers. Never edit the database: the ledger refuses it.

## 5. Module 3 for a customer

Users, the user, the **Module 3** panel (*Enable module 3*): optionally an **end date** (an instant in the future and at most 365 days ahead) and a reason. Enabling a user who is already enabled re-dates the entitlement.

**What happens.** The platform writes an `m3_enable` row in the customer's ledger (module 3, no credits), writes an `m3.enable` row in the audit log under your name, and tells module 3 to let the user send; it reports the state only after it has **seen** module 3 in that state. In the panel, `wanted` becomes `active` at once and `observed` and `converged` follow within seconds (if they do not, see `m3_sync_stuck` in the runbook). On the customer's Dashboard, *Your own SMTP* reads **On**, "Switched on until <date>" (or "Switched on. It has no end date.").

**The end date.** At the end date the platform ends the entitlement by itself and suspends the user at module 3; sending through the customer's accounts halts without losing anything, and their Dashboard says "Your access ended on <date>. Contact support to switch it on again." To extend, enable again with a new date. **Disable** (a reason) does the same at once. A suspended customer cannot add or test accounts but can still look at and remove them.

## 6. The first job, module by module

Sit with the customer for the first job. You can see everything they see without acting for them: **Impersonation** (the **View as this user** button of the console) is read-only, lasts 30 minutes by default, needs a reason and is audited; opening their content (a job's addresses, template or a rendered message) writes an audit row first. The audit log never shows the customer's own actions (those are not administrator actions): after a first job it holds only what you did (the invitation, the grant, the module 3 enabling, a viewing window and any content you opened), and that is what you should expect to see there. Use it only while they are on the line and have asked you to.

### 6.1 Module 1: verify a list

1. **New verify job.** The customer chooses a CSV file, then the column that holds the email addresses, then **Check this list**.
2. **Review the numbers** (the preview): rows in the list, addresses that are not valid (left out), repeated addresses (left out), addresses on their suppression list (a verification still checks them and they still count toward the cost, and they are marked in the results: nobody is emailed in a verification), **addresses that will be checked**, **credits held for this job**, credits per address, credits they have, and the shortfall if any. The disclosure about the outside verification service is on this screen, in the version that fits their setting.
3. **Confirm and start** (or schedule for later). The job is confirmed once; pressing twice does nothing twice.
4. **The job page** shows progress while it runs, partial results, and then the results with each address's outcome and whether it was charged. **Download CSV** gives one line per address. Gmail, Outlook and Yahoo addresses come back `risky` by design: module 1 does not probe those providers, so "valid only" would drop most consumer addresses, which is why the default for a later send is to include valid and risky and leave out invalid.

**What to check afterwards in the console.** Jobs: the job, its status `completed`, its counts. Users, the user, **Ledger**: a `reserve` row at confirm, a `charge` row per answered address (or batched as the job settles) and a `release` row for what was held and not used; the customer's balance is the sum. Modules: module 1 healthy; no `job_stale` or `job_cancel_slow` alert. Their Dashboard's *Recent results* lists the job.

### 6.2 Module 2: managed sending

1. **New send job.** *Sender*: **Managed sending** ("we send your messages from our own mail servers; each message uses credits"). *List*: a CSV of recipients, **or** the results of an earlier verification (the default is to **include valid and risky, leave out invalid**, with counts per answer; the customer answers a question about unknown addresses before they can confirm). *Message*: a subject, the HTML, an optional plain-text version (a blank one is made from the HTML), an optional Reply-To, merge fields with a fallback (`{{first_name|there}}`) and optional spintax (`{Hi|Hello}`). *Preview and confirm*.
2. **The preview** shows the counts (rows, invalid, repeated, on the suppression list and left out, **missing a value the message needs** and left out, rows no message could be built for), up to three **sample messages** exactly as they will be sent, **credits held** and credits per message, and the line about the unsubscribe link: every message carries one; if the customer does not place `{{unsubscribe_url}}` themselves, one is added at the end.
3. **Confirm and start** or **schedule** (at least a few minutes ahead and within a year; a scheduled job holds its credits and its slot until it starts). One active job per module per customer: a second confirm is refused while the first holds the slot; a verification can run while a campaign sends.
4. The job page shows progress and the outcome of each recipient. They can **pause**, **resume** or **cancel** a running job; a cancel releases the credits for what was not sent.

**What to check afterwards in the console.** The job's status and counts; the ledger (reserve, charges for accepted and bounced messages, release); Modules, module 2's accounts and queue; and, if the first send is to an address you control, that it arrived with a working unsubscribe link.

### 6.3 Module 3: sending through their own mailbox

Needs the entitlement of section 5 **and** at least one account that works.

1. **SMTP accounts**, **Add an account**: *Mail server*, *Port* (empty means 587; 465 is encrypted from the start), *Username*, *Password* (the mailbox's password or an app password: it is sent once, stored encrypted and never shown again), *From address*, *From name*, *Daily limit*. The app logs in to check the details and looks at the From address; it says "The login works", or "The account was added, but the login check failed: ..." with the reason. A **warning about the From address** (it does not line up with the mail server, so providers may treat the mail as spam) has to be ticked and accepted to go on. **Add many accounts** takes a file.
2. **Test** (the button in the list) logs in again and checks the From address; it says "Works" or "Does not work" and why. Use it after any change and whenever an account is "On hold".
3. **Warm-up.** The module has **no ramp logic**: a person decides each account is ready. For a new or little-used mailbox, start with a **low daily limit** and raise it by hand over days and weeks as the mailbox builds a good record (a suggestion, not a platform rule). Do not give a new mailbox its full daily volume on day one. The daily limit is the customer's own setting; the pace across the whole platform is the operator's.
4. A mail server on a private or internal address, or one that resolves to one, is refused when the account is added and again at connect time (the module's destination guard). The customer must use their provider's public server.
5. Then **New send job**, *Sender*: **Your own SMTP** ("your messages go out through your own mailboxes; it uses no credits"; the screen says how many sender accounts are ready and refuses to confirm when there is none). The rest is as in section 6.2, with **no credits held**.

**What to check afterwards in the console.** Modules, *Accounts and pools*: the customer's accounts (status, last success, daily use) and an account's history; the job in Jobs; module 3's sync for this user converged. An account **On hold** shows why in plain words ("The mail server refused the login. Check the password, then use Test."); the customer fixes the password and presses Test, or the operator lifts the hold in the console.

## 7. Unsubscribe and suppression, explained to the customer

- **Every message carries a working unsubscribe link, and the platform will not send one without it.** If the customer places `{{unsubscribe_url}}` themselves, it goes where they put it; otherwise one is added at the end of the message. The same link is also in the message's `List-Unsubscribe` header, so a mail client's own unsubscribe button works in one click.
- **When a recipient follows the link** they see one page with one button; opening the page changes nothing (a mail scanner that opens links does not unsubscribe anyone); pressing the button records it. The platform honours it at once: the address is added to **that customer's suppression list** and **every later job** of that customer leaves it out. A message already on its way, and a job already confirmed, may still arrive: the list is applied when a job is confirmed. The next job is clean.
- **The suppression list is the customer's own** (Suppressions in the app): addresses that unsubscribed ("They unsubscribed"), addresses they added themselves ("manual") and addresses they imported. A recipient who unsubscribes from one customer is not suppressed for another customer.
- **A customer may remove an entry**, including one that unsubscribed itself. It takes one action and no warning; the platform keeps a record of the removal (who, when, the entry's original source) that nobody can change. **Re-mailing an address that unsubscribed is the customer's own legal responsibility**, and they are told so in the terms. Say it to them plainly.
- **Hard bounces are not suppressed automatically** (decided). A customer who wants them out adds them to the list or imports a list.

## 8. What to tell the customer about retention and the disclosures

Say these things in your own words, in this order, and point at the approved text ([`terms-disclosures-draft.md`](terms-disclosures-draft.md)):

1. **What we keep, and for how long.** What the customer uploads and writes for a job (the campaign's subject and message, the extra columns of their list, the message rendered for each recipient) is **cleared 7 days after the job ends**: the app shows "The message and the extra columns of your list were removed ... after this job ended". **Kept**: each address, the result for it, what was charged, the job's dates and counts, and the job's history. The results page and the CSV read the same after the clearing. (The sending modules keep their own short send logs for the same 7 days once their retention switch has been promoted, at `L+14`; until then they keep more, and you should say so if asked.)
2. **We can look.** The operator has a monitoring view of every job and can see campaign content (addresses, the template, a rendered message) for troubleshooting; **every such view is recorded in a log that nobody can change**. A customer's mailbox password is not content and is not shown in monitoring.
3. **The outside verification service.** For verification, some addresses may be checked by an outside vendor when our own checks cannot decide; it costs more per address; the customer can **opt out** in Settings ("Never send my addresses to an outside verification service"), after which none of their addresses go there, more may come back undetermined, and it costs less. A change applies to the jobs created from then on.
4. **Your sends help our accuracy.** The outcomes of a customer's sends are used to improve the accuracy of our verification: what is learned is outcomes, not message content (the exact wording is in the terms draft, which the owner has approved before you say this).
5. **Unsubscribes** (section 7).

## 9. Who to call when something fails

Fill this in before the first customer, and give the customer the first two lines:

| Who | For what | How to reach them |
|---|---|---|
| The operator on call | anything the customer sees going wrong | telephone ____ and address ____ |
| The owner | money, credits, terms, anything the operator is unsure of | telephone ____ |
| The module maintainer | a defect inside a module that the runbook cannot fix | as the owner arranges |

When a customer reports a problem, ask for: the **job** they were looking at (its page, or the time it was made) and the **request id** that an error screen shows, then use [`runbook.md`](runbook.md) (section 10 for the id, section 11 for the usual failures). In the first week, read the console's health page, the alerts and the stuck-jobs list at least once a day, and look at each customer's Dashboard (through impersonation, with their leave) after their first three jobs.

What a customer may see that is not a fault: **Suspended** or **Your access ended** (their own SMTP is off: section 5), **new work is paused** (the panic or a kill switch: the runbook's section 5; their running jobs go on), a confirmed job that **expired** after a long halt (its credits were released: they start it again), an account **On hold** (section 6.3).

## 10. After the first customer

Write down what surprised you (a screen that confused them, a number they did not expect, a question you could not answer) and correct this page and [`terms-disclosures-draft.md`](terms-disclosures-draft.md). Then the next customer.
