package checker

import (
	"bytes"
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"text/template/parse"
)

// message_format: markdown
//
// Objects and arrays printed by a message template ({{.os_update}}) are
// rendered as Markdown instead of Go's map[...] / [...] form. Titles and
// units come from the "_metadata" object of the JSON:
//
//	"_metadata": {
//	  "os_update":       {"title": "OSアップデート状況"},
//	  "os_update.total": {"title": "対象端末数", "unit": "台"}
//	},
//	"os_update": {"total": 1100, "ng_hosts": [{"status": "Error", "count": 30}]}
//
// {{.os_update}} becomes
//
//	# OSアップデート状況
//	## 対象端末数
//	1100 台
//	## ng_hosts
//	- status: Error
//	  count: 30

const (
	metadataKey = "_metadata"
	// markdownFunc is appended to every action of a message template that
	// prints a value ({{.x}} -> {{.x | _markdown}}) and bound to the
	// document being rendered.
	markdownFunc = "_markdown"
	maxHeading   = 6
)

// pipeOutputs appends "| fn" to every action of t that prints a value.
// Actions that only declare or assign a variable print nothing and are left
// alone.
func pipeOutputs(t *template.Template, fn string) {
	done := map[*parse.Tree]bool{}
	for _, tt := range t.Templates() {
		if tt.Tree != nil && !done[tt.Tree] {
			done[tt.Tree] = true
			pipeOutputsIn(tt.Tree, tt.Tree.Root, fn)
		}
	}
}

func pipeOutputsIn(tree *parse.Tree, node parse.Node, fn string) {
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			pipeOutputsIn(tree, c, fn)
		}
	case *parse.ActionNode:
		if len(n.Pipe.Decl) == 0 {
			id := parse.NewIdentifier(fn).SetTree(tree).SetPos(n.Pos)
			n.Pipe.Cmds = append(n.Pipe.Cmds, &parse.CommandNode{
				NodeType: parse.NodeCommand,
				Pos:      n.Pos,
				Args:     []parse.Node{id},
			})
		}
	case *parse.IfNode:
		pipeOutputsIn(tree, n.List, fn)
		pipeOutputsIn(tree, n.ElseList, fn)
	case *parse.RangeNode:
		pipeOutputsIn(tree, n.List, fn)
		pipeOutputsIn(tree, n.ElseList, fn)
	case *parse.WithNode:
		pipeOutputsIn(tree, n.List, fn)
		pipeOutputsIn(tree, n.ElseList, fn)
	}
}

// ---- document ----

// jsonDoc is a JSON document decoded into the same values as json.Unmarshal,
// plus what those values do not keep: the key order of each object and
// where each object / array sits in the document. Values are looked up by
// identity (the map, or the slice's first element and length), so this
// works however a template reached them ({{.a.b}}, {{with}}, {{range}}).
type jsonDoc struct {
	root  interface{}
	nodes map[nodeID]*jsonNode
}

type nodeID struct {
	ptr uintptr
	len int // arrays: the length, so that a sub-slice is not taken for the array; objects: -1
}

type jsonNode struct {
	value interface{} // keeps the value alive so that its address is not reused
	path  []string    // keys / array indexes from the root
	elem  bool        // an element of an array
	keys  []string    // objects: keys in file order
}

func nodeIDOf(v interface{}) (nodeID, bool) {
	switch val := v.(type) {
	case map[string]interface{}:
		return nodeID{reflect.ValueOf(val).Pointer(), -1}, true
	case []interface{}:
		return nodeID{reflect.ValueOf(val).Pointer(), len(val)}, true
	}
	return nodeID{}, false
}

func (d *jsonDoc) node(v interface{}) *jsonNode {
	if id, ok := nodeIDOf(v); ok {
		return d.nodes[id]
	}
	return nil
}

// decodeJSONDoc decodes raw, which must be valid JSON.
func decodeJSONDoc(raw []byte) (*jsonDoc, error) {
	d := &jsonDoc{nodes: map[nodeID]*jsonNode{}}
	root, err := d.decode(json.NewDecoder(bytes.NewReader(raw)), nil, false)
	if err != nil {
		return nil, err
	}
	d.root = root
	return d, nil
}

func (d *jsonDoc) decode(dec *json.Decoder, path []string, elem bool) (interface{}, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		m := map[string]interface{}{}
		n := &jsonNode{value: m, path: path, elem: elem}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			k := kt.(string)
			v, err := d.decode(dec, appendPath(path, k), false)
			if err != nil {
				return nil, err
			}
			if _, dup := m[k]; !dup {
				n.keys = append(n.keys, k)
			}
			m[k] = v // last one wins, as with json.Unmarshal
		}
		if _, err := dec.Token(); err != nil { // '}'
			return nil, err
		}
		id, _ := nodeIDOf(m)
		d.nodes[id] = n
		return m, nil
	case json.Delim('['):
		// Capacity 1 gives an empty array an address of its own; with 0,
		// every empty array would share one and could not be told apart.
		a := make([]interface{}, 0, 1)
		for i := 0; dec.More(); i++ {
			v, err := d.decode(dec, appendPath(path, strconv.Itoa(i)), true)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		if _, err := dec.Token(); err != nil { // ']'
			return nil, err
		}
		id, _ := nodeIDOf(a)
		d.nodes[id] = &jsonNode{value: a, path: path, elem: elem}
		return a, nil
	}
	return tok, nil // string, float64, bool or nil
}

