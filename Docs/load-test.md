# The load test (Phase 8, chunk B5)

What the platform does at the size of a real day, measured on the runner and written down in numbers, with the money invariants and the "nothing sent twice" guarantee holding while it happens. The scope is `load`:

```
gh workflow run harness.yml -f scope=load
```

It is dormant everywhere else (the full run, every other scope and every push never start it). It takes about an hour. Its code is `tests/harness/load/stage.sh` (the stages), `tests/harness/jobscenario/load*.go` (the commands that drive and judge the jobs), `tests/harness/load/pages.mjs` (the page timings in a real browser) and `tests/harness/docker-compose.load.yml` (what the scope adds to the browser scope's stack). `tests/harness/load/stage-selftest.sh` proves the checks go red for the reason they name. The first-run notes are `tests/harness/load/README.md`.

**This document is the design and the record of every dial. The numbers of a run are printed by the scope as the table `LOAD RESULT` (and the raw page timings are uploaded as the `load-artifacts` artifact); the lead pastes them into the section "Results" below and into `Docs/runbook.md` section 12.** Until a run has been pasted there, the section says so and no figure in this file is a measurement.

## What it measures, and what it asserts

| # | What | How it is measured | What is asserted |
|---|---|---|---|
| 1 | One verification job of 100,000 lines through module 1 | wall time from its start to its end, rows a second, how long the platform took to record the results (the span from the first recorded result to the last, and how long after the last one the job ended) | the job succeeded; every row has exactly one result; the reserve is closed; one charge per item; the charges equal the results that carry a unit; module 1 holds the job once and its item count is the pending rows |
| 2 | One send job through module 2 to a controllable sink: 100,000 recipients when that fits, else the largest size that does (never fewer than 10,000) | wall time, messages a second | the sink holds exactly one message for every recipient the platform recorded as sent: no duplicate, none missing, none for an address that is not a pending row of the job; every RCPT accepted once and never refused; module 2's own table says the same number sent; books closed |
| 3 | Twenty users at once, each with a job, beside the two big ones: ten verification jobs of 5,000 lines and ten send jobs of 1,000 recipients | the clock of every job (confirm, start, end) and the module's aggregate rate | every job ends with its books closed; no user's result is another's (rows and results in SQL, and the API refuses a user another user's job and results); no small job takes longer than a bound derived from the run's own numbers (below); the engine raised no `stale` event; the engine's leader lock is still held by the instance that serves the load |
| 4 | The cancel of a second job of 100,000 lines while the others run | the seconds from the user's cancel request to `cancelled`, by the database's clock and the program's | `cancelled` within the cancel target (`PLATFORM_CANCEL_TARGET_SECONDS`, default 60 s) plus a margin for the load (`LOAD_CANCEL_MARGIN_S`, 60 s): 120 s; the books of the cancelled job are judged like every other |
| 5 | The page loads of twenty users and four administrators, each loading each page five times, while all of the above runs | the browser's navigation timing of six screens: sign-in, dashboard, jobs list, one job's detail with its results table, and for an administrator the Users and the Monitoring (every user's jobs) screens; p50, p95 and max per page | the p95 of the load event of every page is at most `LOAD_P95_MS` (3000 ms to start with); the JS console and the page report no error in any load; every user loaded every page in every round |
| 6 | The end | the three money views, the balance invariant gate, the leak scan, the exposure check | `platform.balance_drift`, `platform.reserve_overdrawn` and `platform.job_settlement_drift` are empty; no secret of the run in any log or output; no service publishes a port |

The scope prints thirty-two properties as `OK <name>` lines and is red unless every one is printed exactly once (the floor in `tests/floors-harness.txt`, `# scope|load|32`).

## The stack

The scope runs on the whole wiring of the browser scope (`e2e`): one Postgres, a real login service (GoTrue), module 1 as `m1j` asking a fixture DNS, module 2 with its Control and workers, one platform instance with the job engine on serving the built app and the API behind a TLS edge, and Playwright's Chromium from the digest-pinned image inside the private network. It differs in what it adds and what it turns off:

- **Module 1 has no vendor** (the browser scope turns its vendor fallback on for its vendor screens): every verification is a lookup in the fixture DNS, one credit a row. Four of five addresses are charged (`invalid`, no mail exchanger) and one in five is free (`risky`, with a mail exchanger but no SMTP stage), the mix every job scope uses.
- **Module 2 has twelve workers** (`m2-worker` and `load-m2-worker-2` to `-12`) and **two controllable sinks**: `smtp-ctl` for the small jobs, `load-sink-big` for the big one. A worker holds one job in flight, so the number of workers is the number of sends at once; the second sink exists because the sink refuses past 100,000 stored messages, and the small jobs must not share that cap with the big one.
- **Module 3's Control is up and unused**, so that the platform's health and the administrator's screens see all three modules. Nothing of module 3 is exercised.
- **The rate limits are OFF**, as in every harness stack (`PLATFORM_RATE_LIMIT_ENABLED=false`: every request of a run comes from one address at test speed). The scope reads the variable back from the running container and says so in its output; the numbers are those of a platform with no limiter in front of it.

## The users and the jobs

Twenty users are made at the login service with a password each (so a browser can sign in as them) and a platform user, then funded through the ledger. Users 1 to 10 each get one verification job of 5,000 lines (`v01` to `v10`), users 11 to 20 one send job of 1,000 recipients (`s01` to `s10`) with one sending account at module 2. Before the load every one of the twenty also has a **seed job** (300 lines through module 1, finished) so that the job-detail page of the browser run has a results table to show. Four more users, who do not use a browser, have the two big jobs, the cancelled job and the pilot: `vbig` (100,000 lines to module 1), `sbig` (module 2), `cancel` (100,000 lines to module 1, cancelled) and `pilot`.

Every address carries its user's prefix (`lv-<8 hex of the user id>-` for a verification list, `sj-<8 hex>-` for a send list), which is how "no user's result is another's" is judged over every row and every result in SQL, and how a user's messages are found at the sink.

## How big the send job is

Module 2's own pacing is a safety dial against a mailbox provider: its defaults send about one message in a few seconds per lane. For a test sink that would be days, so the scope sets the live dials as high as a sink honestly allows (the table below) and **decides the size of the big send job from a measurement**: a pilot job of 1,500 lines for its own user runs first, alone, and its rate (results a second, from the start to the end of the job) is taken at 20 percent (an idle sender, one user, and the time the platform needs to hand the rows to module 2 not counted: see "What the first runs showed" below); the big job is what that rate does in 35 minutes, less the 10,000 messages of the small jobs, rounded down to a thousand: 100,000 when that fits, never more (the job API takes at most 100,000 lines), never fewer than 10,000. The scope prints the pilot's rate, the size and the sentence that says why, and writes the same sentence into the table. A rate so low that not even 10,000 fits is printed as such: the floor is used and the job may not finish inside the scope's own deadline, which is then red, with the figures that say what the sender did.

## What the first runs showed

Two runs of this scope on the runner (4 vCPU shared by the whole stack and a browser) changed it, and both are kept here because they are the reason for three of its numbers.

- **The first run (run 46257334534, the engine stepped one job at a time)** reached the cancel of the second 100,000-row job and failed: `cancelled` took 220 s after the request, against a bound of 120 s. Module 1 had answered the cancel in 1.4 s; the platform's step that records the results took 47 s; the rest (173 s) was the engine busy with other jobs' steps. A 100,000-row verification job had waited 338 s to start and the second 595 s. This is the finding that made the engine run steps at once (`PLATFORM_JOB_STEP_CONCURRENCY`, four by default, a cancel lane of two: `Docs/phase-8-spec.md`, decision 9).
- **The second run (run 46263234916, the concurrent engine)**: the cancel of the 100,000-row job took **36.8 s** by the database's clock (58,000 of its rows were still unsent) with the whole load running; the 100,000-row verification job and the ten small verification jobs ended; the ten small send jobs and the 48,000-recipient send job did not end inside the scope's deadline. The record of that run is the reason for the new send sizes: the pilot had measured 46 messages a second on an idle sender and the size (48,000, plus 20,000 in the small jobs) was taken at 70 percent of it, but (1) the platform hands every row to module 2 as one call (the pilot's 1,500 rows took 21 s from the confirmation to the start, about 70 a second), and for the first 1,400 s of the run, while 68,000 rows were still being handed over, the sender delivered about 2.5 messages a second recorded; it then delivered 57 a second (the cause was not isolated: the hand-over and the sending share module 2's control process and the one database); (2) eleven users share the sender fairly, so the big job got about one eleventh of it until the small ones ended; (3) the big send job took 818 s from its confirmation to its start (a job of 48,000 recipients writes its module-facing rows once before the first row is handed over; the share of that in the 818 s was not isolated either). So the pilot's rate is now taken at 20 percent, the small send jobs are 1,000 recipients and the floor is 10,000: about 20,000 messages in all, which the sender and the hand-over do in a fraction of the 45-minute main phase. A real send of tens of thousands of recipients is therefore paced by the hand-over for its first minutes, then by the sender; nothing is lost or sent twice at either size (the sink is exact), and the first customers' sends are far smaller.
- **The third run (run 46269209587, the resized scope)**: everything ended inside the deadline (the 100,000-row verification job, the ten small verification jobs, the ten small send jobs and the 10,000-recipient send job, 582 s after the jobs had started), the cancel of the 100,000-row job took 62.5 s by the database's clock (the target is 60 s; the scope's bound under load is 120 s) and **the sink check failed**: 32 of the 9,992 messages the sink held for the ten small send jobs were second copies of a message (the same Message-ID, accepted twice), while module 2's own table said every job was sent once. Module 2 documents this window: a pushed job is reclaimed and sent again when its lease (`job_max_processing_time_sec`, 120 s from the push) runs out before the first send has reported, and for the first 300 s of the run the sender was starved (above), so jobs waited in the workers' queues for longer than the lease. The scope now sets the lease to 900 s (the dial table) and, if a duplicate is found, prints module 2's own transitions of the job (`load_sink_transition`: who moved it from which state to which, how many times), so that a duplicate with another cause is named. What this means for operations is in `Docs/runbook.md` (section 12) and `Docs/future-work.md` (FW-12): the lease must be longer than the longest a job can wait in a worker's queue (a tick pushed 120 to 130 jobs to twelve workers every two seconds).

