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

// DuePlan is one plan the scheduled deletion should execute: the month
// directory in the plans repo and the packagecloud repo within it.
type DuePlan struct {
	Month string `json:"month"`
	Repo  string `json:"repo"`
}

var monthDir = regexp.MustCompile(`^\d{4}-\d{2}$`)

// DuePlans reads the plans repo checkout (the directory holding one
// YYYY-MM directory per plan) and returns the plans that are due for
// deletion. The ledger is the only input: nothing is derived from
// packagecloud here, and the deletion step re-checks every gate.
//
// For each repo with both allow_delete and auto_delete, only the newest
// plan whose not_before has passed is considered. Every plan is derived
// from the live repo with the current policy, so a newer plan already
// lists whatever an older one left behind. That plan is due unless the
// ledger already holds a real (not dry-run) execution report for it
// with no failures.
func DuePlans(plansDir string, repos Repos, now time.Time) ([]DuePlan, error) {
	entries, err := os.ReadDir(plansDir)
	if err != nil {
		return nil, err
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
			return nil, err
		}
		var p []Plan
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("%s/plan.json: %w", m, err)
		}
		plans[m] = p

		files, err := filepath.Glob(filepath.Join(dir, "executed-*.json"))
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				return nil, err
			}
			var r []ExecuteResult
			if err := json.Unmarshal(raw, &r); err != nil {
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			reports[m] = append(reports[m], r...)
		}
	}

	var due []DuePlan
	for _, name := range names {
		for _, m := range months {
			p, ok := findPlan(plans[m], name)
			if !ok || now.Before(p.NotBefore) {
				continue
			}
			// Report file names share prefixes (tyk-identity-broker and
			// tyk-identity-broker-unstable), so match on the report's repo.
			done := false
			for _, r := range reports[m] {
				if r.Repo == name && !r.DryRun && r.Failed == 0 {
					done = true
					break
				}
			}
			if !done {
				due = append(due, DuePlan{Month: m, Repo: name})
			}
			break
		}
	}
	return due, nil
}

func findPlan(plans []Plan, repo string) (Plan, bool) {
	for _, p := range plans {
		if p.Repo == repo {
			return p, true
		}
	}
	return Plan{}, false
}
