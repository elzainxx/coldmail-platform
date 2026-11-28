//go:build harness

package harness

import (
	"errors"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// Chunk C8, the stuck-jobs read (internal/admin Store.StuckJobs, GET /v1/admin/ops/stuck-jobs), on a real database. A job is stuck when it is BEING EXECUTED (running, cancelling, completing: a paused
// job is the user's) and its last progress is older than the limit by the database's clock. The signal is platform.jobs.last_progress_at, which the engine writes and the lifecycle guard starts when a
// job begins to run.
//
// Runs in db-tests (no module container): the runner is its first real run.

type amodJobs struct {
	stuckRunning, freshRunning, paused, cancelling, completing, succeeded string
}

// amodSeedJobs builds the world of the test: five customers' jobs in five situations, each with its last progress set (a plain annotation the lifecycle guard lets through).
//
//	stuckRunning  user A, module 1, running, last progress 3 hours ago
//	freshRunning  user B, module 2, running, last progress 5 minutes ago
//	paused        user C, module 2, paused while running, last progress 3 hours ago (the user's, never stuck)
//	cancelling    user A, module 2, cancelling, last progress 90 minutes ago, flagged by the engine
//	completing    user C, module 1, completing, last progress 2 hours ago
//	succeeded     user B, module 1, succeeded, last progress 5 hours ago (over)
func amodSeedJobs(e *amodEnv) amodJobs {
	e.t.Helper()
	j := amodJobs{
		stuckRunning: e.newJob(mnyUserA, "m1"), freshRunning: e.newJob(mnyUserB, "m2"), paused: e.newJob(mnyUserC, "m2"),
		cancelling: e.newJob(mnyUserA, "m2"), completing: e.newJob(mnyUserC, "m1"), succeeded: e.newJob(mnyUserB, "m1"),
	}
	e.setStatus(j.stuckRunning, "running")
	e.setStatus(j.freshRunning, "running")
	jobPauseWhileRunning(e.t, e.admin, j.paused)
	e.setStatus(j.cancelling, "cancelling")
	e.setStatus(j.completing, "completing")
	e.setStatus(j.succeeded, "succeeded")
	for id, ago := range map[string]string{
		j.stuckRunning: "3 hours", j.freshRunning: "5 minutes", j.paused: "3 hours", j.cancelling: "90 minutes", j.completing: "2 hours", j.succeeded: "5 hours",
	} {
		e.exec("UPDATE platform.jobs SET last_progress_at = now() - $2::interval WHERE id = $1", id, ago)
	}
	e.exec("UPDATE platform.jobs SET stale_alerted_at = now() WHERE id = $1", j.cancelling)
	return j
}

func amodIDs(jobs []admin.StuckJob) []string {
	out := make([]string, len(jobs))
	for i, j := range jobs {
		out[i] = j.ID
	}
	return out
}

func amodSame(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestAdmin_StuckJobs_ListsTheExecutingJobsPastTheLimitOldestFirstAndNothingElse: at 30 minutes, three jobs: the stuck running one, the completing one and the cancelling one, oldest progress first, each with its
// owner's address, module, status and age. The fresh one (5 minutes), the paused one (the user's), and the finished one are not listed. The controls are the other limits: at 1 minute the fresh job joins (the limit
// IS what decides), at 4 hours nobody is listed.
func TestAdmin_StuckJobs_ListsTheExecutingJobsPastTheLimitOldestFirstAndNothingElse(t *testing.T) {
	e := newAmodEnv(t)
	j := amodSeedJobs(e)
	ctx := testCtx(t)

	jobs, next, err := e.st.StuckJobs(ctx, mnyAdminA, 30*time.Minute, "", 50)
	if err != nil || next != "" {
		t.Fatalf("StuckJobs: %v (next %q)", err, next)
	}
	if got, want := amodIDs(jobs), []string{j.stuckRunning, j.completing, j.cancelling}; !amodSame(got, want) {
		t.Fatalf("the stuck jobs are %v, want %v (oldest progress first; the fresh, the paused and the finished job left out)", got, want)
	}
	by := map[string]admin.StuckJob{}
	for _, s := range jobs {
		by[s.ID] = s
	}
	if s := by[j.stuckRunning]; s.UserID != mnyUserA || s.UserEmail != "money-a@example.test" || s.Module != "m1" || s.Status != "running" || s.IdleMinutes < 179 || s.IdleMinutes > 185 ||
		s.LastProgressAt == nil || s.EngineFlaggedAt != nil || s.IdlePolls != 0 || !s.Since.Equal(*s.LastProgressAt) {
		t.Errorf("the stuck running job is %+v", s)
	}
	if s := by[j.cancelling]; s.Module != "m2" || s.Status != "cancelling" || s.IdleMinutes < 89 || s.IdleMinutes > 95 || s.EngineFlaggedAt == nil {
		t.Errorf("the cancelling job is %+v, want the engine's own flag shown", s)
	}
	if s := by[j.completing]; s.Status != "completing" || s.UserEmail != "money-c@example.test" {
		t.Errorf("the completing job is %+v", s)
	}

	// the controls: the limit is what decides, and the paused and finished jobs are never listed whatever the limit
	low, _, err := e.st.StuckJobs(ctx, mnyAdminA, time.Minute, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := amodIDs(low), []string{j.stuckRunning, j.completing, j.cancelling, j.freshRunning}; !amodSame(got, want) {
		t.Errorf("at one minute the stuck jobs are %v, want %v", got, want)
	}
	high, _, err := e.st.StuckJobs(ctx, mnyAdminA, 4*time.Hour, "", 50)
	if err != nil || len(high) != 0 {
		t.Errorf("at four hours the stuck jobs are %v (%v), want none", amodIDs(high), err)
	}
}

// TestAdmin_StuckJobs_PagesByTheProgressTimeAndAKeysetCursor: pages of one follow the oldest-first order to the end, each job once; a forged cursor is refused before any query.
func TestAdmin_StuckJobs_PagesByTheProgressTimeAndAKeysetCursor(t *testing.T) {
	e := newAmodEnv(t)
	j := amodSeedJobs(e)
	ctx := testCtx(t)
	var seen []string
	cursor := ""
	for i := 0; i < 5; i++ {
		page, next, err := e.st.StuckJobs(ctx, mnyAdminA, 30*time.Minute, cursor, 1)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, amodIDs(page)...)
		if next == "" {
			break
		}
		cursor = next
	}
	if want := []string{j.stuckRunning, j.completing, j.cancelling}; !amodSame(seen, want) {
		t.Fatalf("pages of one gave %v, want %v", seen, want)
	}
	for _, bad := range []string{"!!!", "bm90LWEtY3Vyc29y", "MjAzMC0wMS0wMVQwMDowMDowMFp8bm90LWEtdXVpZA"} {
		if _, _, err := e.st.StuckJobs(ctx, mnyAdminA, 30*time.Minute, bad, 10); !errors.Is(err, admin.ErrInvalid) {
			t.Errorf("a forged cursor %q: %v, want a validation error", bad, err)
		}
	}
}

// TestAdmin_StuckJobs_AJobWithNoRecordedProgressFallsBackToItsStartNotToForever: the engine's own order is last progress, then start. A running job whose last_progress_at is NULL started moments ago, so
// it is not stuck at 30 minutes and not at 1 minute either; the control is the same job with its progress set old, which is listed.
func TestAdmin_StuckJobs_AJobWithNoRecordedProgressFallsBackToItsStartNotToForever(t *testing.T) {
	e := newAmodEnv(t)
	job := e.newJob(mnyUserA, "m2")
	e.setStatus(job, "running")
	e.exec("UPDATE platform.jobs SET last_progress_at = NULL WHERE id = $1", job)
	for _, after := range []time.Duration{time.Minute, 30 * time.Minute} {
		jobs, _, err := e.st.StuckJobs(testCtx(t), mnyAdminA, after, "", 50)
		if err != nil || len(jobs) != 0 {
			t.Fatalf("a job started a moment ago with no progress, limit %v: %v (%v), want none", after, amodIDs(jobs), err)
		}
	}
	e.exec("UPDATE platform.jobs SET last_progress_at = now() - interval '2 hours' WHERE id = $1", job)
	jobs, _, err := e.st.StuckJobs(testCtx(t), mnyAdminA, 30*time.Minute, "", 50)
	if err != nil || len(jobs) != 1 || jobs[0].ID != job {
		t.Fatalf("control: the same job with old progress: %v (%v), want it listed", amodIDs(jobs), err)
	}
}

// TestAdmin_StuckJobs_ADisabledAdministratorIsRefusedAtOnceAndNothingIsAuditedForARead: the store checks the administrator inside its own transaction, so one disabled a moment ago gets nothing; the read itself
// writes no audit row (it is job metadata, not content).
func TestAdmin_StuckJobs_ADisabledAdministratorIsRefusedAtOnceAndNothingIsAuditedForARead(t *testing.T) {
	e := newAmodEnv(t)
	amodSeedJobs(e)
	mark := e.mark()
	if jobs, _, err := e.st.StuckJobs(testCtx(t), mnyAdminA, 30*time.Minute, "", 50); err != nil || len(jobs) == 0 {
		t.Fatalf("control: an active administrator: %v (%v)", amodIDs(jobs), err)
	}
	if n := len(e.rowsAfter(mark)); n != 0 {
		t.Fatalf("a read of the stuck jobs wrote %d audit rows", n)
	}
	e.exec("UPDATE platform.admins SET disabled_at = now() WHERE id = $1", mnyAdminA)
	if jobs, _, err := e.st.StuckJobs(testCtx(t), mnyAdminA, 30*time.Minute, "", 50); !errors.Is(err, admin.ErrNotAdmin) || jobs != nil {
		t.Fatalf("a disabled administrator: %v (%v), want ErrNotAdmin and no jobs", amodIDs(jobs), err)
	}
}
