package checker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const backupJSON = `{
  "title": "Nightly Backup",
  "start": "2026-11-28 02:00:05",
  "finish": "2026-11-28 02:14:51",
  "success": true,
  "log": [
    "Scan: Num of scanned files (48210), Num of changed files (1537)",
    "Cleanup: Num of expired snapshots (3), Num of removed files (0)",
    "Transfer: Num of transferred files (1530)",
    "Transfer: Skipped (permission denied): /srv/share/hr/payroll.xlsx",
    "Transfer: Skipped (file locked): /srv/db/app.sqlite, /srv/db/app.sqlite-wal",
    "Store: Catalog (Update: 1, Insert: 36)",
    "Store: Index (Update: 136, Insert: 0)"
  ]
}`

const backupOptions = `
message: "{{.title}} completed ({{.start}} - {{.finish}})"
labels:
  title: "{{.title}}"
metrics:
  - name: changed_files
    key: log
    regex: 'Num of changed files \((\d+)\)'
    unit: count
ok-rules:
  - when:
      key: success
      equals: true
    message: "{{.title}} failed: {{last .log}}"
warn-rules:
  - when:
      key: log
      matches: 'Skipped'
    message: '{{.title}}: {{grep "Skipped" .log | join " / " | replace "Transfer: " ""}}'
`

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "data.json")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// options builds the options map the same way config.LoadChecks does.
func options(t *testing.T, path, y string) map[string]interface{} {
	t.Helper()
	m := map[string]interface{}{}
	if err := yaml.Unmarshal([]byte(y), &m); err != nil {
		t.Fatal(err)
	}
	m["path"] = path
	return m
}

func run(t *testing.T, json, opts string) CheckResult {
	t.Helper()
	chk, err := NewJSONFileChecker("test", options(t, writeFile(t, json), opts))
	if err != nil {
		t.Fatalf("NewJSONFileChecker: %v", err)
	}
	return chk.Check(context.Background())
}

func TestJSONFile_WarnOnSkipped(t *testing.T) {
	r := run(t, backupJSON, backupOptions)

	if r.Status != "warn" {
		t.Fatalf("status = %q, want warn (message: %s)", r.Status, r.Message)
	}
	want := "Nightly Backup: Skipped (permission denied): /srv/share/hr/payroll.xlsx / Skipped (file locked): /srv/db/app.sqlite, /srv/db/app.sqlite-wal"
	if r.Message != want {
		t.Errorf("message =\n  %q\nwant\n  %q", r.Message, want)
	}
	if len(r.Metrics) != 1 || r.Metrics[0].Name != "changed_files" || r.Metrics[0].Value != 1537 || r.Metrics[0].Unit != "count" {
		t.Errorf("metrics = %+v", r.Metrics)
	}
	if r.Labels["title"] != "Nightly Backup" || r.Labels["path"] == "" {
		t.Errorf("labels = %+v", r.Labels)
	}
	if r.Error != "" {
		t.Errorf("error = %q, want empty", r.Error)
	}
}

// group is passed through to the result, and omitted from the JSON sent to
// the server when it is not set.
func TestJSONFile_MetricGroup(t *testing.T) {
	opts := `
metrics:
  - {name: scanned_files, key: log, regex: 'Num of scanned files \((\d+)\)', unit: count, group: files}
  - {name: success, key: success, unit: bool}
  - {name: changed_files, key: log, regex: 'Num of changed files \((\d+)\)', unit: count, group: files}
`
	r := run(t, backupJSON, opts)

	want := []Metric{
		{Name: "scanned_files", Value: 48210, Unit: "count", Group: "files"},
		{Name: "success", Value: 1, Unit: "bool"},
		{Name: "changed_files", Value: 1537, Unit: "count", Group: "files"},
	}
	if len(r.Metrics) != len(want) {
		t.Fatalf("metrics = %+v", r.Metrics)
	}
	for i := range want {
		if r.Metrics[i] != want[i] {
			t.Errorf("metrics[%d] = %+v, want %+v", i, r.Metrics[i], want[i])
		}
	}

	b, err := json.Marshal(r.Metrics)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON := `[{"name":"scanned_files","value":48210,"unit":"count","group":"files"},` +
		`{"name":"success","value":1,"unit":"bool"},` +
		`{"name":"changed_files","value":1537,"unit":"count","group":"files"}]`
	if string(b) != wantJSON {
		t.Errorf("json =\n  %s\nwant\n  %s", b, wantJSON)
	}
}

