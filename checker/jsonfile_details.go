package checker

import (
	"fmt"
	"strconv"
	"strings"
)

// details: [{key: os_update.ng_hosts}]
//
// Turns a value that is not a metric into item / information tables
// (Detail) for display:
//
//   - an object: one table, one row per key
//   - an array of objects: one table per element ("ng_hosts 1", "ng_hosts 2")
//   - any other array: one table, one row per element, numbered from 1
//
// Items are titles from _metadata ("os_update.ng_hosts.count"), falling back
// to the key; information is the value as text, with the unit. The group is
// the entry's group, or the title of the object around the value, so that
// the tables sit under the same heading as the metrics expanded from it.

type detailSpec struct {
	Key   string `yaml:"key"`
	Group string `yaml:"group"`
}

type detailSource struct {
	key   string
	group string
}

func (s detailSource) build(data interface{}, doc *jsonDoc) []Detail {
	v, found := lookup(data, s.key)
	n := doc.node(v)
	if !found || n == nil || len(n.path) == 0 {
		return nil // missing, not an object / array, or the whole document
	}
	title, _ := doc.meta(n.path)
	group := s.group
	if group == "" {
		group = doc.enclosingTitle(n.path)
	}

	switch val := v.(type) {
	case map[string]interface{}:
		return nonEmpty(Detail{Title: title, Group: group, Rows: doc.detailRows(n.path, val)})
	case []interface{}:
		if !allObjects(val) {
			var rows []DetailRow
			for i, item := range val {
				rows = append(rows, DetailRow{Item: strconv.Itoa(i + 1), Info: doc.cellText(item, "")})
			}
			return nonEmpty(Detail{Title: title, Group: group, Rows: rows})
		}
		var out []Detail
		for i, item := range val {
			rows := doc.detailRows(appendPath(n.path, strconv.Itoa(i)), item.(map[string]interface{}))
			out = append(out, nonEmpty(Detail{Title: fmt.Sprintf("%s %d", title, i+1), Group: group, Rows: rows})...)
		}
		return out
	}
	return nil
}

func nonEmpty(d Detail) []Detail {
	if len(d.Rows) == 0 {
		return nil
	}
	return []Detail{d}
}

func allObjects(a []interface{}) bool {
	for _, item := range a {
		if _, ok := item.(map[string]interface{}); !ok {
			return false
		}
	}
	return len(a) > 0
}

// enclosingTitle returns the title of the nearest object around path that
// sits under a key (not an array element, not the document itself), or "".
func (d *jsonDoc) enclosingTitle(path []string) string {
	containers := make([]interface{}, len(path)) // containers[i]: the value at path[:i]
	var cur interface{} = d.root
	for i, seg := range path {
		containers[i] = cur
		cur = childOf(cur, seg)
	}
	for i := len(path) - 1; i >= 1; i-- {
		_, object := containers[i].(map[string]interface{})
		_, element := containers[i-1].([]interface{})
		if object && !element {
			title, _ := d.meta(path[:i])
			return title
		}
	}
	return ""
}

// detailRows returns one row per key of the object at path, in file order.
func (d *jsonDoc) detailRows(path []string, m map[string]interface{}) []DetailRow {
	var rows []DetailRow
	for _, k := range d.keys(m) {
		if k == metadataKey {
			continue
		}
		title, unit := d.meta(appendPath(path, k))
		rows = append(rows, DetailRow{Item: title, Info: d.cellText(m[k], unit)})
	}
	return rows
}

// cellText formats a value for the information column: an array as its
// elements separated by ", ", an object as "key: value, ...", anything else
// as text with the unit.
func (d *jsonDoc) cellText(v interface{}, unit string) string {
	switch val := v.(type) {
	case []interface{}:
		parts := make([]string, len(val))
		for i, item := range val {
			parts[i] = d.inline(item)
		}
		return strings.Join(parts, ", ")
	case map[string]interface{}:
		return d.fields(val)
	}
	s := d.inline(v)
	if v != nil && unit != "" {
		s += " " + unit
	}
	return s
}

// fields formats an object as "key: value, ...", in file order.
func (d *jsonDoc) fields(m map[string]interface{}) string {
	var parts []string
	for _, k := range d.keys(m) {
		if k != metadataKey {
			parts = append(parts, k+": "+d.inline(m[k]))
		}
	}
	return strings.Join(parts, ", ")
}

// inline formats a value nested in a cell: objects in { }, arrays in [ ].
func (d *jsonDoc) inline(v interface{}) string {
	switch val := v.(type) {
	case map[string]interface{}:
		return "{" + d.fields(val) + "}"
	case []interface{}:
		parts := make([]string, len(val))
		for i, item := range val {
			parts[i] = d.inline(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case nil:
		return "null"
	}
	return stringify(v)
}
