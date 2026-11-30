# The reskin to "Cachet" (a visual change only): spec

Roadmap: [`coldmail-platform-build-plan.md`](coldmail-platform-build-plan.md). Previous: [`phase-8-spec.md`](phase-8-spec.md) (the build is complete: platform code `b24885e`, load head `8554ab8`, documents head `b65248b`). The owner's brief is the design: tokens, type, shape, layout patterns and exit are in section "The design" below. One session, one short spec with run ids only, one report. **No behaviour, API, route, data or copy-meaning change: the browser suite passes unchanged except the product name.**

## Chunks

| # | Chunk | Exit check | Status | Evidence |
|---|---|---|---|---|
| R1 | Foundation: the brand file (name, wordmark, seal), the tokens file replaced (light and dark), the fonts self-hosted, the contrast gate and the brand gate with their selftests | web, gates | OPEN | |
| R2 | The primitives of `src/ui` and the shell (left nav, top bar, banners, theme) on the new tokens; the light, dark and system switch in Settings | web | OPEN | |
| R3 | Sign-in, set-password and enrol-authenticator split screens; the dashboard; settings | web, e2e | OPEN | |
| R4 | Compose (a send job's message) and the results of a job; the jobs list | web, e2e | OPEN | |
| R5 | Sending accounts, the do-not-email list, not-found and every admin screen on the same shell, cards, tables, pills and badges | web, e2e | OPEN | |
| R6 | A screenshot tour of every user and admin screen in both themes with axe, uploaded as a CI artifact | e2e | OPEN | |
| R7 | Final: the whole browser suite unchanged and green, axe in both themes, the contrast and brand gates, the copy gate and the CSP unchanged, all eight workflows on the final code head, the build plan's status table "Reskin done", the parent re-pinned | all eight workflows, e2e | OPEN | |

## The design

The owner's brief is kept word for word beside the work (the section numbers are its own): 1 Brand (the name Cachet in one brand file; the seal mark; the wordmark; the tagline on the sign-in screen only), 2 Tokens (ground, surface, hairlines, ink, stone, the champagne accent, the status tints, every text/background pair 4.5:1, a gate that computes it), 3 Type, shape, space (Instrument Serif for titles and big figures, Inter for the rest, a mono face only in the subject and the template grammar, self-hosted; hairlines not shadows; pills for every button, filter and segmented control; 44 px touch targets), 4 Layout patterns (the shell, the dashboard, compose, results, the split sign-in screen, every other screen on the same parts; admin keeps its banners; light, dark and system), 5 Exit.

## Decisions taken

(one line each, none irreversible)

## Findings and things noticed

## Progress log

| Date | What | Run |
|---|---|---|

## Not checked (named owner)

(filled when the work ends: the owner's trademark and domain check of the name Cachet is the one thing left that is not code)
