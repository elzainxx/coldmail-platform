#!/usr/bin/env bash
# send-stage.sh — the SENDERS' crash matrix and real outages (Phase 4 close-out D5 and D6), against the REAL platform process, the REAL modules 2 and 3 with their workers, and the controllable SMTP sink
# that counts every message per recipient. SOURCED by tests/harness/run.sh (it only defines functions; it runs nothing by itself), AFTER tests/harness/jobs/stage.sh, whose helpers it uses (jobs_scn,
# jobs_fact, jobs_get, jobs_need, jobs_expect_fail, jobs_up, jobs_wait_exited, jobs_prove_killed, jobs_wait_terminal, jobs_cid), and AFTER tests/harness/m2worker/stage.sh (m2w_stage_5c,
# m2w_outage_worker). From run.sh it uses DC, die, banner, STAGE, WORK, HERE, PLATFORM_DIR, PROJECT_NET, SCOPE, psql_su, m3w_stage_5b, the module credentials of stage 2 (M2_TOKEN, M3_TOKEN,
# M3_ADMIN_KEY, M3_WORKER_TOKEN, M3_WORKER2_TOKEN, M3_WORKER3_TOKEN, SINK_PASS, M2_ADMIN_KEY, M2_WORKER_TOKEN, JOBS_JWT) and the worker ids.
#
# DORMANT BY DEFAULT. run.sh calls these functions only when SJ_ON=1: under H_SCOPE=sendjobs (both senders), sendjobs-m2 or sendjobs-m3 (one each), or in the full run once `sendjobs` AND `jobs` are named in
# FULL_INCLUDES. With SJ_ON=0 nothing here runs and docker-compose.sendjobs.yml is not merged.
#
# THE SCOPES. One stage, a list of senders: `sendjobs` runs module 2 then module 3 (every image of both is built), `sendjobs-m2` and `sendjobs-m3` one of them each (only its images are built). The split
# exists because one sender's matrix is about twenty minutes on a runner and both with every image built near fifty: a red module 2 run must not hide what module 3 does, and the lead can dispatch the two
# halves side by side.
#
# WHAT IS PROVEN, per sender (SJ_MODS), and how each proof is made unable to pass on a run that did not do the thing (the run is RED at the first failed assertion, naming the stage, the point, the database and
# the sink):
#   THE JOB IS TEMPLATED (Phase 5, chunk S9; tests/harness/jobscenario/send_content.go): its subject and HTML (and, but for the control and the outage, its text) are templates with spintax groups of four options and
#                   merge fields with fallbacks, and every good row carries merge data (first_name and topic, some absent or blank, one markup, one non-ASCII). The rows, the malformed lines, the repeats and the bounces are
#                   the matrix's own, so every count keeps its meaning. The platform's instances and the scenario program share ONE unsubscribe secret minted for the run (sj_mint, H_SJ_UNSUBSCRIBE_SECRET: mode 600, masked,
#                   never printed, scanned for by the leak check) and one public address: without both the platform refuses to confirm a send job. `verify` then holds, for every run below, two more properties read from the
#                   sink's RAW messages: rendered_bytes_equal_the_pure_render (the subject, the HTML part and the text part each recipient received are byte-identical to the pure render of that recipient's row for that job id,
#                   computed by the scenario program itself from the database AFTER the run through the platform's own TemplateRenderer, internal/render and internal/unsubscribe: the same job and recipient render the same
#                   across retries and a SIGKILL-resume of the platform) and unsubscribe_headers_on_every_message (one List-Unsubscribe with the recipient's own link and one List-Unsubscribe-Post, on every message).
#   SJ-C  control   one instance, no fault: a send job of SJ_ROWS lines (SJ_BAD malformed, SJ_DUP repeats, SJ_BOUNCE recipients the sink rejects with 550, every message held SJ_HOLD_MS by the sink) runs to
#                   `succeeded` and `verify` holds; the program's own control: a verify of a send job that was previewed and never confirmed fails for its reason. It is also the paired control of the outage
#                   (the same shape, no stop: no `stale` event).
#   SJ-K  kills     for each of the seven points of SJ_POINTS the platform's OWN process is killed by itself at that point (exit 137, OOMKilled false, the armed build's line), the database, the module's own
#                   tables, its report (pause, cancel) and the SINK are read AT THAT MOMENT and must be the mid-state of the point (sj_mid: a kill that landed at the end proves nothing), the instance is
#                   re-created without the fault, the confirm is replayed, the job is resumed where the point needs it (pause), runs to its end and `verify` holds: no row lost, none sent twice (counted at the
#                   sink per recipient), none charged twice, the drift views empty, module and platform equal item by item.
#   SJ-O  outage    the module's control container is STOPPED in the middle of a running job (module 3: its control and one of its workers), proven gone from the private network; for 25 s nothing is
#                   recorded, charged, invented or sent; after the staleness limit (one minute) a `stale` event exists and the job is still running; the module is started again (and its workers) and the job
#                   completes EXACTLY once (one completing, one succeeded, one release, the sink once per sent item: verify).
#   SJ-P  panic     (Phase 8 B1) the panic switch and the module's kill switch, thrown through the platform's REAL admin API by an administrator in the middle of a send job, three rounds per sender (the panic; the kill switch, with
#                   the control that another module's kill switch halts nothing here and that the instrument which proves a halt fails on a module that is working; the panic again with the platform instance SIGKILLed and
#                   re-created and a dial changed by hand put back): the module is halted and converged and its OWN dial says so, the send in flight finished and the platform reported it, NOTHING reaches the sink for SJ_P_WINDOW
#                   seconds (and nothing finishes at the module or is recorded by the platform), the release resumes it, the job completes and `verify` holds: the sink holds exactly one message per sent recipient. The evidence is
#                   `SJ P OK <module> <round> <name>` (sj_p_expected), each exactly once (sj_p_summary); its verifies are kept out of the matrix's counts.
#   evidence        every verify prints one `OK <name>` per invariant (SJ_VERIFY_OKS, the program's sendVerifyOKs), every kill keeps one `SJ KILL <module> <point>` line, every outage step one
#                   `SJ D6 OK <module> <name>` line (SJ_D6_OKS); the summary is RED on one missing, doubled or unknown.
# NOT required here, and said so in the NOT CHECKED lines: the two-instance leader kill (proved for module 1 by the scope jobs, J3).
# Nothing here prints a credential: no `set -x`, no environment dump; the scenario program prints neither a secret nor a token.

SJ_POINTS=(confirm.before_commit submit.before_module submit.after_module settle.after_commit release.mid_tx pause.after_module cancel.after_module)
# the lines a send job's `verify` must print, one each (tests/harness/jobscenario/send_verify.go, sendVerifyOKs: the selftest holds the two lists equal)
SJ_VERIFY_OKS=(
  rows_equal_results
  every_pending_row_has_one_result
  results_name_their_rows
  job_ended_as_its_path_says
  one_charge_per_item
  charges_equal_results_with_a_unit
  settlement_drift_empty
  balance_drift_empty
  reserve_closed
  one_release_per_reserve
  module_report_covers_the_submitted_rows
  module_report_equals_results
  module_report_equals_ledger
  module_holds_each_item_once
  sink_at_most_one_message_per_recipient
  sink_one_message_per_sent_item_none_otherwise
  sink_total_equals_sent
  rendered_bytes_equal_the_pure_render
  unsubscribe_headers_on_every_message
  events_follow_the_path_once_each
  nothing_invented
  proof_not_vacuous
  control_checks_detect_corruption
)
# the steps of an outage, each printed once per sender as `SJ D6 OK <module> <name>` (sj_d6_ok; the selftest holds the list equal to the calls of sj_outage)
SJ_D6_OKS=(
  module_gone_from_the_network
  stopped_in_the_middle_of_the_job
  nothing_recorded_charged_or_invented_while_down
  sink_quiet_while_down
  stale_raised_and_the_job_still_running
  module_and_workers_back
  completed_exactly_once
  control_without_a_stop_raised_no_stale
)
SJ_RUNS_PER_MODULE=9                         # the control, seven kills, the outage
SJ_MODS="${SJ_MODS:-m2 m3}"                  # set by run.sh from the scope
SJ_ROWS="${SJ_ROWS:-12}"; SJ_BAD="${SJ_BAD:-2}"; SJ_DUP="${SJ_DUP:-1}"; SJ_BOUNCE="${SJ_BOUNCE:-2}"   # 12 lines: 9 pending, of which 2 bounced and 7 sent
SJ_HOLD_MS="${SJ_HOLD_MS:-2000}"             # the sink holds every message 2 s: one lane sends 7 messages in about 15 s, so a kill, a pause and a cancel land with items still queued
SJ_OUTAGE_HOLD_MS="${SJ_OUTAGE_HOLD_MS:-3000}"   # the outage's job (and its control) is longer: about 25 s of sending, the stop lands after the first result
SJ_SETTLE_NTH="${SJ_SETTLE_NTH:-2}"          # settle.after_commit: the kill lands in the SECOND recording of results
SJ_STALE_WAIT="${SJ_STALE_WAIT:-180}"        # seconds to wait for the stale event (the senders' staleness limit is one minute in the instances: docker-compose.sendjobs.yml)
SJ_VERIFIED=0
SJ_CONTROL_JOB=""
SJ_UNSUB=""                                  # set by sj_mint (only the shell's copy: the leak scan looks for it)
SJ_TEXT_GENERATED="generated"                # the campaign of the control and of the outage has a BLANK text template: the platform makes the text part from the HTML (the kills use a text template of their own)

