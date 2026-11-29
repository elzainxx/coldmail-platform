# The load test (scope `load`)

The design, the dials and the bounds are in `Docs/load-test.md`. This file is the operator's note for running and reading it.

```
gh workflow run harness.yml -f scope=load
```

About an hour on `ubuntu-latest` (the job's limit is 90 minutes; the scope plans for 62 after the first admin is made and gives the load itself at most 45). It uploads `load-artifacts` (the raw page timings: `pages.json`, `pages-summary.json`). The table `LOAD RESULT` is in the log of the harness step, near the end, after the `OK` lines.

## What is here

| File | What |
|---|---|
| `stage.sh` | the stages L1 to L10 (sourced by `tests/harness/run.sh`; it only defines functions); the sizes, the dials, the timeouts and the one bound `LOAD_P95_MS` are constants at its top |
| `stage-selftest.sh` | proves the stage's checks go red for the reason they name, and that this scope's files agree with each other (runs in the `gates` workflow) |
| `pages.mjs`, `stats.mjs` | the page-timing script that runs in Playwright's image, and its statistics (the percentile is the nearest rank) |
| `../docker-compose.load.yml` | what the scope adds to the browser scope's stack: eleven more module 2 workers, a second sink, the engine's dials, no vendor at module 1 |
| `../jobscenario/load*.go` | the commands `load-ready`, `load-job`, `load-wait`, `load-cancel`, `load-books`, `load-sink`, `load-sink-reset`, `load-report`, `load-dial` |

## How the scope is wired

`H_SCOPE=load` runs on the whole wiring of the `e2e` scope: `tests/harness/run.sh` reads the scope as `load`, sets `LOAD_ON=1` and `SCOPE=e2e` on one line (so every switch, mint, pull and compose file of the browser scope is on), appends `docker-compose.load.yml` to that scope's overlay list, narrows what stage 3 builds, mints the credentials of module 2's extra workers (`load_mint`) and, after stage 4b, calls `load_scope_run` before the browser scope's own run would start. It calls the browser scope's stage functions (`e2e_web`, `e2e_mail`, `e2e_m2`, `e2e_platform`, `e2e_admin`) and edits none of them; module 1 is started by `load_m1`, a copy of `e2e_m1` that asserts the vendor fallback OFF.

## What to look at on the first run

1. `THE SIZE OF THE BIG SEND JOB`: the pilot's rate and the size it decided. If the size is the floor of 20,000 and the sentence says it may not fit, the sender is the bottleneck: look at the workers (`module 2: 12 workers registered`), the lanes and the tick (`LOAD DIAL` lines) before anything else.
2. `LOAD TIMINGS`: the stages before L8 should take about 15 minutes; if they take much more the load has less than its 45 minutes, and the scope says so before it starts the load.
3. The `load_progress` lines of L8: results recorded by module 1 and module 2 every 60 seconds. A module whose count does not move is the one to look at.
4. The page table: the lead sets `LOAD_P95_MS` from it.
5. The cancel line `load_cancel`: `cancel_to_cancelled_db_s` against `bound_s`.
6. The fairness lines `load_fair`: `took_s` against `bound_s` for each small job.

## Risks of the first run (known, not guessed away)

- Nothing here has run on a runner. The scenario program is compiled and vetted, the statistics are tested in `node`, the stage's checks are tested against stand-ins; the real compose merge, the browser run and the pace of the stack are the first run's evidence.
- A body of 100,000 lines with merge data and a campaign is one request of several megabytes; the job API and the platform's body limit were proved for 100,000 verification lines (stage J8), not for a send list of that size.
- Module 2's twelve workers and a lane ceiling of twelve give twelve sends in flight at most; the dispatcher claims jobs for every active user each tick and hands the surplus back (`no_worker_available`) while the small jobs run: the rate while all eleven send users are active is lower than the pilot's.
- The browser run's console check counts a browser's own `Failed to load resource` lines of every 4xx answer as errors, apart from the one the sign-in page makes by design (`POST /session/refresh` answered 401 when nobody is signed in).