`LOAD_SEND_ROWS` (an environment variable of the stage, `auto` by default) can be set to a number for a rehearsal. It is printed as an override and the pilot does not decide the size then; the scope's own run is always `auto`.
- **The fourth run (run 46274374330, with the lease at 900 s)**: every job ended (the 100,000-row verification job, the ten small ones and the 14,000-recipient send job, 557 s after the jobs had started), the cancel of the 100,000-row job took **45.9 s** by the database's clock with the whole load running (target 60 s), the books of every job closed, **the sink was exact** (not one message twice: the duplicates of the third run were the lease) and the only property that failed was the fairness bound of the small jobs, which compared how long a small job took (from its confirmation, hand-over included) with twice the rows "ahead of" it at the module's rate, a queue order the modules do not keep (see "The bounds"). The bound was replaced with the one in that section and the scope run again.

## The dials the scope sets

Every dial the scope sets is printed in the run (`LOAD DIAL`) with the module's own default read from the module, and again in the table. A number from a run holds for these values and for no other.

| System | Dial | Default | Value | Why |
|---|---|---|---|---|
| module 1 (operator API) | `queue_drain_batch_size` | 10 | 100 | Items one drain tick leases. Module 1's drainer settles a leased batch one item after another, so the batch size changes the claim overhead, not the per-item cost; 100 keeps the claim from being the bottleneck at the sizes of this test |
| module 2 (operator API) | `concurrency_per_user_default` | 3 | 12 | Lanes a user may have in flight at once; with one send in flight per worker, a user's rate is bounded by the lanes and the workers (12 each) |
| module 2 | `dispatch_tick_interval_ms` | 1000 | 100 | The dispatcher refills a user's lanes once a tick |
| module 2 | `send_delay_min_sec` | 3 | 0 | The per-lane pause between two sends (the pacing dial; a test sink needs none) |
| module 2 | `send_delay_max_sec` | 7 | 0 | The same, upper bound |
| module 2 | `job_max_processing_time_sec` | 120 | 900 | The lease of a pushed job. Its clock starts at the push, so a job that waits longer than that in a saturated worker's queue is reclaimed and sent again (module 2's documented duplicate window): with the default the run sent 32 of 10,000 messages twice; it must stay above `smtp_operation_timeout_sec` (30) |
| module 2 | `job_max_failed_attempts` | 6 | 6 | The browser scope shortens this to 2 for its failure screens; the load test puts it back to the module's own default |
| module 2 | `retry_backoff_schedule` | ladder 30, 120, 600 s, at most 600 s | the same | Put back to the module's default for the same reason |
| platform | `PLATFORM_JOB_TICK_MS` | 1500 | 500 | Milliseconds between two passes of the job engine (the browser scope runs it at 200 so that a page moves in seconds) |
| platform | `PLATFORM_JOB_SETTLE_INTERVAL_SEC` | 10 | 3 | Seconds the engine leaves a running job alone between two observations of its module |
| platform | `PLATFORM_JOB_BACKOFF_CAP_SEC` | 60 | 10 | The longest the engine leaves a job alone after a pass that made no progress on it |
| platform | `PLATFORM_JOB_SUBMIT_BATCH` | 500 | 1000 | Rows one submit call offers a sender (module 1 takes a list whole and ignores it) |
| platform | `PLATFORM_JOB_SUBMIT_CONCURRENCY` | 8 | 16 | Run calls to a sender in flight at once in one submit batch |
| sink | `SINK_REPLY_DELAY_MS` | 8 | 0 | The pause before every SMTP reply; the 8 ms exists for module 3's worker, which this scope does not run; 0 is the fastest mode of a test sink |