# ── stage 2: the unsubscribe secret ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# Since Phase 5 the platform REFUSES to confirm a send job without a link maker (PLATFORM_UNSUBSCRIBE_SECRET of at least 32 bytes and an https PLATFORM_PUBLIC_BASE_URL), and EnsureJobItems writes no item without
# one: both instances (jobs-a, jobs-b) and the scenario program (which makes the same links with the platform's own internal/unsubscribe to compute what each recipient must have received) are given the SAME secret and
# the same address by docker-compose.sendjobs.yml. The secret is DEDICATED to this scope (the jobs overlay lends its instances the module-1 key-derivation secret for the `jobs` scope, where no send job runs): called
# right AFTER jobs_mint (run.sh, stage 2, only when the stage is on), it mints 32 random bytes in hex, masks them BEFORE they are written anywhere, appends one line to the env file (written under umask 077, so mode
# 600, checked where the host keeps modes), and keeps the shell's copy for the leak scan. It is never printed.
sj_mint() {
  local u m other
  u="$(openssl rand -hex 32)"
  [ "${#u}" = 64 ] || die "could not mint the senders' unsubscribe secret (openssl rand printed ${#u} characters, want 64)"
  for other in "${JOBS_JWT:-}" "${JOBS_M1K:-}" "${JOBS_VENDOR:-}"; do
    [ "$u" != "$other" ] || die "the senders' unsubscribe secret equals another secret of this run: they must be different credentials (the jobs overlay's three are minted first, by jobs_mint)"
  done
  mask "$u"                                                              # masked BEFORE it is written anywhere or handed to any command
  [ -f "$WORK/harness.env" ] || die "the env file is missing: sj_mint runs after run.sh wrote it"
  if [ "$(uname -s)" = Linux ]; then
    m="$(stat -c '%a' "$WORK/harness.env" 2>/dev/null)"
    [ "$m" = 600 ] || die "the env file $WORK/harness.env is mode ${m:-unknown}, expected 600: it holds this run's secrets"
  fi
  ( umask 077; echo "H_SJ_UNSUBSCRIBE_SECRET=$u" >> "$WORK/harness.env" ) || die "could not append the senders' unsubscribe secret to the env file"
  SJ_UNSUB="$u"
  echo "  minted for the senders' scopes: 1 unsubscribe secret (32 random bytes in hex: it signs the link of every message) — masked, not printed"
}

sj_res_of() { case "$1" in m2) echo 1;; *) echo 0;; esac; }   # how many reserves a job of the module holds (module 3 is not metered)
sj_d6_ok() { echo "  SJ D6 OK $1 $2"; echo "SJ D6 OK $1 $2" >> "$WORK/sj-d6.log"; }

# sj_mid <module> <point>: the state the database, the module's own tables, its report and the sink must be in at the moment of the kill (the conditions of `jobscenario state`; @x is another field).
sj_mid() {
  local r; r="$(sj_res_of "$1")"
  case "$2" in
    confirm.before_commit) echo "status=previewed,confirmed=0,confirm_key_set=0,reserves=0,charges=0,results=0,balance_reserved=0,items_ensured=0,job_items=0,module_jobs=0,sink_msgs=0,rows>0";;
    submit.before_module)  echo "status=confirmed,started=0,stamped=0,events_running=0,items_ensured=1,job_items=@pending,module_jobs=0,results_module=0,sink_msgs=0,reserves=$r,releases=0";;
    submit.after_module)   echo "status=confirmed,started=0,stamped=0,events_running=0,items_ensured=1,job_items=@pending,module_jobs>0,module_jobs<=@pending,results_module=0,reserves=$r,releases=0,finished=0";;
    settle.after_commit)   echo "status=running,started=1,finished=0,events_running=1,stamped=@pending,module_jobs=@pending,results_module>0,results_module<@pending,releases=0,reserve_released=0,reserves=$r";;
    release.mid_tx)        echo "status=completing,started=1,finished=0,events_running=1,events_completing=1,results=@rows,results_module=@pending,module_terminal=@pending,releases=0,reserve_released=0,reserves=$r";;
    pause.after_module)    echo "status=paused,events_paused=1,events_module_paused=0,module_report_paused=1,module_report_complete=0,finished=0,releases=0,reserves=$r";;
    cancel.after_module)   echo "status=cancelling,cancel_requested=1,events_cancelling=1,events_completing=0,results_module_cancelled=0,module_cancelled>0,module_report_cancelled>0,finished=0,releases=0,reserves=$r";;
    *) die "sj_mid: $2 is not a point of the senders' matrix";;
  esac
}

# sj_up <service> [fault]: keeps the log of the container about to be re-created (a re-created container's log is gone, and the leak scan reads every one), then jobs_up.
sj_up() {
  SJ_GEN=$(( ${SJ_GEN:-0} + 1 ))
  if [ -n "$(jobs_cid "$1")" ]; then DC logs --no-color "$1" > "$WORK/sj-kept-$1-$SJ_GEN.log" 2>&1 || die "could not keep the log of $1 before it is re-created"; fi
  jobs_up "$@"
}

# sj_setup / sj_create <module> <tag> <hold ms> [text mode]: a user ready to send at the module and a draft of the scope's (templated) list (sj_setup also confirms it); sets JOB, PENDING, CREDITS. The text mode is
# `generated` (a blank text template: the platform makes the text from the HTML) or, left out, the campaign's own text template
sj_args() { echo "--api $JOBS_API_A --module $1 --rows $SJ_ROWS --bad $SJ_BAD --dup $SJ_DUP --bounce $SJ_BOUNCE --hold-ms $3 --tag $2${4:+ --text-mode $4}"; }
sj_created() {
  local f; f="$(jobs_fact created)"; JOB="$(jobs_get "$f" job)"; PENDING="$(jobs_get "$f" pending)"; CREDITS="$(jobs_get "$f" credits)"
  [ -n "$JOB" ] && [ "$PENDING" = "$((SJ_ROWS - SJ_BAD - SJ_DUP))" ] || die "$1: the 'created' fact has no job or $PENDING pending rows, want $((SJ_ROWS - SJ_BAD - SJ_DUP)): $f"
}
sj_create() { jobs_scn create $(sj_args "$@"); jobs_need "creating a $1 send job ($2)"; sj_created "$1 $2"; }
sj_setup() {
  jobs_scn setup $(sj_args "$@"); jobs_need "creating and confirming a $1 send job ($2)"; sj_created "$1 $2"
  [ "$(jobs_get "$(jobs_fact confirm)" outcome)" = ok ] || die "$1 $2: the confirm was not accepted: $(jobs_fact confirm)"
}

# sj_expect_oks <label>: JOBS_OUT holds each `OK <name>` of SJ_VERIFY_OKS exactly once and no other OK line
sj_expect_oks() {
  local label="$1" name c total
  for name in "${SJ_VERIFY_OKS[@]}"; do
    c="$(printf '%s\n' "$JOBS_OUT" | grep -cx "OK $name" || true)"
    [ "$c" = 1 ] || die "$label: the scenario program printed 'OK $name' $c time(s), want exactly once: the check did not run (or ran twice)"
  done
  total="$(printf '%s\n' "$JOBS_OUT" | grep -c '^OK ' || true)"
  [ "$total" = "${#SJ_VERIFY_OKS[@]}" ] || die "$label: the scenario program printed $total OK line(s), want exactly ${#SJ_VERIFY_OKS[@]}: it printed a line this stage does not know"
  printf '%s\n' "$JOBS_OUT" | grep '^OK ' | sed "s/^/$label /" >> "$WORK/sj-ok.log"
}

# sj_rendered_proof <label> <the `rendered` fact line>: the OK lines say the rendered bytes were held; this says the comparison had a subject (the program's own fact, read back): at least one message of a pending row was
# compared with its pure render and, from three on, they were not all the same message (a renderer that ignored the seed would give everyone one). A run without the fact, or with nothing compared, is RED.
sj_rendered_proof() {
  local label="$1" r="$2" c d
  [ -n "$r" ] || die "$label: the scenario program printed no 'rendered' fact: the comparison of the rendered bytes with the pure render did not run"
  c="$(jobs_get "$r" compared)"; d="$(jobs_get "$r" distinct)"
  case "$c" in ''|*[!0-9]*) die "$label: the 'rendered' fact has no count of compared messages: $(printf '%s' "$r" | cut -c1-300)";; esac
  [ "$c" -ge 1 ] || die "$label: the scenario program compared $c rendered message(s) with the pure render of their rows: the proof held of an empty set"
  if [ "$c" -ge 3 ]; then
    case "$d" in ''|*[!0-9]*) die "$label: the 'rendered' fact has no count of distinct messages: $(printf '%s' "$r" | cut -c1-300)";; esac
    [ "$d" -ge 2 ] || die "$label: the $c messages compared are all the same message ($d distinct): the spin did not vary from one recipient to the next"
  fi
  echo "  $label: the rendered bytes: $c message(s) of pending rows read from the sink's raw messages, ${d:-0} distinct, each equal to the pure render of its row for the job id (and to the module-facing row the platform wrote); each carries its own List-Unsubscribe pair"
}

