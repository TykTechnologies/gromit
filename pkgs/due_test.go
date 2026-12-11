package pkgs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	dueNow    = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	duePast   = dueNow.Add(-24 * time.Hour)
	dueFuture = dueNow.Add(24 * time.Hour)
	generated = time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)
	autoRepo  = pkgConfig{AllowDelete: true, AutoDelete: true}
)

// committedLongAgo is a commit history where every plan is past the
// 30-day grace.
func committedLongAgo(string) (time.Time, error) {
	return dueNow.Add(-60 * 24 * time.Hour), nil
}

type ledger struct {
	t   *testing.T
	dir string
}

func newLedger(t *testing.T) ledger {
	return ledger{t: t, dir: t.TempDir()}
}

func (l ledger) write(month, name string, v any) {
	l.t.Helper()
	require.NoError(l.t, os.MkdirAll(filepath.Join(l.dir, month), 0o755))
	raw, err := json.Marshal(v)
	require.NoError(l.t, err)
	require.NoError(l.t, os.WriteFile(filepath.Join(l.dir, month, name), raw, 0o644))
}

func (l ledger) plan(month string, notBefore time.Time, repos ...string) {
	var p []Plan
	for _, r := range repos {
		p = append(p, Plan{Repo: r, GeneratedAt: generated, NotBefore: notBefore})
	}
	l.write(month, "plan.json", p)
}

type run struct {
	repo     string
	dryRun   bool
	failed   int
	at       time.Time
	planTime time.Time
}

func (l ledger) report(month, file string, r run) {
	if r.planTime.IsZero() {
		r.planTime = generated
	}
	if r.at.IsZero() {
		r.at = dueNow.Add(-48 * time.Hour)
	}
	l.write(month, file, []ExecuteResult{{Repo: r.repo, DryRun: r.dryRun, Failed: r.failed, ExecutedAt: r.at, PlanGeneratedAt: r.planTime}})
}

func (l ledger) due(repos Repos) ([]DuePlan, []StuckPlan) {
	l.t.Helper()
	due, stuck, err := DuePlans(l.dir, repos, dueNow, committedLongAgo)
	require.NoError(l.t, err)
	return due, stuck
}

func TestDuePlans(t *testing.T) {
	t.Run("only repos with allow_delete and auto_delete", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "auto", "manual", "not-allowed")
		due, _ := l.due(Repos{
			"auto":        autoRepo,
			"manual":      {AllowDelete: true},
			"not-allowed": {AutoDelete: true},
		})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "auto"}}, due)
	})

	t.Run("a plan without a preview gets a dry run first", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "r", Delete: false}}, due)
	})

	t.Run("a preview at least 20 hours old allows the delete", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		l.report("2026-11", "executed-r-1.json", run{repo: "r", dryRun: true, at: dueNow.Add(-21 * time.Hour)})
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "r", Delete: true}}, due)
	})

	t.Run("a fresh preview waits", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		l.report("2026-11", "executed-r-1.json", run{repo: "r", dryRun: true, at: dueNow.Add(-2 * time.Hour)})
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Empty(t, due)
	})

	t.Run("a preview of an older version of the plan does not count", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		l.report("2026-11", "executed-r-1.json", run{repo: "r", dryRun: true, planTime: generated.Add(-time.Hour)})
		l.report("2026-11", "executed-r-2.json", run{repo: "r", planTime: generated.Add(-time.Hour)})
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "r", Delete: false}}, due)
	})

	t.Run("newest plan past its not_before wins", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-09", duePast, "r")
		l.plan("2026-11", duePast, "r")
		l.plan("2026-12", dueFuture, "r")
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "r"}}, due)
	})

	t.Run("a plan committed less than 30 days ago is not due", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-10", duePast, "r")
		l.plan("2026-11", duePast, "r")
		recent := func(m string) (time.Time, error) {
			if m == "2026-11" {
				return dueNow.Add(-10 * 24 * time.Hour), nil
			}
			return committedLongAgo(m)
		}
		due, _, err := DuePlans(l.dir, Repos{"r": autoRepo}, dueNow, recent)
		require.NoError(t, err)
		assert.Equal(t, []DuePlan{{Month: "2026-10", Repo: "r"}}, due)
	})

	t.Run("an unknown commit time fails instead of guessing", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		_, _, err := DuePlans(l.dir, Repos{"r": autoRepo}, dueNow, func(string) (time.Time, error) {
			return time.Time{}, errors.New("no history")
		})
		assert.Error(t, err)
	})

	t.Run("nothing is due before the first not_before", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-12", dueFuture, "r")
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Empty(t, due)
	})

	t.Run("a clean real run in the ledger means done", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		l.report("2026-11", "executed-r-1.json", run{repo: "r"})
		due, stuck := l.due(Repos{"r": autoRepo})
		assert.Empty(t, due)
		assert.Empty(t, stuck)
	})

	t.Run("a done newer plan does not fall back to an older one", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-09", duePast, "r")
		l.plan("2026-11", duePast, "r")
		l.report("2026-11", "executed-r-1.json", run{repo: "r"})
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Empty(t, due)
	})

	t.Run("a done older plan does not mark a newer one done", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-09", duePast, "r")
		l.plan("2026-11", duePast, "r")
		l.report("2026-09", "executed-r-1.json", run{repo: "r"})
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "r"}}, due)
	})

	t.Run("a run with failures is retried, then reported as stuck", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		l.report("2026-11", "executed-r-0.json", run{repo: "r", dryRun: true})
		l.report("2026-11", "executed-r-1.json", run{repo: "r", failed: 2})
		due, stuck := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "r", Delete: true}}, due)
		assert.Empty(t, stuck)

		l.report("2026-11", "executed-r-2.json", run{repo: "r", failed: 2})
		l.report("2026-11", "executed-r-3.json", run{repo: "r", failed: 1})
		due, stuck = l.due(Repos{"r": autoRepo})
		assert.Empty(t, due)
		assert.Equal(t, []StuckPlan{{Month: "2026-11", Repo: "r", Attempts: 3}}, stuck)
	})

	t.Run("a report is matched by its repo, not a file name prefix", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "tib", "tib-unstable")
		l.report("2026-11", "executed-tib-unstable-1.json", run{repo: "tib-unstable"})
		due, _ := l.due(Repos{"tib": autoRepo, "tib-unstable": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "tib"}}, due)
	})

	t.Run("a repo missing from the newest plan uses its latest plan", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-10", duePast, "r")
		l.plan("2026-11", duePast, "other")
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-10", Repo: "r"}}, due)
	})

	t.Run("other directories and months without a plan are ignored", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-10", duePast, "r")
		require.NoError(t, os.MkdirAll(filepath.Join(l.dir, "2026-11"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(l.dir, "notes"), 0o755))
		due, _ := l.due(Repos{"r": autoRepo})
		assert.Equal(t, []DuePlan{{Month: "2026-10", Repo: "r"}}, due)
	})

	t.Run("a malformed report fails instead of guessing", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", duePast, "r")
		require.NoError(t, os.WriteFile(filepath.Join(l.dir, "2026-11", "executed-r-1.json"), []byte("{"), 0o644))
		_, _, err := DuePlans(l.dir, Repos{"r": autoRepo}, dueNow, committedLongAgo)
		assert.Error(t, err)
	})
}
