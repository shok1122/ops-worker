package checker

import (
	"bytes"
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// The JSON document as read by metrics with expand and by details: both need
// the key order of objects and the titles / units in "_metadata", which plain
// json.Unmarshal values do not give.

const metadataKey = "_metadata"

// jsonDoc is a JSON document decoded into the same values as json.Unmarshal,
// plus what those values do not keep: the key order of each object and
// where each object / array sits in the document. Values are looked up by
// identity (the map, or the slice's first element and length), so a value
// found with lookup ("log.-1" etc.) can be placed in the document.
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
	root, err := d.decode(json.NewDecoder(bytes.NewReader(raw)), nil)
	if err != nil {
		return nil, err
	}
	d.root = root
	return d, nil
}

func (d *jsonDoc) decode(dec *json.Decoder, path []string) (interface{}, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		m := map[string]interface{}{}
		n := &jsonNode{value: m, path: path}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return nil, err
			}
			k := kt.(string)
			v, err := d.decode(dec, appendPath(path, k))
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
			v, err := d.decode(dec, appendPath(path, strconv.Itoa(i)))
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		if _, err := dec.Token(); err != nil { // ']'
			return nil, err
		}
		id, _ := nodeIDOf(a)
		d.nodes[id] = &jsonNode{value: a, path: path}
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
// their dot-separated path from there without array indexes
// ("os_update.total", "os_update.ng_hosts.count" for a key in every element
// of ng_hosts); the nearest one with an entry for the value is used. The
// title defaults to the key.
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
		var rel []string
		for j := i; j < len(path); j++ {
			if _, index := ancestors[j].([]interface{}); !index {
				rel = append(rel, path[j])
			}
		}
		entry, ok := md[strings.Join(rel, ".")].(map[string]interface{})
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
