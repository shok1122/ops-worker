package checker

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const reportJSON = `{
  "_metadata": {
    "os_update":       { "title": "OSアップデート状況" },
    "os_update.total": { "title": "対象端末数", "unit": "台" },
    "os_update.ng":    { "title": "未更新端末数", "unit": "台", "description": "OSが最新でない端末の数" }
  },
  "os_update": {
    "total": 1100,
    "ng": 34,
    "ng_hosts": [
      { "status": "Error", "count": 30, "ip_addresses": ["192.0.2.1", "192.0.2.2"] },
      { "status": "Pending", "count": 4, "ip_addresses": [] }
    ]
  },
  "vuln_host": {
    "ng_hosts": [
      { "status": "Vulnerable", "elapsed_days": 120, "count": 2 },
      { "status": "Vulnerable", "elapsed_days": null, "count": 1 }
    ]
  }
}`

const osUpdateMarkdown = "# OSアップデート状況\n" +
	"## 対象端末数\n" +
	"1100 台\n" +
	"## 未更新端末数\n" +
	"34 台\n" +
	"## ng_hosts\n" +
	"- status: Error\n" +
	"  count: 30\n" +
	"  ip_addresses: [192.0.2.1, 192.0.2.2]\n" +
	"- status: Pending\n" +
	"  count: 4\n" +
	"  ip_addresses: []"

func markdownMessage(t *testing.T, data, message string) string {
	t.Helper()
	quoted, _ := json.Marshal(message) // a JSON string is a YAML double-quoted string
	r := run(t, data, "message_format: markdown\nmessage: "+string(quoted)+"\n")
	if r.Error != "" {
		t.Fatalf("%s: %s", message, r.Error)
	}
	return r.Message
}

func TestJSONFileMarkdown_Object(t *testing.T) {
	if got := markdownMessage(t, reportJSON, "{{.os_update}}"); got != osUpdateMarkdown {
		t.Errorf("got\n%s\nwant\n%s", got, osUpdateMarkdown)
	}
}

// _metadata applies to the object that holds it, wherever that is.
func TestJSONFileMarkdown_NestedMetadata(t *testing.T) {
	data := `{"status": "ok", "detail": ` + reportJSON + `}`
	if got := markdownMessage(t, data, "{{.detail.os_update}}"); got != osUpdateMarkdown {
		t.Errorf("got\n%s", got)
	}
	if got := markdownMessage(t, data, "{{with .detail}}{{.os_update}}{{end}}"); got != osUpdateMarkdown {
		t.Errorf("with: got\n%s", got)
	}

	// an outer _metadata is used when the nearer ones have no entry
	outer := `{
	  "_metadata": {"detail.os_update": {"title": "outer"}, "detail.os_update.ng": {"title": "NG", "unit": "台"}},
	  "detail": {"_metadata": {"os_update.total": {"title": "inner"}}, "os_update": {"total": 1, "ng": 2}}
	}`
	want := "# outer\n## inner\n1\n## NG\n2 台"
	if got := markdownMessage(t, outer, "{{.detail.os_update}}"); got != want {
		t.Errorf("outer: got\n%s\nwant\n%s", got, want)
	}
}