# sj_verify <label> <job> <path>: a finished send job's invariants, every one printed and held, and the sink's per-recipient evidence
sj_verify() {
  local label="$1" job="$2" path="$3" f
  jobs_scn verify --job "$job" --path "$path"
  jobs_need "$label: verify of send job $job (path $path)"
  sj_expect_oks "$label"
  sj_rendered_proof "$label" "$(jobs_fact rendered)"
  SJ_VERIFIED=$((SJ_VERIFIED+1))
  f="$(jobs_fact verify)"
  echo "  $label: job $job holds ${#SJ_VERIFY_OKS[@]} of ${#SJ_VERIFY_OKS[@]} invariants: $(jobs_get "$f" status) by the path $path; pending $(jobs_get "$f" pending), sent $(jobs_get "$f" sent), bounced $(jobs_get "$f" bounced), cancelled $(jobs_get "$f" cancelled), failed $(jobs_get "$f" failed_items); charge rows $(jobs_get "$f" charge_rows); the sink holds $(jobs_get "$f" sink_messages) message(s) for the job's recipients"
  echo "     the sink, per recipient (messages / RCPT accepted, rejected, deferred / the module's state):"
  printf '%s\n' "$JOBS_OUT" | grep '^{"fact":"sink"' | while IFS= read -r l; do
    echo "       $(jobs_get "$l" rcpt): $(jobs_get "$l" messages) / $(jobs_get "$l" rcpt_accepted), $(jobs_get "$l" rcpt_rejected), $(jobs_get "$l" rcpt_deferred) / $(jobs_get "$l" module_state)"
  done
}

# sj_state <label> <job> <conditions> [--report]: the state must hold the conditions; red names the stage, what was read and what did not hold
sj_state() {
  local label="$1" job="$2" cond="$3"; shift 3
  jobs_scn state --job "$job" --expect "$cond" "$@"
  jobs_need "$label: the database, the module's tables and the sink are not as they must be ($cond)"
}

sj_stop_others() { DC stop -t 10 jobs-b >/dev/null 2>&1 || true; }   # ONE instance: the survivor of a kill is the restarted instance, not a second one that was already there

# ── SJ-C: the control ────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
sj_control() {
  local m="$1"
  STAGE="sendjobs-$m-control"; banner "SJ-C $m" "no fault: a send job of $SJ_ROWS lines at module ${m#m} runs to the end, every invariant holds, the sink holds each sent recipient once; the verifier fails where it must"
  sj_stop_others; sj_up jobs-a ""
  sj_setup "$m" control "$SJ_OUTAGE_HOLD_MS" "$SJ_TEXT_GENERATED"
  SJ_CONTROL_JOB="$JOB"
  jobs_wait_terminal "$JOB" 600
  sj_verify "SJ-C $m" "$JOB" normal
  sj_state "SJ-C $m" "$JOB" "status=succeeded,events_stale=0,events_completing=1,events_running=1,sink_max=1,sink_foreign=0"
  sj_program_controls "$m"
}

# the program's own control: a send job that was previewed and never confirmed is not a finished job
sj_program_controls() {
  sj_create "$1" never-confirmed 0
  jobs_expect_fail "SJ-C $1 control: verify of a send job that was previewed and never confirmed" "FAIL job_ended_as_its_path_says" verify --job "$JOB"
  jobs_expect_fail "SJ-C $1 control: ... and it names the module's report that holds nothing" "FAIL proof_not_vacuous" verify --job "$JOB"
}

# ── SJ-K: kills at the seven points ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
# sj_kill_point <module> <point> <nth or "">
sj_kill_point() {
  local m="$1" point="$2" nth="$3" spec f path=normal mid i s1 m1
  spec="$point"; [ -z "$nth" ] || spec="$point:$nth"
  STAGE="sendjobs-$m-kill-$point"; banner "SJ-K $m" "kill the platform at $spec during a module ${m#m} send job: the process kills ITSELF there; the database, the module and the sink are read at that moment; restarted without the fault, the job must end as if nothing had happened, nothing sent twice"
  sj_stop_others; sj_up jobs-a "$spec"
  case "$point" in
    confirm.before_commit)
      sj_create "$m" "kill-$point" "$SJ_HOLD_MS"
      echo "  the draft is previewed (job $JOB, $PENDING pending); the confirm is sent and the process dies INSIDE the request, with the transaction open"
      jobs_scn confirm --api "$JOBS_API_A" --job "$JOB" --expect no-response
      jobs_need "SJ-K $m $point: the confirm was meant to get no answer";;
    pause.after_module|cancel.after_module)
      sj_setup "$m" "kill-$point" "$SJ_HOLD_MS"
      JOBS_QUIET=1 jobs_scn wait --job "$JOB" --until running --min-results 1 --all-stamped --timeout 180 --poll-ms 50
      [ "$JOBS_RC" = 0 ] || { cat "$WORK/jobs-scn-last.txt"; die "SJ-K $m $point: the job did not reach running with a first result recorded: $(printf '%s' "$JOBS_ERR" | tail -2 | tr '\n' ' ')"; }
      if [ "$point" = pause.after_module ]; then
        path=pause; jobs_scn move --api "$JOBS_API_A" --job "$JOB" --op pause --expect-status paused; jobs_need "SJ-K $m $point: the user's pause of the running job"
      else
        path=cancel; jobs_scn move --api "$JOBS_API_A" --job "$JOB" --op cancel --expect-status cancelling; jobs_need "SJ-K $m $point: the user's cancel of the running job"
      fi
      echo "  the user's ${point%%.*} of the RUNNING job was answered; the engine tells the module at its next look and the process dies right after the module's answer";;
    *)
      sj_setup "$m" "kill-$point" "$SJ_HOLD_MS";;
  esac
  jobs_wait_exited jobs-a 150 || { JOBS_QUIET=0 jobs_scn state --job "$JOB" || true; die "SJ-K $m $point: jobs-a is still running 150 s after the job was driven: the fault point $spec was never hit (the job's state is above), or the armed variable did not reach the process"; }
  jobs_prove_killed jobs-a "$point" "${nth:-1}"
  # the mid-state: nothing of the platform writes now (module 2 or 3 works on, which can change only the module's columns and the sink, and the conditions name only what the dead process left)
  mid="$(sj_mid "$m" "$point")"
  case "$point" in pause.after_module|cancel.after_module) sj_state "SJ-K $m $point" "$JOB" "$mid" --report;; *) sj_state "SJ-K $m $point" "$JOB" "$mid";; esac
  echo "  mid-state holds at $spec: $mid"
  echo "SJ KILL $m $point" >> "$WORK/sj-kill.log"
  sj_up jobs-a ""
  jobs_scn confirm-retry --api "$JOBS_API_A" --job "$JOB"
  jobs_need "SJ-K $m $point: confirm-retry"
  f="$(jobs_fact confirm)"
  if [ "$point" = confirm.before_commit ]; then
    [ "$(jobs_get "$f" replayed)" = false ] && [ "$(jobs_get "$f" reserved)" = "$CREDITS" ] || die "SJ-K $m $point: the retried confirm should be the FIRST confirm (replayed false, reserved $CREDITS credits) because the transaction rolled back, got: $f"
    echo "  the retried confirm is the first confirm of the job: it held $(jobs_get "$f" reserved) credits, once"
  else
    [ "$(jobs_get "$f" replayed)" = true ] && [ "$(jobs_get "$f" reserved)" = "$CREDITS" ] || die "SJ-K $m $point: the retried confirm should be a REPLAY (replayed true, the same $CREDITS credits), got: $f"
    echo "  the retried confirm is a replay (the same key): it wrote nothing and reports the $(jobs_get "$f" reserved) credits the first confirm held"
  fi
  if [ "$point" = pause.after_module ]; then
    # the restarted engine reads the module's report, sees the campaign held and writes the module_paused note; nothing new reaches the sink while it is held; the user resumes
    i=0; while [ "$i" -lt 60 ]; do
      JOBS_QUIET=1 jobs_scn state --job "$JOB"; jobs_need "SJ-K $m $point: the state while waiting for the module_paused note"
      [ "$(jobs_get "$(jobs_fact state)" events_module_paused)" = 1 ] && break
      i=$((i+1)); sleep 1
    done
    [ "$i" -lt 60 ] || die "SJ-K $m $point: the restarted engine wrote no module_paused note in 60 s: $(jobs_fact state | cut -c1-400)"
    sleep 4   # an item that was in flight when the pause came finishes (the sink holds a message $SJ_HOLD_MS ms)
    JOBS_QUIET=1 jobs_scn state --job "$JOB"; jobs_need "SJ-K $m $point: the state while paused"
    s1="$(jobs_get "$(jobs_fact state)" sink_msgs)"; m1="$(jobs_get "$(jobs_fact state)" module_terminal)"
    sleep 8
    sj_state "SJ-K $m $point (held)" "$JOB" "status=paused,events_module_paused=1,sink_msgs=$s1,module_terminal=$m1,module_report_paused=1" --report
    echo "  the module holds the campaign (its report says paused, the note is written once): for 8 s nothing new reached the sink ($s1 message(s)) and no item ended ($m1); the user resumes"
    jobs_scn move --api "$JOBS_API_A" --job "$JOB" --op resume --expect-status running; jobs_need "SJ-K $m $point: the user's resume"
  fi
  jobs_wait_terminal "$JOB" 600
  sj_verify "SJ-K $m $point" "$JOB" "$path"
}