func TestJSONFile_ErrorWhenNotSuccess(t *testing.T) {
	r := run(t, strings.Replace(backupJSON, `"success": true`, `"success": false`, 1), backupOptions)
	if r.Status != "error" {
		t.Fatalf("status = %q, want error", r.Status)
	}
	want := "Nightly Backup failed: Store: Index (Update: 136, Insert: 0)\n" +
		"Nightly Backup: Skipped (permission denied): /srv/share/hr/payroll.xlsx / Skipped (file locked): /srv/db/app.sqlite, /srv/db/app.sqlite-wal"
	if r.Message != want {
		t.Errorf("message = %q", r.Message)
	}
}

func TestJSONFile_ErrorWhenSuccessMissing(t *testing.T) {
	r := run(t, strings.Replace(backupJSON, `"success": true,`, ``, 1), backupOptions)
	if r.Status != "error" {
		t.Fatalf("status = %q, want error", r.Status)
	}
}

func TestJSONFile_OkUsesDefaultMessage(t *testing.T) {
	clean := `{"title": "Nightly Backup", "start": "s", "finish": "f", "success": true, "log": ["Scan: Num of changed files (10)"]}`
	r := run(t, clean, backupOptions)
	if r.Status != "ok" {
		t.Fatalf("status = %q, want ok", r.Status)
	}
	if r.Message != "Nightly Backup completed (s - f)" {
		t.Errorf("message = %q", r.Message)
	}
}