func TestJSONFileMarkdown_Forms(t *testing.T) {
	cases := []struct{ name, tmpl, want string }{
		{"array under a key", "{{.vuln_host.ng_hosts}}",
			"# ng_hosts\n- status: Vulnerable\n  elapsed_days: 120\n  count: 2\n- status: Vulnerable\n  elapsed_days: null\n  count: 1"},
		{"array element", "{{index .os_update.ng_hosts 1}}", "status: Pending, count: 4, ip_addresses: []"},
		{"range", "{{range .os_update.ng_hosts}}- {{.}}\n{{end}}",
			"- status: Error, count: 30, ip_addresses: [192.0.2.1, 192.0.2.2]\n- status: Pending, count: 4, ip_addresses: []\n"},
		{"template function result", `{{grep "^192" (index .os_update.ng_hosts 0).ip_addresses}}`, "- 192.0.2.1\n- 192.0.2.2"},
		{"empty array", "{{(index .os_update.ng_hosts 1).ip_addresses}}", "# ip_addresses"},
		{"scalars unchanged", "{{.os_update.total}} {{.os_update.ng}} {{len .os_update.ng_hosts}} {{(index .vuln_host.ng_hosts 1).status}}", "1100 34 2 Vulnerable"},
		{"missing key unchanged", "{{.nope}}", "<no value>"},
		{"null unchanged", "{{(index .vuln_host.ng_hosts 1).elapsed_days}}", "<no value>"},
		{"printf unchanged", `{{printf "%v" .os_update.ng}}`, "34"},
		{"variable", "{{$o := .os_update}}{{$o}}", osUpdateMarkdown},
		{"mixed with text", "Report\n{{.os_update}}\nend", "Report\n" + osUpdateMarkdown + "\nend"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := markdownMessage(t, reportJSON, tc.tmpl); got != tc.want {
				t.Errorf("got\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

// {{.}}: the top-level keys are the top headings; _metadata is not shown.
func TestJSONFileMarkdown_WholeDocument(t *testing.T) {
	want := osUpdateMarkdown + "\n" +
		"# vuln_host\n## ng_hosts\n" +
		"- status: Vulnerable\n  elapsed_days: 120\n  count: 2\n" +
		"- status: Vulnerable\n  elapsed_days: null\n  count: 1"
	if got := markdownMessage(t, reportJSON, "{{.}}"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestJSONFileMarkdown_Nesting(t *testing.T) {
	data := `{
	  "_metadata": {"a.b.n": {"unit": "%"}, "a.b.z": {"unit": "台"}},
	  "a": {"b": {"n": 1.5, "s": "x", "z": null, "t": true, "obj": {"k": [1, {"x": "y"}]}}}
	}`
	want := "# a\n## b\n### n\n1.5 %\n### s\nx\n### z\nnull\n### t\ntrue\n### obj\n#### k\n- 1\n- x: y"
	if got := markdownMessage(t, data, "{{.a}}"); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}

	// values inside a list item are on one line; nested objects in { }
	data = `{"rows": [{"id": 1, "tags": ["a", "b"], "owner": {"name": "n", "ids": [1, 2]}}, {}, [3, 4]]}`
	want = "# rows\n- id: 1\n  tags: [a, b]\n  owner: {name: n, ids: [1, 2]}\n- {}\n- [3, 4]"
	if got := markdownMessage(t, data, "{{.rows}}"); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}

	// below level 6, Markdown has no headings
	data = `{"l1": {"l2": {"l3": {"l4": {"l5": {"l6": {"l7": {"v": 1}, "u": 2}}}}}}}`
	want = "# l1\n## l2\n### l3\n#### l4\n##### l5\n###### l6\nl7: {v: 1}\nu: 2"
	if got := markdownMessage(t, data, "{{.l1}}"); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func TestJSONFileMarkdown_Rules(t *testing.T) {
	opts := `
message_format: markdown
labels:
  host: '{{.os_update}}'
ok-rules:
  - when: {key: os_update.ng, equals: 0}
    message: '{{.os_update}}'
warn-rules:
  - when: {key: vuln_host.ng_hosts, exists: true}
    message: 'vuln: {{index .vuln_host.ng_hosts 0}}'
`
	r := run(t, reportJSON, opts)
	want := osUpdateMarkdown + "\nvuln: status: Vulnerable, elapsed_days: 120, count: 2"
	if r.Status != "error" || r.Message != want {
		t.Errorf("got %q /\n%s", r.Status, r.Message)
	}
	// labels are not Markdown
	if !strings.HasPrefix(r.Labels["host"], "map[") {
		t.Errorf("label = %q", r.Labels["host"])
	}
}

// Without message_format: markdown, objects print as before.
func TestJSONFileMarkdown_TextFormat(t *testing.T) {
	for _, format := range []string{"", "message_format: text\n"} {
		r := run(t, `{"o": {"b": 1, "a": [1, 2]}}`, format+"message: '{{.o}}'")
		if r.Message != "map[a:[1 2] b:1]" {
			t.Errorf("%q: message = %q", format, r.Message)
		}
	}
}

// The document must decode to exactly what json.Unmarshal gives, since rules
// and metrics read it too.
func TestJSONFileMarkdown_DecodeMatchesUnmarshal(t *testing.T) {
	raw := []byte(`{"a": 1, "b": [1.5, -2e3, "sé\n", true, false, null, [], {}, [[]]],
	  "c": {"d": {"e": "x"}}, "dup": 1, "dup": {"z": 2}, "": "empty key", "big": 12345678901234567890}`)
	var want interface{}
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	doc, err := decodeJSONDoc(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(doc.root, want) {
		t.Errorf("got  %#v\nwant %#v", doc.root, want)
	}
	if keys := doc.keys(doc.root.(map[string]interface{})); strings.Join(keys, ",") != "a,b,c,dup,,big" {
		t.Errorf("keys = %q", keys)
	}
	for _, v := range []string{`[]`, `"s"`, `1`, `null`} {
		var want interface{}
		json.Unmarshal([]byte(v), &want)
		if doc, err := decodeJSONDoc([]byte(v)); err != nil || !reflect.DeepEqual(doc.root, want) {
			t.Errorf("%s: got %#v, %v", v, doc.root, err)
		}
	}
}

func TestJSONFileMarkdown_Concurrent(t *testing.T) {
	chk, err := NewJSONFileChecker("t", options(t, writeFile(t, reportJSON), "message_format: markdown\nmessage: '{{.os_update}}'"))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan string)
	for i := 0; i < 8; i++ {
		go func() { done <- chk.Check(context.Background()).Message }()
	}
	for i := 0; i < 8; i++ {
		if got := <-done; got != osUpdateMarkdown {
			t.Errorf("got %q", got)
		}
	}
}
