package pkgs

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The scheduled delete must stay a thin caller of Retention delete: it
// runs the same gated workflow a person would, one repo at a time, and
// only for the plans 'gromit pkgs due' reads from the ledger.
func TestRetentionAutoCallsTheGatedDelete(t *testing.T) {
	raw, err := os.ReadFile("../.github/workflows/retention-auto.yml")
	require.NoError(t, err)

	var wf struct {
		Jobs map[string]struct {
			Uses    string            `yaml:"uses"`
			If      string            `yaml:"if"`
			Secrets map[string]string `yaml:"secrets"`
			With    map[string]any    `yaml:"with"`
			Steps   []struct {
				Run  string         `yaml:"run"`
				Uses string         `yaml:"uses"`
				With map[string]any `yaml:"with"`
			} `yaml:"steps"`
			Strategy struct {
				MaxParallel int            `yaml:"max-parallel"`
				FailFast    bool           `yaml:"fail-fast"`
				Matrix      map[string]any `yaml:"matrix"`
			} `yaml:"strategy"`
		} `yaml:"jobs"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &wf))

	del, ok := wf.Jobs["delete"]
	require.True(t, ok, "delete job missing")
	assert.Equal(t, "./.github/workflows/retention-delete.yml", del.Uses)
	assert.Equal(t, 1, del.Strategy.MaxParallel, "repos must be deleted one at a time")
	assert.Equal(t, "${{ fromJSON(needs.due.outputs.plans) }}", del.Strategy.Matrix["plan"], "only plans listed by 'pkgs due' may run")
	assert.Equal(t, "${{ matrix.plan.month }}", del.With["month"])
	assert.Equal(t, "${{ matrix.plan.repo }}", del.With["repo"])
	assert.Equal(t, "${{ matrix.plan.delete }}", del.With["delete"], "whether to delete must come from 'pkgs due', which requires a preview first")
	assert.Equal(t, "needs.due.outputs.count != '0'", del.If)
	assert.ElementsMatch(t, []string{"PROBE_APP_ID", "PROBE_APP_PRIVATE_KEY", "ARCHIVE_ROLE_ARN", "PACKAGECLOUD_TOKEN"}, keys(del.Secrets), "pass only the secrets the delete needs")

	due, ok := wf.Jobs["due"]
	require.True(t, ok, "due job missing")
	found := false
	for _, s := range due.Steps {
		if strings.Contains(s.Run, "go run . pkgs due --plans plans-repo/plans") {
			found = true
		}
	}
	assert.True(t, found, "the due list must come from the plans repo checkout")

	fullHistory := false
	for _, s := range due.Steps {
		if s.With["repository"] == "TykTechnologies/artifact-retention-plans" && s.With["fetch-depth"] == 0 {
			fullHistory = true
		}
	}
	assert.True(t, fullHistory, "the plans repo needs its history: plan commit dates gate the deletion")
}

func keys(m map[string]string) []string {
	var k []string
	for key := range m {
		k = append(k, key)
	}
	return k
}

func TestRetentionDeleteIsCallable(t *testing.T) {
	raw, err := os.ReadFile("../.github/workflows/retention-delete.yml")
	require.NoError(t, err)

	var wf struct {
		On struct {
			WorkflowCall struct {
				Inputs map[string]struct {
					Type     string `yaml:"type"`
					Required bool   `yaml:"required"`
					Default  any    `yaml:"default"`
				} `yaml:"inputs"`
			} `yaml:"workflow_call"`
		} `yaml:"on"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &wf))

	in := wf.On.WorkflowCall.Inputs
	require.Contains(t, in, "month")
	require.Contains(t, in, "repo")
	require.Contains(t, in, "delete")
	assert.True(t, in["month"].Required)
	assert.True(t, in["repo"].Required)
	assert.Equal(t, false, in["delete"].Default, "a call without delete must be a dry run")
}