sj_kills() {
  local m="$1" p
  for p in "${SJ_POINTS[@]}"; do
    case "$p" in settle.after_commit) sj_kill_point "$m" "$p" "$SJ_SETTLE_NTH";; *) sj_kill_point "$m" "$p" "";; esac
  done
}

# ── SJ-O: the module is stopped in the middle of a job ────────────────────────────────────────────────────────────────────────────────────────────────────────────
sj_probe() { DC run --rm -T --no-deps --entrypoint wget jobscenario -q -T 3 -O /dev/null "$1" 2>&1; }

# sj_gone <module service>: the container is exited AND a request from a container on the private network gets no HTTP answer
sj_gone() {
  local svc="$1" st i=0 out rc
  while [ "$i" -lt 60 ]; do st="$(docker inspect -f '{{.State.Status}}' "$(jobs_cid "$svc")" 2>/dev/null)"; [ "$st" = exited ] && break; i=$((i+1)); sleep 2; done
  [ "$st" = exited ] || die "SJ-O: $svc is '$st' 120 s after the stop"
  out="$(sj_probe "http://$svc:8080/readyz")"; rc=$?
  [ "$rc" != 0 ] || die "SJ-O: $svc still answers: a request from a container on the private network to http://$svc:8080/readyz succeeded although the container is $st"
  case "$out" in
    *"server returned error"*) die "SJ-O: $svc still answers over the private network (an HTTP error, so something listens at the name): $(printf '%s' "$out" | head -2 | tr '\n' ' ')";;
    *"Connection refused"*|*"bad address"*|*"can't connect"*|*"timed out"*|*"nreachable"*) ;;
    *) die "SJ-O: the probe from the private network did not run, so 'gone' was not proven (wget printed: $(printf '%s' "$out" | head -3 | tr '\n' ' '))";;
  esac
  echo "  $svc is gone: the container is '$st' and a request from a container on the private network gets: $(printf '%s\n' "$out" | grep -m1 'wget:' || printf '%s\n' "$out" | head -1)"
}

# sj_m3_workers: module 3's three workers running, each with a heartbeat newer than now
sj_m3_workers() {
  local t0 wid i
  t0="$(psql_su "select clock_timestamp()")"; [ -n "$t0" ] || die "could not read the database clock"
  DC up -d --no-deps m3-worker m3-worker-2 m3-worker-3 >/dev/null 2>&1 || die "module 3's workers did not start again"
  for wid in "$M3_WORKER_ID" "$M3_WORKER2_ID" "$M3_WORKER3_ID"; do
    i=0; while [ "$i" -lt 60 ]; do
      [ "$(psql_su "select count(*) from send_byo.boxes where id = '$wid' and status = 'active' and last_heartbeat_at > '$t0'")" = 1 ] && break
      i=$((i+1)); sleep 2
    done
    [ "$i" -lt 60 ] || die "module 3's worker $wid has no heartbeat after $t0: it did not register with the Control again"
  done
  echo "  module 3's three workers are running and each heartbeated after $t0"
}

sj_outage() {
  local m="$1" svc f r0 c0 s0 keep i
  STAGE="sendjobs-$m-outage"; banner "SJ-O $m" "module ${m#m}'s control is STOPPED while a send job runs: the engine records, charges, invents and sends nothing, raises a stale event and waits; the module returns and the job completes exactly once"
  case "$m" in m2) svc=m2;; *) svc=m3;; esac
  sj_stop_others; sj_up jobs-a ""
  sj_setup "$m" outage "$SJ_OUTAGE_HOLD_MS" "$SJ_TEXT_GENERATED"
  JOBS_QUIET=1 jobs_scn wait --job "$JOB" --until running --min-results 1 --all-stamped --timeout 180 --poll-ms 50
  [ "$JOBS_RC" = 0 ] || { cat "$WORK/jobs-scn-last.txt"; die "SJ-O $m: the job did not reach running with a first result recorded: $(printf '%s' "$JOBS_ERR" | tail -2 | tr '\n' ' ')"; }
  if [ "$m" = m2 ]; then
    echo "  the job is running with its first results recorded; module 2's control is stopped now (docker compose stop: SIGTERM, a graceful drain; its grace period is 90 s)"
    DC stop m2 >/dev/null 2>&1 || die "SJ-O $m: could not stop module 2"
  else
    # one of module 3's three workers goes down with the control: one that holds NO send of this job in flight (send_byo.job_events names the worker of every assigned -> sending move), so that what is
    # proven is the platform's handling of a module and a worker that are gone, not module 3's at-least-once window of a worker killed in the middle of a send (NOT CHECKED says so)
    local busy wsvc="" pair
    busy="$(psql_su "select coalesce(string_agg(distinct e.box_id::text, ','), '') from send_byo.job_events e join send_byo.jobs j on j.id = e.job_id where j.campaign_id = '$JOB' and j.state::text in ('assigned', 'sending') and e.box_id is not null")" || die "SJ-O $m: could not read which of module 3's workers holds a send of the job"
    for pair in "m3-worker:$M3_WORKER_ID" "m3-worker-2:$M3_WORKER2_ID" "m3-worker-3:$M3_WORKER3_ID"; do
      case ",$busy," in *",${pair#*:},"*) ;; *) wsvc="${pair%%:*}"; break;; esac
    done
    [ -n "$wsvc" ] || die "SJ-O $m: every one of module 3's three workers holds a send of the job in flight ($busy): one lane per user cannot do that"
    echo "  the job is running with its first results recorded; module 3's control and its worker $wsvc (no send of the job in flight on it) are stopped now (docker compose stop: SIGTERM, a graceful drain)"
    DC stop m3 "$wsvc" >/dev/null 2>&1 || die "SJ-O $m: could not stop module 3 and its worker $wsvc"
  fi
  sj_gone "$svc"
  sj_d6_ok "$m" module_gone_from_the_network
  JOBS_QUIET=1 jobs_scn state --job "$JOB"; jobs_need "SJ-O $m: the state at the stop"
  f="$(jobs_fact state)"; r0="$(jobs_get "$f" results_module)"; c0="$(jobs_get "$f" charges)"; keep="$(jobs_get "$f" pending)"
  echo "  at the stop: $(printf '%s' "$f" | cut -c1-400)"
  [ "$r0" -ge 1 ] && [ "$r0" -lt "$keep" ] || die "SJ-O $m: at the stop the engine had recorded $r0 of $keep results: the stop did not land in the middle of the job (raise SJ_OUTAGE_HOLD_MS)"
  sj_d6_ok "$m" stopped_in_the_middle_of_the_job
  jobs_expect_fail "SJ-O $m control: verify of a send job that is still running" "FAIL job_ended_as_its_path_says" verify --job "$JOB"
  sleep 6   # a send that was in flight at the stop has had longer than the sink's hold to report
  JOBS_QUIET=1 jobs_scn state --job "$JOB"; jobs_need "SJ-O $m: the state after the drain"
  f="$(jobs_fact state)"; r0="$(jobs_get "$f" results_module)"; c0="$(jobs_get "$f" charges)"; s0="$(jobs_get "$f" sink_msgs)"
  i=0; while [ "$i" -lt 5 ]; do
    sleep 5
    JOBS_QUIET=1 jobs_scn state --job "$JOB" --expect "status=running,results_module=$r0,charges=$c0,results_invented=0,releases=0,finished=0,events_running=1,sink_msgs=$s0,sink_max<=1"
    jobs_need "SJ-O $m: during the outage (module ${m#m} down, $(( (i+1) * 5 )) s after the drain)"
    i=$((i+1))
  done
  echo "  for 25 s with module ${m#m} down: the job stayed running, results stayed $r0, charge rows $c0, nothing invented or released, the sink held $s0 message(s) for the job and no more"
  sj_d6_ok "$m" nothing_recorded_charged_or_invented_while_down
  sj_d6_ok "$m" sink_quiet_while_down
  i=0; f=""
  while [ "$i" -lt "$((SJ_STALE_WAIT / 10))" ]; do
    JOBS_QUIET=1 jobs_scn state --job "$JOB"; jobs_need "SJ-O $m: the state while waiting for the stale event"
    f="$(jobs_fact state)"
    [ "$(jobs_get "$f" events_stale)" -ge 1 ] && break
    i=$((i+1)); sleep 10
  done
  [ "$(jobs_get "$f" events_stale)" -ge 1 ] || die "SJ-O $m: no stale event $SJ_STALE_WAIT s into the outage (the senders' limit is one minute in the instances): $(printf '%s' "$f" | cut -c1-400)"
  sj_state "SJ-O $m (stale)" "$JOB" "status=running,results_module=$r0,charges=$c0,results_invented=0,events_stale>0,releases=0,finished=0,sink_msgs=$s0"
  echo "  the engine raised a stale event and the job is STILL running with the same $r0 results: flagged, not failed, expired or finished"
  sj_d6_ok "$m" stale_raised_and_the_job_still_running
  if [ "$m" = m2 ]; then
    DC up -d --no-deps --wait --wait-timeout 240 m2 >/dev/null 2>&1 || die "SJ-O $m: module 2 did not become healthy again"
    m2w_outage_worker
  else
    DC up -d --no-deps --wait --wait-timeout 240 m3 >/dev/null 2>&1 || die "SJ-O $m: module 3 did not become healthy again"
    sj_m3_workers
  fi
  sj_probe "http://$svc:8080/readyz" >/dev/null || die "SJ-O $m: module ${m#m} is healthy by its own check but /readyz does not answer from the private network"
  echo "  module ${m#m} is back: healthy by its own check and /readyz answers from a container on the private network; its workers heartbeat"
  sj_d6_ok "$m" module_and_workers_back
  jobs_wait_terminal "$JOB" 900
  sj_verify "SJ-O $m" "$JOB" normal
  sj_state "SJ-O $m (end)" "$JOB" "status=succeeded,finished=1,events_stale>0,events_running=1,events_completing=1,reserves=$(sj_res_of "$m"),results_invented=0,sink_max=1,sink_foreign=0"
  echo "  the job completed exactly once after the outage: one move to completing, one to succeeded, the reserve released once when it had a remainder (verify), every sent recipient once at the sink"
  sj_d6_ok "$m" completed_exactly_once
  [ -n "$SJ_CONTROL_JOB" ] || die "SJ-O $m: the control job of the same shape (SJ-C) is missing"
  sj_state "SJ-O $m (the control)" "$SJ_CONTROL_JOB" "status=succeeded,events_stale=0,finished=1"
  echo "  the paired control (the same job, no stop: $SJ_CONTROL_JOB) succeeded with no stale event"
  sj_d6_ok "$m" control_without_a_stop_raised_no_stale
}

