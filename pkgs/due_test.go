package pkgs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
		p = append(p, Plan{Repo: r, NotBefore: notBefore})
	}
	l.write(month, "plan.json", p)
}

func (l ledger) report(month, file, repo string, dryRun bool, failed int) {
	l.write(month, file, []ExecuteResult{{Repo: repo, DryRun: dryRun, Failed: failed}})
}

func TestDuePlans(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	past := now.Add(-24 * time.Hour)
	future := now.Add(24 * time.Hour)
	auto := pkgConfig{AllowDelete: true, AutoDelete: true}

	t.Run("only repos with allow_delete and auto_delete", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", past, "auto", "manual", "not-allowed")
		repos := Repos{
			"auto":        auto,
			"manual":      {AllowDelete: true},
			"not-allowed": {AutoDelete: true},
		}
		due, err := DuePlans(l.dir, repos, now)
		require.NoError(t, err)
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "auto"}}, due)
	})

	t.Run("newest plan past its not_before wins", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-09", past, "r")
		l.plan("2026-11", past, "r")
		l.plan("2026-12", future, "r")
		due, err := DuePlans(l.dir, Repos{"r": auto}, now)
		require.NoError(t, err)
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "r"}}, due)
	})

	t.Run("nothing is due before the first not_before", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-12", future, "r")
		due, err := DuePlans(l.dir, Repos{"r": auto}, now)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("a clean real run in the ledger means done", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", past, "r")
		l.report("2026-11", "executed-r-1.json", "r", false, 0)
		due, err := DuePlans(l.dir, Repos{"r": auto}, now)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("a done newer plan does not fall back to an older one", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-09", past, "r")
		l.plan("2026-11", past, "r")
		l.report("2026-11", "executed-r-1.json", "r", false, 0)
		due, err := DuePlans(l.dir, Repos{"r": auto}, now)
		require.NoError(t, err)
		assert.Empty(t, due)
	})

	t.Run("dry runs and runs with failures do not count as done", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", past, "dry", "failed")
		l.report("2026-11", "executed-dry-1.json", "dry", true, 0)
		l.report("2026-11", "executed-failed-1.json", "failed", false, 2)
		due, err := DuePlans(l.dir, Repos{"dry": auto, "failed": auto}, now)
		require.NoError(t, err)
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "dry"}, {Month: "2026-11", Repo: "failed"}}, due)
	})

	t.Run("a report is matched by its repo, not a file name prefix", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", past, "tib", "tib-unstable")
		l.report("2026-11", "executed-tib-unstable-1.json", "tib-unstable", false, 0)
		due, err := DuePlans(l.dir, Repos{"tib": auto, "tib-unstable": auto}, now)
		require.NoError(t, err)
		assert.Equal(t, []DuePlan{{Month: "2026-11", Repo: "tib"}}, due)
	})

	t.Run("a repo missing from the newest plan uses its latest plan", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-10", past, "r")
		l.plan("2026-11", past, "other")
		due, err := DuePlans(l.dir, Repos{"r": auto}, now)
		require.NoError(t, err)
		assert.Equal(t, []DuePlan{{Month: "2026-10", Repo: "r"}}, due)
	})

	t.Run("other directories and months without a plan are ignored", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-10", past, "r")
		require.NoError(t, os.MkdirAll(filepath.Join(l.dir, "2026-11"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(l.dir, "notes"), 0o755))
		due, err := DuePlans(l.dir, Repos{"r": auto}, now)
		require.NoError(t, err)
		assert.Equal(t, []DuePlan{{Month: "2026-10", Repo: "r"}}, due)
	})

	t.Run("a malformed report fails instead of guessing", func(t *testing.T) {
		l := newLedger(t)
		l.plan("2026-11", past, "r")
		require.NoError(t, os.WriteFile(filepath.Join(l.dir, "2026-11", "executed-r-1.json"), []byte("{"), 0o644))
		_, err := DuePlans(l.dir, Repos{"r": auto}, now)
		assert.Error(t, err)
	})
}
