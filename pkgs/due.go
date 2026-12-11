package pkgs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// DuePlan is one step the scheduled deletion should take for a plan:
// the month directory in the plans repo, the packagecloud repo within
// it, and whether to delete (false means a dry run that records a
// preview in the ledger first).
type DuePlan struct {
	Month  string `json:"month"`
	Repo   string `json:"repo"`
	Delete bool   `json:"delete"`
}

// StuckPlan is a plan whose real runs keep failing; it is no longer
// retried automatically and needs a person.
type StuckPlan struct {
	Month    string `json:"month"`
	Repo     string `json:"repo"`
	Attempts int    `json:"attempts"`
}

const (
	// minPlanCommitAge matches the deletion workflow's check on the age of the
	// plan's commit in the plans repo.
	minPlanCommitAge = 30 * 24 * time.Hour
	// previewWait is how long a dry-run report sits in the ledger
	// before the scheduled run deletes.
	previewWait = 20 * time.Hour
	// maxFailedRuns stops daily retries of a plan whose real runs fail.
	maxFailedRuns = 3
)

var monthDir = regexp.MustCompile(`^\d{4}-\d{2}$`)

// CommitTimeFunc returns when plans/<month>/plan.json was last committed
// to the plans repo.
type CommitTimeFunc func(month string) (time.Time, error)

// DuePlans reads the plans repo checkout (the directory holding one
// YYYY-MM directory per plan) and returns the steps the scheduled
// deletion should take. The ledger is the only input: nothing is
// derived from packagecloud here, and the deletion step re-checks every
// gate.
//
// For each repo with both allow_delete and auto_delete, only the newest
// plan whose not_before has passed and whose commit is at least 30 days
// old is considered. Every plan is derived from the live repo with the
// current policy, so a newer plan already lists whatever an older one
// left behind. Reports count for a plan only when they were made from
// that exact plan (same generated_at). Then:
//   - a successful real run (no failures) means the plan is done;
//   - without a dry-run report, the step is a dry run, so the preview
//     is in the ledger before anything is deleted;
//   - once the newest dry run is at least 20 hours old, the step deletes;
//   - after 3 real runs with failures the plan is reported as stuck
//     instead of being retried.
func DuePlans(plansDir string, repos Repos, now time.Time, committed CommitTimeFunc) ([]DuePlan, []StuckPlan, error) {
	entries, err := os.ReadDir(plansDir)
	if err != nil {
		return nil, nil, err
	}
	var months []string
	for _, e := range entries {
		if e.IsDir() && monthDir.MatchString(e.Name()) {
			months = append(months, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(months)))

	var names []string
	for name, cfg := range repos {
		if cfg.AllowDelete && cfg.AutoDelete {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	plans := make(map[string][]Plan)
	reports := make(map[string][]ExecuteResult)
	for _, m := range months {
		dir := filepath.Join(plansDir, m)
		raw, err := os.ReadFile(filepath.Join(dir, "plan.json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		var p []Plan
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, nil, fmt.Errorf("%s/plan.json: %w", m, err)
		}
		plans[m] = p

		files, err := filepath.Glob(filepath.Join(dir, "executed-*.json"))
		if err != nil {
			return nil, nil, err
		}
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				return nil, nil, err
			}
			var r []ExecuteResult
			if err := json.Unmarshal(raw, &r); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", f, err)
			}
			reports[m] = append(reports[m], r...)
		}
	}

	commitTimes := make(map[string]time.Time)
	var due []DuePlan
	var stuck []StuckPlan
	for _, name := range names {
		for _, m := range months {
			p, ok := findPlan(plans[m], name)
			if !ok || now.Before(p.NotBefore) {
				continue
			}
			ct, ok := commitTimes[m]
			if !ok {
				if ct, err = committed(m); err != nil {
					return nil, nil, fmt.Errorf("commit time of %s/plan.json: %w", m, err)
				}
				commitTimes[m] = ct
			}
			if now.Sub(ct) < minPlanCommitAge {
				continue
			}

			// Report file names share prefixes (tyk-identity-broker and
			// tyk-identity-broker-unstable), so match on the report's repo.
			var done bool
			var failedRuns int
			var lastDryRun time.Time
			for _, r := range reports[m] {
				if r.Repo != name || !r.PlanGeneratedAt.Equal(p.GeneratedAt) {
					continue
				}
				switch {
				case r.DryRun:
					if r.ExecutedAt.After(lastDryRun) {
						lastDryRun = r.ExecutedAt
					}
				case r.Failed == 0:
					done = true
				default:
					failedRuns++
				}
			}
			switch {
			case done:
			case failedRuns >= maxFailedRuns:
				stuck = append(stuck, StuckPlan{Month: m, Repo: name, Attempts: failedRuns})
			case lastDryRun.IsZero():
				due = append(due, DuePlan{Month: m, Repo: name})
			case now.Sub(lastDryRun) >= previewWait:
				due = append(due, DuePlan{Month: m, Repo: name, Delete: true})
			}
			break
		}
	}
	return due, stuck, nil
}

func findPlan(plans []Plan, repo string) (Plan, bool) {
	for _, p := range plans {
		if p.Repo == repo {
			return p, true
		}
	}
	return Plan{}, false
}