# ── SJ-P: the panic switch and the kill switch (Phase 8, chunk B1) ─────────────────────────────────────────────────────────────────────────────────────────────────────
# WHAT IT PROVES, per sender. The platform has ONE panic switch and a kill switch per module (POST /v1/admin/switches/{panic|kill_m1|kill_m2|kill_m3}/engage and /release): engaged, they halt NEW dispatch in the module losslessly (module 2
# and module 3: their config dial dispatch_mode becomes accept_and_defer: intake is still accepted and queued, nothing is claimed or pushed, the send in flight finishes and is reported once), released, the module is put back. Three rounds, each a send job of
# SJ_P_ROWS lines held at the sink SJ_P_HOLD_MS per message (so that a send is in flight on demand and the job lasts about a minute), thrown in the MIDDLE of it by an administrator through the REAL admin API (the same
# administrator and tokens as stage J9: jobs_admin_new). The SINK counts every message per recipient, so each halt is read where mail leaves:
#   panic    the panic is engaged; the platform says the module is halted and CONVERGED and the module's OWN dial (read at its admin API, not through the platform) says accept_and_defer; the send in flight finishes and the platform has
#            recorded every item the module finished (results = the module's terminal items); the module still holds queued items (mid-job); for SJ_P_WINDOW seconds the sink's count of messages for the job's recipients, the module's
#            sent and terminal items and the platform's results and charges do NOT move, no recipient has two messages and the job stays running; the release puts the dial back (serving), the sink's count rises again, the job
#            completes and `verify` holds (the 23 invariants and the rendered bytes): the sink holds EXACTLY one message per sent recipient, no duplicate address and none missing, equal to the platform's results; the money invariants hold.
#   kill     the same for the module's own kill switch; and first a CONTROL: the kill switch of ANOTHER module is engaged and the sink KEEPS receiving (the switches say this module is not halted) while the very instrument that proves
#            a halt (halt-hold) FAILS on it, for its reason, then it is released.
#   restart  the panic again, and with it engaged the platform instance is SIGKILLed and re-created: it reads the switch from the database and still says halted and converged, nothing reaches the sink for the window; a dial changed BY HAND at
#            the module (set back to serving) is put back by the platform's reconcile loop.
# Every assertion prints `SJ P OK <module> <round> <name>` (sj_p_expected; sj_p_summary counts them: each exactly once, none unknown). The jobs are verified by the same invariants as the matrix's (sj_p_verify) but kept out of its counts.
SJ_P_ROWS="${SJ_P_ROWS:-24}"; SJ_P_BAD="${SJ_P_BAD:-2}"; SJ_P_DUP="${SJ_P_DUP:-1}"; SJ_P_BOUNCE="${SJ_P_BOUNCE:-2}"   # 24 lines: 21 pending, of which 2 bounced and 19 sent
SJ_P_HOLD_MS="${SJ_P_HOLD_MS:-3000}"           # the sink holds every message 3 s: 19 sends are about a minute, so the switch lands with most of the job still queued
SJ_P_WINDOW="${SJ_P_WINDOW:-30}"               # seconds the counters must not move
SJ_P_WHEN="${SJ_P_WHEN:-2}"                    # the switch is thrown when the platform has recorded this many results of the module for the job
SJ_P_ROUNDS=(panic kill restart)
SJ_P_COMMON=(
  switch_engaged_and_the_module_converged
  the_module_itself_says_it_is_halted
  in_flight_work_finished_and_the_platform_reported_it
  the_halt_landed_in_the_middle_of_the_job
  nothing_reaches_the_sink_while_halted
  release_puts_the_module_back_and_it_sends_again
  job_completed_with_one_message_per_sent_recipient
)
SJ_P_EXTRA=(
  panic:the_switches_are_idle_at_the_start
  panic:a_repeat_of_a_switch_is_a_conflict
  kill:a_kill_switch_of_another_module_halts_nothing_here
  kill:the_hold_instrument_fails_on_a_module_that_is_working
  restart:the_halt_holds_after_the_platform_restarted
  restart:the_loop_puts_back_a_dial_changed_by_hand
)

# sj_p_expected: every `<module> <round> <name>` the stage must print once, for the senders of the scope
sj_p_expected() {
  local m r p e
  for m in $SJ_MODS; do
    for r in "${SJ_P_ROUNDS[@]}"; do
      for p in "${SJ_P_COMMON[@]}"; do echo "$m $r $p"; done
      for e in "${SJ_P_EXTRA[@]}"; do
        if [ "${e%%:*}" = "$r" ]; then echo "$m $r ${e#*:}"; fi
      done
    done
  done
}

# sj_p_ok <module> <round> <name>: one assertion of SJ-P held: its line is printed and kept (sj_p_summary counts them)
sj_p_ok() {
  echo "  SJ P OK $1 $2 $3"
  echo "SJ P OK $1 $2 $3" >> "$WORK/sj-p.log"
}

# sj_p_setup <module> <tag>: a user ready to send, a draft of the scope's panic list (SJ_P_ROWS lines, held SJ_P_HOLD_MS per message, a blank text template) and its confirm; sets JOB and PENDING
sj_p_setup() {
  local m="$1" tag="$2" f
  jobs_scn setup --api "$JOBS_API_A" --module "$m" --rows "$SJ_P_ROWS" --bad "$SJ_P_BAD" --dup "$SJ_P_DUP" --bounce "$SJ_P_BOUNCE" --hold-ms "$SJ_P_HOLD_MS" --tag "$tag" --text-mode "$SJ_TEXT_GENERATED"
  jobs_need "creating and confirming a $m send job ($tag)"
  f="$(jobs_fact created)"; JOB="$(jobs_get "$f" job)"; PENDING="$(jobs_get "$f" pending)"
  [ -n "$JOB" ] && [ "$PENDING" = "$((SJ_P_ROWS - SJ_P_BAD - SJ_P_DUP))" ] || die "SJ-P $m $tag: the job has $PENDING pending rows, want $((SJ_P_ROWS - SJ_P_BAD - SJ_P_DUP)): $f"
  [ "$(jobs_get "$(jobs_fact confirm)" outcome)" = ok ] || die "SJ-P $m $tag: the confirm was not accepted: $(jobs_fact confirm)"
}

# sj_p_verify <label> <job>: a finished send job's invariants, every one printed and held (each OK line once, the rendered proof), kept apart from the matrix's own counts (SJ_VERIFIED and sj-ok.log are the control's, the kills' and the outage's)
sj_p_verify() {
  local label="$1" job="$2" name c total f
  jobs_scn verify --job "$job" --path normal
  jobs_need "$label: verify of send job $job (path normal)"
  for name in "${SJ_VERIFY_OKS[@]}"; do
    c="$(printf '%s\n' "$JOBS_OUT" | grep -cx "OK $name" || true)"
    [ "$c" = 1 ] || die "$label: the scenario program printed 'OK $name' $c time(s), want exactly once: the check did not run (or ran twice)"
  done
  total="$(printf '%s\n' "$JOBS_OUT" | grep -c '^OK ' || true)"
  [ "$total" = "${#SJ_VERIFY_OKS[@]}" ] || die "$label: the scenario program printed $total OK line(s), want exactly ${#SJ_VERIFY_OKS[@]}: it printed a line this stage does not know"
  sj_rendered_proof "$label" "$(jobs_fact rendered)"
  f="$(jobs_fact verify)"
  echo "  $label: job $job holds ${#SJ_VERIFY_OKS[@]} of ${#SJ_VERIFY_OKS[@]} invariants: $(jobs_get "$f" status); pending $(jobs_get "$f" pending), sent $(jobs_get "$f" sent), bounced $(jobs_get "$f" bounced), failed $(jobs_get "$f" failed_items); charge rows $(jobs_get "$f" charge_rows); the sink holds $(jobs_get "$f" sink_messages) message(s) for the job's recipients, one per sent recipient"
}