func appendPath(path []string, seg string) []string {
	p := make([]string, len(path)+1)
	copy(p, path)
	p[len(path)] = seg
	return p
}

// keys returns the keys of m in file order.
func (d *jsonDoc) keys(m map[string]interface{}) []string {
	if n := d.node(m); n != nil {
		return n.keys
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// meta returns the title and unit of the value at path. A "_metadata"
// object describes the values under the object that holds it, keyed by
// their dot-separated path from there ("os_update.total"); the nearest one
// with an entry for the value is used. The title defaults to the key.
func (d *jsonDoc) meta(path []string) (title, unit string) {
	title = path[len(path)-1]
	ancestors := make([]interface{}, len(path)) // ancestors[i]: the value at path[:i]
	cur := d.root
	for i, seg := range path {
		ancestors[i] = cur
		cur = childOf(cur, seg)
	}
	for i := len(path) - 1; i >= 0; i-- {
		obj, _ := ancestors[i].(map[string]interface{})
		md, _ := obj[metadataKey].(map[string]interface{})
		entry, ok := md[strings.Join(path[i:], ".")].(map[string]interface{})
		if !ok {
			continue
		}
		if s, ok := entry["title"].(string); ok && s != "" {
			title = s
		}
		if u := entry["unit"]; u != nil {
			unit = stringify(u)
		}
		return title, unit
	}
	return title, unit
}

func childOf(v interface{}, seg string) interface{} {
	switch val := v.(type) {
	case map[string]interface{}:
		return val[seg]
	case []interface{}:
		if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(val) {
			return val[i]
		}
	}
	return nil
}

// ---- rendering ----

// markdown is bound to markdownFunc. Objects and arrays become Markdown;
// anything else is returned as is, so it prints as it would without
// message_format: markdown.
func (d *jsonDoc) markdown(v interface{}) interface{} {
	var out mdLines
	n := d.node(v)
	named := n != nil && len(n.path) > 0 && !n.elem // a value under a key: has a title
	switch val := v.(type) {
	case map[string]interface{}:
		switch {
		case named:
			d.section(&out, n.path, val, 1)
		case n != nil && len(n.path) == 0:
			d.sections(&out, nil, val, 1) // the whole document: its keys are the top headings
		default:
			out.add(d.fields(val)) // an array element
		}
	case []interface{}:
		if named {
			d.section(&out, n.path, val, 1)
		} else {
			d.items(&out, val)
		}
	default:
		return v
	}
	return out.String()
}

// section writes the value at path under a heading of the given level:
// an object as sub-sections, an array as a list, anything else as the value
// with its unit.
func (d *jsonDoc) section(out *mdLines, path []string, v interface{}, level int) {
	title, unit := d.meta(path)
	if level > maxHeading { // Markdown has no deeper headings
		out.add(title + ": " + d.valueWithUnit(v, unit))
		return
	}
	out.add(strings.Repeat("#", level) + " " + title)
	switch val := v.(type) {
	case map[string]interface{}:
		d.sections(out, path, val, level+1)
	case []interface{}:
		d.items(out, val)
	default:
		out.add(d.valueWithUnit(v, unit))
	}
}

func (d *jsonDoc) sections(out *mdLines, path []string, m map[string]interface{}, level int) {
	for _, k := range d.keys(m) {
		if k != metadataKey {
			d.section(out, appendPath(path, k), m[k], level)
		}
	}
}

// items writes an array as a Markdown list. An object element takes one
// line per key, so that each element stands out even when it has many keys
// or a long value wraps:
//
//	- status: Error
//	  count: 30
func (d *jsonDoc) items(out *mdLines, a []interface{}) {
	for _, item := range a {
		m, ok := item.(map[string]interface{})
		if !ok {
			out.add("- " + d.inline(item))
			continue
		}
		lines := d.fieldLines(m)
		if len(lines) == 0 {
			out.add("- {}")
			continue
		}
		for i, l := range lines {
			if i == 0 {
				out.add("- " + l)
			} else {
				out.add("  " + l)
			}
		}
	}
}

// fieldLines formats each key of an object as "key: value".
func (d *jsonDoc) fieldLines(m map[string]interface{}) []string {
	var lines []string
	for _, k := range d.keys(m) {
		if k != metadataKey {
			lines = append(lines, k+": "+d.inline(m[k]))
		}
	}
	return lines
}

// fields formats an object on one line: "status: Error, count: 30".
func (d *jsonDoc) fields(m map[string]interface{}) string {
	return strings.Join(d.fieldLines(m), ", ")
}

// inline formats a value within a line: objects in { }, arrays in [ ].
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

func (d *jsonDoc) valueWithUnit(v interface{}, unit string) string {
	s := d.inline(v)
	switch v.(type) {
	case nil, map[string]interface{}, []interface{}:
		return s
	}
	if unit != "" {
		s += " " + unit
	}
	return s
}

type mdLines []string

func (l *mdLines) add(s string)  { *l = append(*l, s) }
func (l mdLines) String() string { return strings.Join(l, "\n") }