func TestJSONFile_Operators(t *testing.T) {
	data := `{
	  "n": 5, "s": "hello world", "b": false, "z": null,
	  "arr": ["alpha", "beta", 3],
	  "obj": {"inner": {"v": 1.5}, "k": "x"},
	  "log": ["Removed (0)", "Removed (12)"]
	}`
	metrics := `
metrics:
  - {name: removed, key: log.-1, regex: 'Removed \((\d+)\)'}
  - {name: arr_len, key: arr}
`
	cases := []struct {
		name string
		when string
		want bool
	}{
		{"equals number", "{key: n, equals: 5}", true},
		{"equals number mismatch", "{key: n, equals: 6}", false},
		{"equals string", "{key: s, equals: hello world}", true},
		{"equals bool", "{key: b, equals: false}", true},
		{"equals null", "{key: z, equals: null}", true},
		{"equals on missing key", "{key: nope, equals: false}", false},
		{"not_equals on missing key", "{key: nope, not_equals: true}", true},
		{"exists", "{key: obj.inner.v, exists: true}", true},
		{"exists false", "{key: obj.nope, exists: false}", true},
		{"nested path", "{key: obj.inner.v, gt: 1}", true},
		{"array index", "{key: arr.1, equals: beta}", true},
		{"negative index", "{key: arr.-1, equals: 3}", true},
		{"contains in array", "{key: arr, contains: beta}", true},
		{"contains number in array", "{key: arr, contains: 3}", true},
		{"contains missing in array", "{key: arr, contains: gamma}", false},
		{"contains substring", "{key: s, contains: lo wo}", true},
		{"contains object key", "{key: obj, contains: k}", true},
		{"matches string", "{key: s, matches: '^hello'}", true},
		{"matches array element", "{key: arr, matches: '^be'}", true},
		{"matches no element", "{key: arr, matches: '^zz'}", false},
		{"matches missing key", "{key: nope, matches: '.*'}", false},
		{"range", "{key: n, gte: 5, lt: 10}", true},
		{"range out", "{key: n, gt: 5}", false},
		{"metric from log", "{metric: removed, gt: 0}", true},
		{"metric array length", "{metric: arr_len, equals: 3}", true},
		{"metric missing", "{metric: nope, exists: false}", true},
		{"all", "{all: [{key: n, equals: 5}, {key: b, equals: false}]}", true},
		{"all fails", "{all: [{key: n, equals: 5}, {key: b, equals: true}]}", false},
		{"any", "{any: [{key: n, equals: 0}, {key: b, equals: false}]}", true},
		{"not", "{not: {key: n, equals: 5}}", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := metrics + "warn-rules:\n  - when: " + tc.when + "\n"
			r := run(t, data, opts)
			got := r.Status == "warn"
			if r.Status != "warn" && r.Status != "ok" {
				t.Fatalf("unexpected status %q: %s", r.Status, r.Message)
			}
			if got != tc.want {
				t.Errorf("matched = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestJSONFile_RuleLists(t *testing.T) {
	opts := `
ok-rules:
  - {when: {key: ok1, equals: true}, message: "ok1 failed"}
  - {when: {key: ok2, equals: true}}
warn-rules:
  - {when: {key: w1, exists: true}, message: w1}
  - {when: {key: w2, exists: true}, message: w2}
error-rules:
  - {when: {key: e1, exists: true}, message: e1}
  - {when: {key: e2, exists: true}, message: e2}
`
	cases := []struct {
		data, status, message string
	}{
		// all ok-rules met, nothing else -> ok
		{`{"ok1": true, "ok2": true}`, "ok", ""},
		// any warn-rule -> warn, every matched warn message
		{`{"ok1": true, "ok2": true, "w2": 1}`, "warn", "w2"},
		{`{"ok1": true, "ok2": true, "w1": 1, "w2": 1}`, "warn", "w1\nw2"},
		// any error-rule -> error (beats warn); error messages first
		{`{"ok1": true, "ok2": true, "w1": 1, "e2": 1}`, "error", "e2\nw1"},
		// a failed ok-rule -> error, reported with its message
		{`{"ok1": false, "ok2": true}`, "error", "ok1 failed"},
		// a failed ok-rule without message -> description with the actual value
		{`{"ok1": true, "ok2": "yes"}`, "error", `ok-rules[1] not met: ok2 == true (actual: "yes")`},
		// every failure: ok-rules, then error-rules, then warn-rules
		{`{"w1": 1, "e1": 1}`, "error", "ok1 failed\nok-rules[1] not met: ok2 == true (actual: missing)\ne1\nw1"},
	}
	for _, tc := range cases {
		r := run(t, tc.data, opts)
		if r.Status != tc.status || r.Message != tc.message {
			t.Errorf("%s: got %q / %q, want %q / %q", tc.data, r.Status, r.Message, tc.status, tc.message)
		}
	}
}

func TestJSONFile_NoRules(t *testing.T) {
	if r := run(t, `{"a": 1}`, `message: "a={{.a}}"`); r.Status != "ok" || r.Message != "a=1" {
		t.Errorf("got %q / %q", r.Status, r.Message)
	}
}

func TestJSONFile_OkRuleDescriptions(t *testing.T) {
	data := `{"s": "x", "n": 5, "b": false, "arr": ["a", "b"]}`
	metrics := "metrics: [{name: m, key: n}]\n"
	cases := []struct{ when, want string }{
		{`{key: b, equals: true}`, `b == true (actual: false)`},
		{`{key: s, not_equals: x}`, `s != "x" (actual: "x")`},
		{`{key: nope, exists: true}`, `nope exists (actual: missing)`},
		{`{key: s, exists: false}`, `s does not exist (actual: "x")`},
		{`{key: arr, contains: c}`, `arr contains "c"`},
		{`{key: arr, matches: '^z'}`, `arr matches /^z/`},
		{`{key: n, gt: 5, lte: 10}`, `n > 5 and <= 10 (actual: 5)`},
		{`{metric: m, gte: 10}`, `metric:m >= 10 (actual: 5)`},
		{`{not: {key: arr, matches: a}}`, `not(arr matches /a/)`},
		{`{all: [{key: n, equals: 5}, {key: b, equals: true}]}`, `all(n == 5 (actual: 5), b == true (actual: false))`},
		{`{any: [{key: n, lt: 0}, {key: s, equals: y}]}`, `any(n < 0 (actual: 5), s == "y" (actual: "x"))`},
	}
	for _, tc := range cases {
		r := run(t, data, metrics+"ok-rules:\n  - when: "+tc.when+"\n")
		want := "ok-rules[0] not met: " + tc.want
		if r.Status != "error" || r.Message != want {
			t.Errorf("%s:\n got  %q / %q\n want error / %q", tc.when, r.Status, r.Message, want)
		}
	}
}

func TestJSONFile_MessageFallbackAndSeparator(t *testing.T) {
	opts := `
message: "default {{.a}}"
message_separator: " | "
warn-rules:
  - {when: {key: a, gt: 0}}
  - {when: {key: a, gt: 1}, message: "a > 1"}
error-rules:
  - {when: {key: a, gt: 2}, message: "a > 2"}
`
	cases := []struct {
		data, status, message string
	}{
		{`{"a": 0}`, "ok", "default 0"},
		{`{"a": 1}`, "warn", "default 1"}, // matched rule has no message -> default message
		{`{"a": 2}`, "warn", "a > 1"},
		{`{"a": 3}`, "error", "a > 2 | a > 1"},
	}
	for _, tc := range cases {
		r := run(t, tc.data, opts)
		if r.Status != tc.status || r.Message != tc.message {
			t.Errorf("%s: got %q / %q, want %q / %q", tc.data, r.Status, r.Message, tc.status, tc.message)
		}
	}
}

// Several "Skipped" lines plus a failure: the status is error and every
// skipped line is reported alongside the failure message.
func TestJSONFile_MultipleSkipped(t *testing.T) {
	data := `{
	  "title": "Nightly Backup",
	  "success": false,
	  "log": [
	    "Transfer: Skipped (permission denied): /srv/share/hr/payroll.xlsx",
	    "Transfer: Skipped (file locked): /srv/db/app.sqlite",
	    "Transfer: Skipped (path too long): /srv/share/projects/report.docx",
	    "Store: Error: destination disk is full"
	  ]
	}`
	opts := `
ok-rules:
  - when: {key: success, equals: true}
    message: "{{.title}} failed: {{last .log}}"
warn-rules:
  - when: {key: log, matches: 'Skipped'}
    message: |-
      {{len (grep "Skipped" .log)}} skipped:
      {{grep "Skipped" .log | join "\n" | replace "(?m)^Transfer: " "  "}}
`
	r := run(t, data, opts)
	want := "Nightly Backup failed: Store: Error: destination disk is full\n" +
		"3 skipped:\n" +
		"  Skipped (permission denied): /srv/share/hr/payroll.xlsx\n" +
		"  Skipped (file locked): /srv/db/app.sqlite\n" +
		"  Skipped (path too long): /srv/share/projects/report.docx"
	if r.Status != "error" || r.Message != want {
		t.Errorf("got %q /\n%s\nwant error /\n%s", r.Status, r.Message, want)
	}
}

func TestJSONFile_TemplateFuncs(t *testing.T) {
	opts := `message: '{{len .log}}|{{first .log}}|{{capture "\\((\\d+)\\)" .log}}|{{grep "zzz" .log | join ","}}|{{first (grep "zzz" .log)}}'`
	r := run(t, `{"log": ["a (1)", "b (2)"]}`, opts)
	if r.Message != "2|a (1)|1||" {
		t.Errorf("message = %q", r.Message)
	}
}

func TestJSONFile_FileErrors(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		chk, err := NewJSONFileChecker("t", map[string]interface{}{"path": "/nonexistent/x.json"})
		if err != nil {
			t.Fatal(err)
		}
		r := chk.Check(context.Background())
		if r.Status != "error" || r.Error == "" || r.Labels["path"] != "/nonexistent/x.json" {
			t.Errorf("got %+v", r)
		}
	})
	t.Run("invalid json", func(t *testing.T) {
		r := run(t, `{not json`, ``)
		if r.Status != "error" || !strings.Contains(r.Message, "JSON") {
			t.Errorf("got %q / %q", r.Status, r.Message)
		}
	})
	t.Run("stale", func(t *testing.T) {
		p := writeFile(t, `{}`)
		old := time.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		chk, err := NewJSONFileChecker("t", options(t, p, "max_age: 3600"))
		if err != nil {
			t.Fatal(err)
		}
		r := chk.Check(context.Background())
		if r.Status != "error" || !strings.Contains(r.Message, "stale") {
			t.Errorf("got %q / %q", r.Status, r.Message)
		}
	})
	t.Run("fresh", func(t *testing.T) {
		r := run(t, `{}`, "max_age: 3600")
		if r.Status != "ok" {
			t.Errorf("got %q / %q", r.Status, r.Message)
		}
	})
}

func TestJSONFile_ConfigErrors(t *testing.T) {
	cases := map[string]string{
		"unknown option":      "mesage: x",
		"unknown operator":    "warn-rules: [{when: {key: a, matchs: x}}]",
		"old rules key":       "rules: [{status: warn, when: {key: a, exists: true}}]",
		"status in rule":      "warn-rules: [{status: warn, when: {key: a, exists: true}}]",
		"bad regex":           "error-rules: [{when: {key: a, matches: '('}}]",
		"no operator":         "ok-rules: [{when: {key: a}}]",
		"key and metric":      "warn-rules: [{when: {key: a, metric: m, exists: true}}]",
		"empty condition":     "warn-rules: [{when: {}}]",
		"bad template":        "message: '{{.a'",
		"metric without key":  "metrics: [{name: m}]",
		"metric bad regex":    "metrics: [{name: m, key: a, regex: '('}]",
		"nested bad operator": "ok-rules: [{when: {all: [{key: a, foo: 1}]}}]",
		"rule without when":   "warn-rules: [{message: x}]",
		"bad rule template":   "ok-rules: [{when: {key: a, exists: true}, message: '{{.a'}]",
		"expand with name":    "metrics: [{name: m, key: a, expand: true}]",
		"expand with regex":   "metrics: [{key: a, regex: x, expand: true}]",
		"expand without key":  "metrics: [{expand: true}]",
		"prefix needs expand": "metrics: [{name: m, key: a, name_prefix: x}]",
	}
	for name, y := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := NewJSONFileChecker("t", options(t, "/x.json", y)); err == nil {
				t.Errorf("expected error for %s", y)
			}
		})
	}

	if _, err := NewJSONFileChecker("t", map[string]interface{}{}); err == nil {
		t.Error("expected error when path is missing")
	}
}

// Options must survive the internal re-encoding unchanged, including strings
// that yaml.v3 cannot round-trip in block style (leading newline).
func TestJSONFile_OptionStringsRoundTrip(t *testing.T) {
	for _, s := range []string{"\n", "\nb", "a\n", "x\n\n", " / ", "  ", "\t", `it's "q"`, `\d+ \(`, "成功", "#c", ": x", "- y", "*z", "&w", "true", "123", "null", "~"} {
		opts, err := decodeJSONFileOptions(map[string]interface{}{"path": "/x", "message_separator": s, "message": s})
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		if opts.MessageSeparator == nil || *opts.MessageSeparator != s || opts.Message != s {
			t.Errorf("%q: got separator %v / message %q", s, opts.MessageSeparator, opts.Message)
		}
	}
}

func TestJSONFile_NewlineSeparator(t *testing.T) {
	opts := `
message_separator: "\n"
warn-rules:
  - {when: {key: a, exists: true}, message: one}
  - {when: {key: a, exists: true}, message: two}
`
	if r := run(t, `{"a": 1}`, opts); r.Message != "one\ntwo" {
		t.Errorf("message = %q", r.Message)
	}
}