# sj_p_round <module> <round> <the switch the round engages> <the control's switch, or -> <1 when the round restarts the platform>
sj_p_round() {
  local m="$1" round="$2" sw="$3" ctl="$4" restart="$5" f job pend secs when=()
  STAGE="sendjobs-$m-panic-$round"
  banner "SJ-P $m $round" "a $m send job of $SJ_P_ROWS lines runs; $sw is engaged in the middle of it through the admin API: module ${m#m} halts its dispatch losslessly (nothing reaches the sink for $SJ_P_WINDOW s, the send in flight is finished and reported), then the release resumes it and the sink holds each sent recipient once"
  if [ "$round" = panic ]; then
    jobs_scn switches "${JOBS_ADM_ARGS[@]}" --expect "panic=0,kill_m1=0,kill_m2=0,kill_m3=0,${m}_halted=0,${m}_converged=1"
    jobs_need "SJ-P $m panic: the switches at the start (none engaged, module ${m#m} not halted)"
    sj_p_ok "$m" panic the_switches_are_idle_at_the_start
  fi
  sj_p_setup "$m" "panic-$round"
  job="$JOB"; pend="$PENDING"
  echo "  job $job ($pend pending) is confirmed; the switch is thrown when the platform has recorded $SJ_P_WHEN results of module ${m#m} for it"
  when=(--when-job "$job" --when-results "$SJ_P_WHEN")

  # the control of the kill round: the kill switch of ANOTHER module halts nothing here
  if [ "$ctl" != - ]; then
    jobs_sw "$ctl" engage --when-job "$job" --when-results 1
    jobs_scn switches "${JOBS_ADM_ARGS[@]}" --expect "$ctl=1,panic=0,kill_$m=0,${m}_halted=0"
    jobs_need "SJ-P $m $round control: the switches while only $ctl is engaged (module ${m#m} is not halted)"
    jobs_scn halt-grow --job "$job" --field sink_msgs --by 2 --timeout 45
    jobs_need "SJ-P $m $round control: the sink must keep receiving while $ctl is engaged"
    echo "  $ctl is engaged and module ${m#m} is NOT halted: the sink kept receiving ($(jobs_fact halt_grew | cut -c1-200))"
    jobs_expect_fail "SJ-P $m $round control: the instrument that proves a halt reports a module that is working" "FAIL halt_holds" halt-hold --job "$job" --seconds 10 --every-ms 1000
    jobs_sw "$ctl" release
    sj_p_ok "$m" "$round" a_kill_switch_of_another_module_halts_nothing_here
    sj_p_ok "$m" "$round" the_hold_instrument_fails_on_a_module_that_is_working
    when=()
  fi

  # the switch of the round: thrown, converged, and the module itself says so
  jobs_sw "$sw" engage ${when[@]+"${when[@]}"}
  jobs_scn switch-wait "${JOBS_ADM_ARGS[@]}" --module "$m" --halted true --timeout 60
  jobs_need "SJ-P $m $round: the platform did not report module ${m#m} halted and converged"
  secs="$(jobs_get "$(jobs_fact switch_waited)" seconds)"
  [ "${secs%%.*}" -le 30 ] || die "SJ-P $m $round: module ${m#m} took $secs s to converge on the halt (at most 30 s are allowed: the reconcile is every 2 s)"
  echo "  the platform says module ${m#m} is halted and converged $secs s after the answer to the switch: $(jobs_fact switch_waited | cut -c1-240)"
  sj_p_ok "$m" "$round" switch_engaged_and_the_module_converged
  jobs_scn module-dial --module "$m" --expect accept_and_defer
  jobs_need "SJ-P $m $round: module ${m#m}'s OWN dispatch_mode is not the halting one"
  sj_p_ok "$m" "$round" the_module_itself_says_it_is_halted
  jobs_scn halt-quiet --job "$job" --for-s 10 --timeout 120 --expect "status=running,results_module=@module_terminal,sink_max<=1,sink_foreign=0,results_invented=0"
  jobs_need "SJ-P $m $round: the send in flight did not finish and get reported (the module's terminal items and the platform's results must agree and stand still)"
  echo "  the in-flight send is finished and the platform has reported all of it: $(jobs_get "$(jobs_fact halt_quiet)" fields)"
  sj_p_ok "$m" "$round" in_flight_work_finished_and_the_platform_reported_it
  jobs_scn halt-state --job "$job" --expect "status=running,module_queued>0,results_module<@pending,finished=0,releases=0,results_invented=0,sink_max<=1,sink_foreign=0"
  jobs_need "SJ-P $m $round: the halt did not land in the middle of the job (the module holds no queued item, or the job has moved: raise SJ_P_ROWS or SJ_P_HOLD_MS)"
  sj_p_ok "$m" "$round" the_halt_landed_in_the_middle_of_the_job

  if [ "$round" = panic ]; then
    jobs_sw "$sw" engage --expect-status 409 --expect-code conflict    # a repeat is a conflict (the other half is the release's)
  fi

  if [ "$restart" = 1 ]; then
    echo "  the platform instance jobs-a is SIGKILLed and re-created with the switch engaged"
    docker kill -s KILL "$(jobs_cid jobs-a)" >/dev/null 2>&1 || die "SJ-P $m $round: could not SIGKILL the platform instance jobs-a"
    sj_up jobs-a ""
    jobs_scn switch-wait "${JOBS_ADM_ARGS[@]}" --module "$m" --halted true --timeout 90
    jobs_need "SJ-P $m $round: the re-created platform instance does not say module ${m#m} is halted and converged (the switch is in the database)"
    echo "  the re-created instance reads the switch from the database and says module ${m#m} is halted and converged: $(jobs_fact switch_waited | cut -c1-240)"
    # a dial changed BY HAND at the module while the switch is engaged: the loop puts it back
    jobs_scn module-dial --module "$m" --set serving
    jobs_need "SJ-P $m $round: the hand edit of module ${m#m}'s dispatch_mode"
    jobs_scn module-dial --module "$m" --expect accept_and_defer --wait 40
    jobs_need "SJ-P $m $round: the platform did not put the dial back within 40 s of a hand edit"
    echo "  module ${m#m}'s dispatch_mode was set to serving by hand and the platform put it back to accept_and_defer in $(jobs_get "$(jobs_fact module_dial)" seconds) s"
    sj_p_ok "$m" "$round" the_loop_puts_back_a_dial_changed_by_hand
    jobs_scn halt-quiet --job "$job" --for-s 10 --timeout 120 --expect "status=running,results_module=@module_terminal,sink_max<=1,sink_foreign=0,results_invented=0"
    jobs_need "SJ-P $m $round: after the restart and the hand edit the in-flight send did not finish and get reported"
    jobs_scn halt-state --job "$job" --expect "status=running,module_queued>0,results_module<@pending,finished=0,releases=0,results_invented=0"
    jobs_need "SJ-P $m $round: after the restart the job is not in the middle of its run, held (raise SJ_P_ROWS or SJ_P_HOLD_MS)"
  fi

  # THE HALT: nothing reaches the sink, and nothing moves at the module or in the platform, for the whole window
  jobs_scn halt-hold --job "$job" --seconds "$SJ_P_WINDOW" --every-ms 2000 --expect "status=running,sink_max<=1,sink_foreign=0,results_invented=0,finished=0,releases=0"
  jobs_need "SJ-P $m $round: the sink, the module or the platform moved while the switch was engaged"
  f="$(jobs_fact hold)"
  echo "  for $(jobs_get "$f" seconds) s ($(jobs_get "$f" polls) reads) NOTHING reached the sink, finished at the module or was recorded by the platform, and the job stayed running: $(jobs_get "$f" fields)"
  sj_p_ok "$m" "$round" nothing_reaches_the_sink_while_halted
  if [ "$restart" = 1 ]; then sj_p_ok "$m" "$round" the_halt_holds_after_the_platform_restarted; fi

  # THE RELEASE: the module is put back and sends again; the job completes with one message per sent recipient
  jobs_sw "$sw" release
  if [ "$round" = panic ]; then
    jobs_sw "$sw" release --expect-status 409 --expect-code conflict
    sj_p_ok "$m" "$round" a_repeat_of_a_switch_is_a_conflict
  fi
  jobs_scn switch-wait "${JOBS_ADM_ARGS[@]}" --module "$m" --halted false --timeout 90
  jobs_need "SJ-P $m $round: the platform did not report module ${m#m} released and put back"
  jobs_scn module-dial --module "$m" --expect serving --wait 10
  jobs_need "SJ-P $m $round: module ${m#m}'s OWN dispatch_mode is not serving after the release"
  jobs_scn halt-grow --job "$job" --field sink_msgs --by 1 --timeout 90
  jobs_need "SJ-P $m $round: nothing reaches the sink again after the release"
  echo "  released: module ${m#m}'s own dispatch_mode says serving and the sink receives again ($(jobs_fact halt_grew | cut -c1-200))"
  sj_p_ok "$m" "$round" release_puts_the_module_back_and_it_sends_again
  jobs_wait_terminal "$job" 900
  sj_p_verify "SJ-P $m $round" "$job"
  jobs_scn halt-state --job "$job" --expect "status=succeeded,finished=1,events_running=1,events_completing=1,sink_max=1,sink_foreign=0,sink_msgs=@module_sent,results_module=@pending,results_invented=0,module_queued=0"
  jobs_need "SJ-P $m $round: the finished job is not what a lossless resume leaves (the sink holds exactly the messages the module sent, each recipient once, the platform holds one result per item)"
  echo "  the job completed once: the sink holds exactly the messages the module sent (one per sent recipient, none twice, none foreign), the platform holds one result for each of the $pend pending rows"
  sj_p_ok "$m" "$round" job_completed_with_one_message_per_sent_recipient
}

