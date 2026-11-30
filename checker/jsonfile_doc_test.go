package checker

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Report-style data with _metadata, shared by the expand / details tests.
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

// The document must decode to exactly what json.Unmarshal gives, since rules
// and metrics read it too.
func TestJSONDoc_DecodeMatchesUnmarshal(t *testing.T) {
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

// _metadata applies to the values under the object that holds it, wherever
// that is; an outer one is used when the nearer ones have no entry.
func TestJSONDoc_MetadataLookup(t *testing.T) {
	data := `{
	  "_metadata": {"detail.os_update": {"title": "outer"}, "detail.os_update.ng": {"title": "NG", "unit": "台"}},
	  "detail": {"_metadata": {"os_update.total": {"title": "inner"}}, "os_update": {"total": 1, "ng": 2, "other": 3}}
	}`
	r := run(t, data, "metrics: [{key: detail.os_update, expand: true}]")
	checkMetrics(t, r.Metrics, []Metric{
		{Name: "inner", Value: 1, Group: "outer"},
		{Name: "NG", Value: 2, Unit: "台", Group: "outer"},
		{Name: "other", Value: 3, Group: "outer"},
	})
}