Other settings of the scope that are sizes, not dials of a module: twelve workers of module 2; one account of a daily limit of 5,000 for each small sender and two accounts of the ceiling of 100,000 for the big one (module 2's account default is 500 a day: a list of 100,000 recipients would stop after the first 500); module 1's vendor fallback off.

What the scope leaves at the shipped defaults: the platform's step timeout (120 s), its cancel target (60 s), its staleness limits (30 minutes for module 1, 15 for module 2), the log level, the job API's limits.

## The time budget and the timeouts

The harness job's limit is 90 minutes. Before the scope's own code starts (checkout, the pin checks, the secrets, the no-cache builds, the migrations, the first admin) about 12 minutes go; the scope then plans for **3720 seconds (62 minutes)** from its start, of which the load itself gets at most **2700 seconds (45 minutes)** and **480 seconds** are kept for the checks, the leak scan and the table. The send job's size is decided from what is left (35 minutes, or less when the stages before the load were slow). The stage prints the time of each stage (`LOAD TIMINGS`) and the end of the load phase is the deadline of every wait inside it.

Every wait names what it waited for and has a timeout (printed at the end as `TIMEOUTS`):

| What the stage waits for | Timeout |
|---|---|
| the web build (`npm ci` and `npm run build`) | 600 s |
| a service to become healthy | 300 s |
| module 2's twelve workers to heartbeat | 180 s |
| the twenty users to be made at the login service | 300 s |
| the twenty seed jobs to end | 480 s |
| the send pilot to end | 420 s |
| the big jobs and the twenty users' jobs to be created and confirmed (a list of 100,000 lines is several megabytes) | 1200 s |
| module 1 and module 2 to hold the two big jobs, and module 1 to hold the cancelled job | 900 s |
| every job of the load phase to end | what is left of the load phase (at most 2700 s) |
| the browser run to end after the jobs did | 600 s |

## The bounds and where they come from

- **The page bound** is the one constant `LOAD_P95_MS` of the stage (3000 ms to start with). It is the brief's first guess for a runner of four vCPUs running the whole stack, the browser and two big jobs; **the first run's table is what sets it.** The lead replaces the number with one that the figures justify, with the reason beside it in the stage and here.
- **The cancel bound** is the platform's cancel target plus `LOAD_CANCEL_MARGIN_S` (60 s): module 1 is busy settling 100,000 other rows, and a cancel waits for its own job's running step (the engine runs up to `PLATFORM_JOB_STEP_CONCURRENCY` steps at once, four by default, and a cancelling job has a lane of two slots of its own, started first). The first run of this scope, with an engine that stepped jobs one after another, took 220 s: the 173 s that the cancel waited behind other jobs' steps are what the concurrent engine removes. The margin is documented, not hidden: the figure printed is the real number of seconds, and the bound is the target plus the margin.
- **The fairness bound of a small job** is derived from the run, not chosen: the time the module needs for everything confirmed with the job, at the rate the module settled results over the run, plus the time from the job's confirmation to the module's first result of the run (the platform's hand-over of the rows, which the module's rate does not count and the job's own time does: about 280 s for the send jobs in the fifth run), plus 120 seconds for the engine's own lag. The backlog is the results of all the module's jobs of the run (the big ones and the job's own among them) recorded after the job was confirmed; a result a cancel swept is no work. A job past this bound outlived the whole module's drain: it was starved or lost. **This replaces an earlier, tighter bound that the fourth run refuted** (it was twice the rows "ahead of" the job in a queue, oldest first): module 1 does not keep such a queue, it claims by domain across every job to spread the load on a mail server, so a small verification job ends with the big one it shares the module with (the ten small verification jobs ended between 98 s and 542 s after their confirmation, the 100,000-row job at about 515 s); and the hand-over of rows to module 2 is a call per row at a rate of its own, so it is part of every send job's time (the small send jobs ended about 640 to 720 s after their confirmation, the 14,000-recipient job at about 800 s). The old figure was never a requirement of the product, only a model of an order the modules do not have, and it is no longer asserted; the numbers of every job (the time it took, the bound) are printed and kept in the table, so a customer-visible delay can still be read off. The table prints, for each of the twenty, the backlog, the rate, the bound and the time it took.

## Reading a failure

The scope is red at the first failed assertion and prints which. The things to look at, in order: the line `THE SIZE OF THE BIG SEND JOB` (the pilot's rate and the sentence that decided the size); `LOAD TIMINGS` (how long each stage took: the scope plans about 62 minutes after the first admin is made, and the load itself gets at most 45); the `load_progress` lines of the main phase (the states of the 24 jobs and the results recorded so far by each module); the last 60 non-request lines of the platform (printed when a stage fails); the per-job lines `load_result` (start, end, rate, recording span).

## What it does not check

Printed at the end of every run and kept here:

- ONE runner: a GitHub-hosted machine running the whole stack on one host. The numbers are of this runner and this stack, not a capacity claim for any other machine.
- The rate limits are OFF.
- Module 1 answers from a fixture DNS with no SMTP stage and no vendor: a real probe costs a second or more per address, which is not in the rate; a real day's verification rate is lower. Module 2 sends to a controllable sink with no pause before its replies and with its pacing dials as high as a sink allows: a real mailbox provider throttles, defers and bounces.
- The size of the big send job is decided from a pilot of one user with the sender to itself; the job shares the sender with ten others at first.
- The page loads are the navigation timing of six screens with a cold cache and a fresh sign-in each, from a browser one hop away on a private network with a self-signed TLS edge: a user's own network, a CDN, a warm cache and a real certificate chain are not in the numbers. A page's data may arrive after its load event; the table prints the time to the first data row too, and does not assert it.
- Twenty users with one job each: a user with many jobs, lists near the engine's limit for every user and hours of load are not exercised. A kill of a service during the load is the `jobs` and `sendjobs` scopes'.
- The cancelled job is cancelled when module 1 holds it, which behind 100,000 other rows means it has settled few or no rows of its own: the cancel's books are judged, but the money half of the cancel of a job that settled a great many rows is the `jobs` scope's J8 proof.

## Results

**No run has been pasted here yet.** The first run of `harness.yml -f scope=load` prints the table `LOAD RESULT`; the lead pastes it below, with the run id and the head it ran on, and sets `LOAD_P95_MS` from its page rows.