# sj_panic <module>: the three rounds of SJ-P for one sender
sj_panic() {
  local m="$1" other
  case "$m" in m2) other=kill_m3;; *) other=kill_m2;; esac
  STAGE="sendjobs-$m-panic"
  sj_stop_others; sj_up jobs-a ""
  [ -n "$JOBS_ADMIN" ] || jobs_admin_new
  sj_p_round "$m" panic panic - 0
  sj_p_round "$m" kill "kill_$m" "$other" 0
  sj_p_round "$m" restart panic - 1
}

# sj_p_summary: the SJ-P evidence: every `<module> <round> <name>` of sj_p_expected printed exactly once and nothing else, by the lines sj_p_ok kept
sj_p_summary() {
  local m r p c total n=0
  [ -s "$WORK/sj-p.log" ] || die "no SJ-P line was kept: stage SJ-P proved nothing (it did not run, or it printed no assertion)"
  while read -r m r p; do
    c="$(grep -cx "SJ P OK $m $r $p" "$WORK/sj-p.log" || true)"
    [ "$c" = 1 ] || die "SJ-P printed 'SJ P OK $m $r $p' $c time(s), want exactly once: the assertion did not run (or ran twice)"
    n=$((n+1))
  done < <(sj_p_expected)
  [ "$n" -ge 10 ] || die "SJ-P expects only $n assertions: the list is empty or broken"
  total="$(grep -c '^SJ P OK ' "$WORK/sj-p.log" || true)"
  [ "$total" = "$n" ] || die "SJ-P printed $total 'SJ P OK' line(s), want exactly $n: it printed an assertion this stage does not know"
  echo "  SJ-P: $n of $n assertions held (the panic switch and the kill switch halted the sender's dispatch in the middle of a job, nothing reached the sink for $SJ_P_WINDOW s, the release resumed it with one message per sent recipient; the restart and the hand edit once)"
}

# ── the infrastructure ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
sj_has() { case " $SJ_MODS " in *" $1 "*) return 0;; esac; return 1; }

sj_infra() {
  STAGE=sendjobs-infra; banner "SJ-0" "the senders of the scope ($SJ_MODS), their workers, the controllable sink, one platform instance with the engine on, the scenario program compiled"
  DC pull jobscenario > "$WORK/sj-pull.log" 2>&1 || { tail -10 "$WORK/sj-pull.log" | sed 's/^/     | /'; die "the runner could not pull the digest-pinned image of the scenario program's container (service jobscenario)"; }
  ( cd "$PLATFORM_DIR" && CGO_ENABLED=0 GOTOOLCHAIN=local go build -tags harness -o "$WORK/out/jobscenario" ./tests/harness/jobscenario ) || die "the scenario program (tests/harness/jobscenario) did not compile"
  sj_up jobs-a ""
  if sj_has m2; then
    if [ "$SCOPE" != full ]; then DC up -d --wait --wait-timeout 240 m2 || die "module 2 did not become healthy"; m2w_stage_5c; fi
  fi
  if sj_has m3; then
    if [ "$SCOPE" != full ]; then
      DC up -d --wait --wait-timeout 240 m3 || die "module 3 did not become healthy"
      STAGE=m3-worker; banner "5b" "module 3's three workers (own token, own box row each), the SMTP sink and the controllable sink (stage 5b of the full run, the same function; the probes from jobs-a)"
      M3W_PROBE_SVC=jobs-a m3w_stage_5b
      STAGE=sendjobs-infra
    else
      sj_m3_workers
    fi
  fi
  DC up -d --wait --wait-timeout 180 smtp-ctl >/dev/null 2>&1 || die "the controllable sink (smtp-ctl) is not healthy"
  local mods; mods="$(printf '%s' "$SJ_MODS" | tr ' ' ',')"
  jobs_scn send-prepare --modules "$mods"
  jobs_need "preparing the senders (module 2's dials; module 3's From-gate in enforce against the fixture DNS m3dns; the sink reset)"
  echo "  the senders $SJ_MODS are up with their workers; the sink is reset; the scenario program is compiled; one platform instance (jobs-a) leads"
}

# ── the end: evidence, leak scan, exposure ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
sj_summary() {
  local nm=0 m p name want n c
  STAGE=sendjobs-summary; banner "SJ-S" "what the scenario program verified, the kills that landed and the outage steps"
  for m in $SJ_MODS; do nm=$((nm+1)); done
  [ "$nm" -ge 1 ] || die "the scope names no sender (SJ_MODS is empty): the stage proved nothing"
  want=$(( nm * SJ_RUNS_PER_MODULE ))
  [ "$SJ_VERIFIED" = "$want" ] || die "the stages ran $SJ_VERIFIED verify run(s), want $want ($nm sender(s) x the control, seven kills and the outage): a stage did not reach its verify"
  [ -s "$WORK/sj-ok.log" ] || die "no OK line was kept: the scenario program verified nothing"
  n="$(grep -c ' OK ' "$WORK/sj-ok.log" || true)"
  [ "$n" = "$(( want * ${#SJ_VERIFY_OKS[@]} ))" ] || die "$n OK line(s) were printed by the $SJ_VERIFIED verify runs, want $(( want * ${#SJ_VERIFY_OKS[@]} )) ($want runs x ${#SJ_VERIFY_OKS[@]} invariants)"
  [ -s "$WORK/sj-kill.log" ] || die "no kill was kept: stage SJ-K proved nothing"
  for m in $SJ_MODS; do
    for p in "${SJ_POINTS[@]}"; do
      c="$(grep -cx "SJ KILL $m $p" "$WORK/sj-kill.log" || true)"
      [ "$c" = 1 ] || die "the kill at $p of module ${m#m} is kept $c time(s), want exactly once: the point was not killed (or twice)"
    done
    for name in "${SJ_D6_OKS[@]}"; do
      c="$(grep -cx "SJ D6 OK $m $name" "$WORK/sj-d6.log" 2>/dev/null || true)"
      [ "$c" = 1 ] || die "the outage of module ${m#m} printed 'SJ D6 OK $m $name' $c time(s), want exactly once: the step did not run (or ran twice)"
    done
  done
  [ "$(grep -c '^SJ KILL ' "$WORK/sj-kill.log")" = "$(( nm * ${#SJ_POINTS[@]} ))" ] || die "the kill log holds $(grep -c '^SJ KILL ' "$WORK/sj-kill.log") line(s), want $(( nm * ${#SJ_POINTS[@]} )): a kill this stage does not know"
  [ "$(grep -c '^SJ D6 OK ' "$WORK/sj-d6.log")" = "$(( nm * ${#SJ_D6_OKS[@]} ))" ] || die "the outage log holds $(grep -c '^SJ D6 OK ' "$WORK/sj-d6.log") line(s), want $(( nm * ${#SJ_D6_OKS[@]} )): a step this stage does not know"
  echo "  $n OK lines from $SJ_VERIFIED verify runs ($want x ${#SJ_VERIFY_OKS[@]} invariants), by run:"
  sed 's/ OK .*//' "$WORK/sj-ok.log" | sort | uniq -c | sed 's/^/     /'
  echo "  kills: $(grep -c '^SJ KILL ' "$WORK/sj-kill.log") ($nm sender(s) x ${#SJ_POINTS[@]} points); outage steps: $(grep -c '^SJ D6 OK ' "$WORK/sj-d6.log") ($nm x ${#SJ_D6_OKS[@]})"
}

