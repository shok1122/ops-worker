package checker

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const detailsJSON = `{
  "_metadata": {
    "os_update":                { "title": "OSアップデート状況" },
    "os_update.ng_hosts":       { "title": "未更新端末" },
    "os_update.ng_hosts.count": { "title": "台数", "unit": "台" }
  },
  "os_update": {
    "total": 1100,
    "ng_hosts": [
      { "status": "Error", "count": 30, "ip_addresses": ["192.0.2.1", "192.0.2.2"] },
      { "status": "Pending", "count": 4, "elapsed": null, "ip_addresses": [] }
    ],
    "ips": ["192.0.2.9", 5],
    "empty": []
  },
  "summary": { "result": "OK", "hosts": { "a": 1 }, "list": [{ "x": [1, null] }, [2, 3], "s"] }
}`

func checkDetails(t *testing.T, got, want []Detail) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.MarshalIndent(got, "", "  ")
		w, _ := json.MarshalIndent(want, "", "  ")
		t.Errorf("details =\n%s\nwant\n%s", g, w)
	}
}

// An array of objects: one table per element, under the heading of the
// object around it; items and units from _metadata (without the index).
func TestJSONFileDetails_ArrayOfObjects(t *testing.T) {
	r := run(t, detailsJSON, "details: [{key: os_update.ng_hosts}]")
	checkDetails(t, r.Details, []Detail{
		{Title: "未更新端末 1", Group: "OSアップデート状況", Rows: []DetailRow{
			{Item: "status", Info: "Error"},
			{Item: "台数", Info: "30 台"},
			{Item: "ip_addresses", Info: "192.0.2.1, 192.0.2.2"},
		}},
		{Title: "未更新端末 2", Group: "OSアップデート状況", Rows: []DetailRow{
			{Item: "status", Info: "Pending"},
			{Item: "台数", Info: "4 台"},
			{Item: "elapsed", Info: "null"},
			{Item: "ip_addresses", Info: ""},
		}},
	})
}

func TestJSONFileDetails_Forms(t *testing.T) {
	cases := []struct {
		name, opts string
		want       []Detail
	}{
		{"object", "details: [{key: summary}]", []Detail{
			{Title: "summary", Rows: []DetailRow{{Item: "result", Info: "OK"}, {Item: "hosts", Info: "a: 1"}, {Item: "list", Info: "{x: [1, null]}, [2, 3], s"}}},
		}},
		{"other array: numbered rows", "details: [{key: os_update.ips}]", []Detail{
			{Title: "ips", Group: "OSアップデート状況", Rows: []DetailRow{{Item: "1", Info: "192.0.2.9"}, {Item: "2", Info: "5"}}},
		}},
		{"inside an element: the group skips the element", "details: [{key: os_update.ng_hosts.0.ip_addresses}]", []Detail{
			{Title: "ip_addresses", Group: "OSアップデート状況", Rows: []DetailRow{{Item: "1", Info: "192.0.2.1"}, {Item: "2", Info: "192.0.2.2"}}},
		}},
		{"group on the entry", "details: [{key: summary, group: 概要}]", []Detail{
			{Title: "summary", Group: "概要", Rows: []DetailRow{{Item: "result", Info: "OK"}, {Item: "hosts", Info: "a: 1"}, {Item: "list", Info: "{x: [1, null]}, [2, 3], s"}}},
		}},
		{"nothing to show", "details: [{key: os_update.empty}, {key: os_update.total}, {key: nope}]", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := run(t, detailsJSON, tc.opts)
			if r.Status != "ok" {
				t.Fatalf("status = %q: %s", r.Status, r.Message)
			}
			checkDetails(t, r.Details, tc.want)
		})
	}
}

// details is left out of the JSON sent to the server when there are none.
func TestJSONFileDetails_OmittedWhenEmpty(t *testing.T) {
	r := run(t, detailsJSON, "details: [{key: os_update.empty}]")
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), `"details"`) {
		t.Errorf("json = %s", b)
	}
	r = run(t, detailsJSON, "details: [{key: summary}]")
	b, _ = json.Marshal(r)
	if !strings.Contains(string(b), `"details":[{"title":"summary","rows":[{"item":"result","info":"OK"}`) {
		t.Errorf("json = %s", b)
	}
}

func TestJSONFileDetails_ConfigErrors(t *testing.T) {
	for _, y := range []string{"details: [{group: x}]", "details: [{key: a, title: x}]"} {
		if _, err := NewJSONFileChecker("t", options(t, "/x.json", y)); err == nil {
			t.Errorf("expected error for %s", y)
		}
	}
	_, err := NewJSONFileChecker("t", options(t, "/x.json", "details: [{key: a, title: x}]"))
	if err == nil || !strings.Contains(err.Error(), `unknown key "title" in details[]`) {
		t.Errorf("err = %v", err)
	}
}

func TestExternal_Details(t *testing.T) {
	out := `{"status": "ok", "details": [{"title": "t", "group": "g", "rows": [{"item": "a", "info": "b"}]}]}`
	chk := NewExternalChecker("e", map[string]interface{}{"command": "echo", "args": []interface{}{out}})
	r := chk.Check(context.Background())
	checkDetails(t, r.Details, []Detail{{Title: "t", Group: "g", Rows: []DetailRow{{Item: "a", Info: "b"}}}})
}
