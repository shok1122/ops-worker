package checker

import (
	"context"
	"testing"

	"ops-worker/config"
)

// The examples in examples/jsonfile (referenced from docs/jsonfile.md) must
// keep loading and producing the documented statuses.
func TestJSONFile_Examples(t *testing.T) {
	t.Chdir("..") // paths in the example are relative to the repository root

	cfg, err := config.LoadChecks("examples/jsonfile/checks.yaml")
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"nightly-backup":        "warn",
		"nightly-backup-failed": "error",
		"demo-conditions":       "warn",
		"demo-ok-rules":         "error",
		"demo-metrics":          "ok",
		"demo-metric-groups":    "ok",
		"demo-metric-expand":    "warn",
		"demo-details":          "ok",
		"demo-templates":        "ok",
	}
	if len(cfg.Checks) != len(want) {
		t.Errorf("got %d example checks, want %d (update this test)", len(cfg.Checks), len(want))
	}

	for _, c := range cfg.Checks {
		t.Run(c.Name, func(t *testing.T) {
			chk, err := NewJSONFileChecker(c.Name, c.Options)
			if err != nil {
				t.Fatal(err)
			}
			r := chk.Check(context.Background())
			if r.Error != "" {
				t.Fatalf("check failed: %s", r.Error)
			}
			if r.Status != want[c.Name] {
				t.Errorf("status = %q, want %q (message: %s)", r.Status, want[c.Name], r.Message)
			}
		})
	}
}