# the credentials of this run in no log that is kept or printed: the instances (every container, the ones re-created away included), the modules, their workers, the sink and the scenario program's own output
sj_secret_leak() {
  local svc f logs=() secrets=()
  for f in "$JOBS_JWT" "$M2_TOKEN" "$M3_TOKEN" "$M3_ADMIN_KEY" "$SINK_PASS" "${M2_ADMIN_KEY:-}" "${M2_WORKER_TOKEN:-}" "$M3_WORKER_TOKEN" "$M3_WORKER2_TOKEN" "$M3_WORKER3_TOKEN" "${SJ_UNSUB:-}"; do
    [ -n "$f" ] && secrets+=("$f")
  done
  [ "${#secrets[@]}" -ge 6 ] || die "only ${#secrets[@]} credential(s) of this run are known to the leak scan: it would look for almost nothing"
  [ -n "${SJ_UNSUB:-}" ] || die "the senders' unsubscribe secret is not known to the leak scan (sj_mint did not run): the one credential this scope adds would not be looked for"
  for svc in jobs-a smtp-ctl $(sj_has m2 && echo m2 m2-worker) $(sj_has m3 && echo m3 m3-worker m3-worker-2 m3-worker-3); do
    DC logs --no-color "$svc" > "$WORK/sjleak-$svc.log" 2>&1 || die "could not read the logs of $svc"
    case "$svc" in jobs-a|m2|m3) [ -s "$WORK/sjleak-$svc.log" ] || die "the log of $svc, which the leak check must read, is empty: the instrument matched nothing";; esac
    logs+=("$WORK/sjleak-$svc.log")
  done
  for f in "$WORK"/sj-kept-*.log "$WORK"/jobs-kill-*.log "$WORK/jobs-run.log"; do [ -s "$f" ] && logs+=("$f"); done
  for f in "${logs[@]}"; do
    if grep -qFf <(printf '%s\n' "${secrets[@]}") "$f"; then rm -f "$WORK"/sjleak-*.log; die "a credential of this run appears in $(basename "$f") (the log is not shown: it is public)"; fi
    if grep -qE 'eyJ[A-Za-z0-9_-]{5,}\.eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}' "$f"; then rm -f "$WORK"/sjleak-*.log; die "something shaped like a JWT (an access token) appears in $(basename "$f") (the log is not shown: it is public)"; fi
  done
  rm -f "$WORK"/sjleak-*.log
  echo "  none of the ${#secrets[@]} credentials of this run, nor anything shaped like a JWT, appears in ${#logs[@]} log(s): the instance (now and every container re-created away), the modules, their workers, the sink and the scenario program's output"
}

sj_exposure() {
  STAGE=exposure; banner 8 "scope $SCOPE: no service publishes a port; the network is internal"
  local ids id pb cnt=0
  DC ps --all --format json > "$WORK/ps.json" || die "docker compose ps failed"
  bash "$HERE/check-exposure.sh" "$WORK/ps.json" postgres jobs-a smtp-ctl $(sj_has m2 && echo m2 m2-worker) $(sj_has m3 && echo m3 m3-worker m3-worker-2 m3-worker-3 smtp-sink m3dns) || die "a service is reachable from outside the network"
  [ "$(docker network inspect "$PROJECT_NET" -f '{{.Internal}}')" = true ] || die "$PROJECT_NET is not an internal network"
  ids="$(DC ps -q)"; [ -n "$ids" ] || die "no running containers to inspect"
  for id in $ids; do
    pb="$(docker inspect -f '{{json .HostConfig.PortBindings}}' "$id")"; cnt=$((cnt+1))
    case "$pb" in '{}'|'null') ;; *) die "container $(docker inspect -f '{{.Name}}' "$id") has host port bindings: $pb";; esac
  done
  echo "  second instrument: $cnt containers inspected, none has a host port binding; network $PROJECT_NET internal=true"
}

# ── the whole stage, and the scope ──────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
sj_run() {
  local m
  : > "$WORK/sj-ok.log"; : > "$WORK/sj-kill.log"; : > "$WORK/sj-d6.log"; : > "$WORK/sj-p.log"; [ -f "$WORK/jobs-run.log" ] || : > "$WORK/jobs-run.log"
  # in a full run the legacy platform containers (engine OFF) would win the leader lock and hold every job where it is: they stop here
  if [ "$SCOPE" = full ]; then DC stop -t 10 platform platform-2 >/dev/null 2>&1 || true; fi
  sj_infra
  for m in $SJ_MODS; do
    sj_control "$m"
    sj_kills "$m"
    sj_outage "$m"
    sj_panic "$m"
  done
  sj_summary
  sj_p_summary
  sj_secret_leak
  sj_exposure
}

# H_SCOPE=sendjobs | sendjobs-m2 | sendjobs-m3: Postgres, the four migration chains, the install step after module 1's and the first admin (stages 1-4b ran), then the stage and nothing else. It never returns.
sj_scope_run() {
  STAGE=services; banner 5 "scope $SCOPE: the senders $SJ_MODS with their workers, the controllable sink and the platform instance jobs-a with the job engine on (module 1 is not started)"
  sj_run
  STAGE=done
  echo
  echo "================ NOT CHECKED (scope $SCOPE: what this run did not and could not vouch for)"
  sj_not_checked
  echo "  - everything outside the senders' job engine: module 1, the probe, the outage and leader stages of the full run and the ledger check are NOT run in this scope (H_SCOPE=full runs them)"
  echo
  echo "HARNESS RESULT: GREEN (scope $SCOPE: $SJ_VERIFIED verified send jobs, $(grep -c ' OK ' "$WORK/sj-ok.log" || true) invariant lines, $(grep -c '^SJ KILL ' "$WORK/sj-kill.log") kills, $(grep -c '^SJ D6 OK ' "$WORK/sj-d6.log") outage steps, $(grep -c "^SJ P OK " "$WORK/sj-p.log" || true) panic-switch assertions) — the platform's own process was killed at seven points of a send job and the senders were stopped mid-job: nothing lost, nothing sent twice at the sink, nothing charged twice; and the panic switch and the kill switch halted each sender in the middle of a job with nothing reaching the sink, then released it with one message per sent recipient"
  exit 0
}

sj_not_checked() {
  cat <<'EOF'
  - the TWO-INSTANCE leader kill is NOT repeated for the senders (it is proved for module 1 by the scope jobs, J3); every kill here runs ONE instance (jobs-b is stopped), so a kill hands over to a restart, never to a standby.
  - the kill points are the seven of SJ_POINTS (send-stage.sh), each hit by the real process killing ITSELF; start.before_running is killed for module 1 only (scope jobs). A kill at any other instant, a kill of a module
    together with the platform, two kills in a row in one job and an out-of-memory kill are not exercised. cancel.after_module is hit after every return of the module's cancel (success or not): the mid-state asserts
    the module's items cancelled, so a first cancel that failed is red, never a vacuous green.
  - the sink is the controllable sink (tests/harness/sink) for both senders: one job's recipients, held 2 s (3 s for the outage) each, two of them rejected 550 at RCPT TO. Not exercised: deferrals (4xx) and the
    attempt cap, a sink that drops the connection, more than one lane of a user, a real provider. Mailpit (smtp-sink) runs for module 3's stage 5b but no account of this stage names it.
  - the outages stop the module's control with `docker compose stop` (SIGTERM, a graceful drain); module 3 also loses one of its three workers, one that holds no send of the job in flight (a worker killed in the
    middle of a send, module 3's at-least-once window, is not exercised). A SIGKILL of a module, a module that answers 500 or garbage, a slow module
    and a network partition are not exercised; module 2's worker exits after its own reconnect budget and the stage starts it again (m2w_outage_worker), as module 2's design says the orchestrator does.
  - the modules' dials are the scope's: module 2's retry ladder, attempt cap, pacing and dispatch tick are shortened (send-prepare), module 3 sends on one lane with at most a second between sends, the senders'
    staleness limit is one minute in the instances. A list of more than twelve lines and a job that runs for hours are not exercised.
  - the RENDERED BYTES are held against the pure render that the platform's own code (jobs.TemplateRenderer, internal/render, internal/unsubscribe) makes of the job as the database holds it after the run: that the footer
    wording, the text conversion and the grammar are RIGHT is the unit tests' and the live template tests' business, not this proof's. One canonicalisation only: the wire's CR LF line endings are read as line feeds on both
    sides; every other byte of the subject, the HTML part and the text part must be equal (the senders' variation toggles are all off in this scope: a message a module re-encoded would be red, not normalised).
    Two templates and nine kinds of row serve every run (a text template of its own for the kills, a blank one made from the HTML for the control and the outage); a template error, a row skipped for a missing field,
    a link placed by the template itself in the HTML, the public unsubscribe endpoint and a real provider's reading of the List-Unsubscribe pair are not exercised here.
  - SJ-P (the panic switch and the kill switch) throws the switches through the admin API as ONE administrator whose session row the harness's superuser wrote with the triggers off (the second-factor enrolment is the harness's admin
    tests'), against ONE instance, in three jobs per sender of SJ_P_ROWS (24) lines held SJ_P_HOLD_MS (3000) per message at the sink; the sender is halted by its config dial dispatch_mode (accept_and_defer). NOT exercised: module 1
    (the scope jobs's stage J9), a halt while two instances take turns, a halt with the module DOWN when the switch is thrown, the platform's alert for a module that does not converge, the refusal of a confirm while halted (stage J9
    proves it for module 1: the refusal is one function of the job store for every module), a restart of the MODULE under the halt, the module's other rungs (refuse_new and stopped) and dispatch_enabled, and more than one lane or
    user. That the halt lands with items still queued depends on the sink holding each message long enough (SJ_P_HOLD_MS) for the platform's reconcile (2 s) to take effect first: the stage is red, naming it, when it does not hold.
EOF
  echo "NOT CHECKED: the two-instance leader kill for the senders (module 1 only), a kill at any instant but the seven points, a SIGKILL or a slow module, deferrals at the sink, more than one lane, a list of more than twelve lines, that the footer and the text conversion are right (the rendered bytes are held against the platform's own pure render only), a template error or a skipped row"
}
