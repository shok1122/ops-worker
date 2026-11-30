package checker

import (
	"strings"
	"testing"
)

func checkMetrics(t *testing.T, got, want []Metric) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("metrics =\n  %+v\nwant\n  %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("metrics[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Names, units and the group come from _metadata; the array is skipped.
func TestJSONFile_MetricExpand(t *testing.T) {
	r := run(t, reportJSON, "metrics: [{key: os_update, expand: true}]")
	if r.Status != "ok" {
		t.Fatalf("status = %q: %s", r.Status, r.Message)
	}
	checkMetrics(t, r.Metrics, []Metric{
		{Name: "対象端末数", Value: 1100, Unit: "台", Group: "OSアップデート状況"},
		{Name: "未更新端末数", Value: 34, Unit: "台", Group: "OSアップデート状況"},
	})

	// _metadata next to the object, under another key
	r = run(t, `{"detail": `+reportJSON+`}`, "metrics: [{key: detail.os_update, expand: true}]")
	if len(r.Metrics) != 2 || r.Metrics[1].Name != "未更新端末数" || r.Metrics[1].Group != "OSアップデート状況" {
		t.Errorf("nested metadata: %+v", r.Metrics)
	}
}

func TestJSONFile_MetricExpandFallbacks(t *testing.T) {
	data := `{
	  "_metadata": {"o.b": {"title": "B"}},
	  "o": {"z": 1, "b": 2.5, "ok": true, "ng": false, "n": null, "s": "3", "arr": [1], "obj": {"x": 1}}
	}`
	// key order kept; no title -> key; no unit -> the entry's unit; no group title -> the key
	r := run(t, data, "metrics: [{key: o, expand: true, unit: count}]")
	checkMetrics(t, r.Metrics, []Metric{
		{Name: "z", Value: 1, Unit: "count", Group: "o"},
		{Name: "B", Value: 2.5, Unit: "count", Group: "o"},
		{Name: "ok", Value: 1, Unit: "count", Group: "o"},
		{Name: "ng", Value: 0, Unit: "count", Group: "o"},
	})

	// group and name_prefix on the entry
	r = run(t, data, "metrics: [{key: o, expand: true, group: G, name_prefix: 'p.'}]")
	if len(r.Metrics) != 4 || r.Metrics[0] != (Metric{Name: "p.z", Value: 1, Group: "G"}) {
		t.Errorf("group / prefix: %+v", r.Metrics)
	}

	// not an object (or missing): no metrics, like a metric that cannot be extracted
	for _, key := range []string{"o.z", "o.arr", "nope"} {
		r = run(t, data, "metrics: [{key: "+key+", expand: true}]")
		if r.Status != "ok" || len(r.Metrics) != 0 {
			t.Errorf("%s: %q %+v", key, r.Status, r.Metrics)
		}
	}
}

// Expanded metrics mix with the others in order and work in conditions.
func TestJSONFile_MetricExpandWithRules(t *testing.T) {
	opts := `
metrics:
  - {name: hosts, key: os_update.ng_hosts}
  - {key: os_update, expand: true}
warn-rules:
  - when: {metric: 未更新端末数, gt: 0}
    message: 'NG {{.os_update.ng}}'
`
	r := run(t, reportJSON, opts)
	if r.Status != "warn" || r.Message != "NG 34" {
		t.Errorf("got %q / %q", r.Status, r.Message)
	}
	if len(r.Metrics) != 3 || r.Metrics[0].Name != "hosts" || r.Metrics[2].Name != "未更新端末数" {
		t.Errorf("metrics = %+v", r.Metrics)
	}
}

// OpsBoard identifies a metric by check and metric name, so a name used
// twice is an error.
func TestJSONFile_MetricDuplicateNames(t *testing.T) {
	data := `{
	  "_metadata": {"a.total": {"title": "合計"}, "b.total": {"title": "合計"}},
	  "a": {"total": 1}, "b": {"total": 2}
	}`
	r := run(t, data, "metrics: [{key: a, expand: true}, {key: b, expand: true}]")
	if r.Status != "error" || !strings.Contains(r.Message, `duplicate metric name "合計" (a.total and b.total)`) {
		t.Errorf("got %q / %q", r.Status, r.Message)
	}

	r = run(t, data, "metrics: [{key: a, expand: true}, {key: b, expand: true, name_prefix: 'B '}]")
	if r.Status != "ok" || len(r.Metrics) != 2 || r.Metrics[1].Name != "B 合計" {
		t.Errorf("with prefix: %q %+v", r.Status, r.Metrics)
	}

	r = run(t, data, "metrics: [{name: x, key: a.total}, {name: x, key: b.total}]")
	if r.Status != "error" || !strings.Contains(r.Message, `duplicate metric name "x" (metrics[0] and metrics[1])`) {
		t.Errorf("explicit: got %q / %q", r.Status, r.Message)
	}
}
