package checker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"gopkg.in/yaml.v3"
)

// JSONFileChecker reads a JSON file and derives the check result from it.
//
//   - ok-rules: every rule must match; each one that does not makes the
//     status error and is reported
//   - error-rules: any matching rule makes the status error
//   - warn-rules: any matching rule makes the status warn (unless error)
//
// The messages of all failed ok-rules and matched error/warn rules are
// joined. The message / labels are rendered with text/template using the
// JSON data as the root object.
type JSONFileChecker struct {
	name       string
	path       string
	maxAge     time.Duration
	message    *template.Template
	separator  string
	labels     map[string]*template.Template
	metrics    []metricExtractor
	expands    bool // some metric has expand: true
	details    []detailSource
	okRules    []rule
	warnRules  []rule
	errorRules []rule
}

// ---- option schema (decoded from checks.yaml) ----

type jsonFileOptions struct {
	Path             string            `yaml:"path"`
	MaxAge           int               `yaml:"max_age"`
	Message          string            `yaml:"message"`
	MessageSeparator *string           `yaml:"message_separator"`
	Labels           map[string]string `yaml:"labels"`
	Metrics          []metricSpec      `yaml:"metrics"`
	Details          []detailSpec      `yaml:"details"`
	OkRules          []ruleSpec        `yaml:"ok-rules"`
	WarnRules        []ruleSpec        `yaml:"warn-rules"`
	ErrorRules       []ruleSpec        `yaml:"error-rules"`
}

type metricSpec struct {
	Name       string `yaml:"name"`
	Key        string `yaml:"key"`
	Regex      string `yaml:"regex"`
	Unit       string `yaml:"unit"`
	Group      string `yaml:"group"`
	Expand     bool   `yaml:"expand"`
	NamePrefix string `yaml:"name_prefix"`
}

type ruleSpec struct {
	When    *conditionSpec `yaml:"when"`
	Message string         `yaml:"message"`
}

type conditionSpec struct {
	Key    string `yaml:"key"`
	Metric string `yaml:"metric"`

	Exists    *bool     `yaml:"exists"`
	Equals    yaml.Node `yaml:"equals"` // yaml.Node so that an explicit null can be told apart from "not set"
	NotEquals yaml.Node `yaml:"not_equals"`
	Contains  yaml.Node `yaml:"contains"`
	Matches   string    `yaml:"matches"`
	GT        *float64  `yaml:"gt"`
	GTE       *float64  `yaml:"gte"`
	LT        *float64  `yaml:"lt"`
	LTE       *float64  `yaml:"lte"`

	All []conditionSpec `yaml:"all"`
	Any []conditionSpec `yaml:"any"`
	Not *conditionSpec  `yaml:"not"`
}

// ---- compiled form ----

type metricExtractor struct {
	name  string
	key   string
	re    *regexp.Regexp
	unit  string
	group string
	// expand: one metric per number directly under the object at key
	expand     bool
	namePrefix string
}

type rule struct {
	when    *condition
	message *template.Template
}

type valueOp struct {
	set   bool
	value interface{}
}

type condition struct {
	key    string
	metric string

	exists    *bool
	equals    valueOp
	notEquals valueOp
	contains  valueOp
	matches   *regexp.Regexp
	gt, gte   *float64
	lt, lte   *float64

	all []*condition
	any []*condition
	not *condition
}

func NewJSONFileChecker(name string, options map[string]interface{}) (*JSONFileChecker, error) {
	opts, err := decodeJSONFileOptions(options)
	if err != nil {
		return nil, err
	}
	if opts.Path == "" {
		return nil, fmt.Errorf("path option is required")
	}
	if opts.MaxAge < 0 {
		return nil, fmt.Errorf("max_age must not be negative")
	}

	c := &JSONFileChecker{
		name:      name,
		path:      opts.Path,
		maxAge:    time.Duration(opts.MaxAge) * time.Second,
		separator: "\n",
		labels:    map[string]*template.Template{},
	}
	if opts.MessageSeparator != nil {
		c.separator = *opts.MessageSeparator
	}

	if c.message, err = parseTemplate("message", opts.Message); err != nil {
		return nil, err
	}
	for k, v := range opts.Labels {
		if c.labels[k], err = parseTemplate("labels."+k, v); err != nil {
			return nil, err
		}
	}

	for i, m := range opts.Metrics {
		if m.Expand {
			switch {
			case m.Key == "":
				return nil, fmt.Errorf("metrics[%d]: key is required", i)
			case m.Name != "":
				return nil, fmt.Errorf("metrics[%d] (%s): name cannot be used with expand (names come from _metadata or the keys; use name_prefix)", i, m.Key)
			case m.Regex != "":
				return nil, fmt.Errorf("metrics[%d] (%s): regex cannot be used with expand", i, m.Key)
			}
			c.expands = true
			c.metrics = append(c.metrics, metricExtractor{key: m.Key, unit: m.Unit, group: m.Group, expand: true, namePrefix: m.NamePrefix})
			continue
		}
		if m.Name == "" {
			return nil, fmt.Errorf("metrics[%d]: name is required", i)
		}
		if m.Key == "" {
			return nil, fmt.Errorf("metrics[%d] (%s): key is required", i, m.Name)
		}
		if m.NamePrefix != "" {
			return nil, fmt.Errorf("metrics[%d] (%s): name_prefix needs expand: true", i, m.Name)
		}
		ext := metricExtractor{name: m.Name, key: m.Key, unit: m.Unit, group: m.Group}
		if m.Regex != "" {
			if ext.re, err = regexp.Compile(m.Regex); err != nil {
				return nil, fmt.Errorf("metrics[%d] (%s): invalid regex: %w", i, m.Name, err)
			}
		}
		c.metrics = append(c.metrics, ext)
	}

	for i, d := range opts.Details {
		if d.Key == "" {
			return nil, fmt.Errorf("details[%d]: key is required", i)
		}
		c.details = append(c.details, detailSource{key: d.Key, group: d.Group})
	}

	if c.okRules, err = c.compileRules("ok-rules", opts.OkRules); err != nil {
		return nil, err
	}
	if c.warnRules, err = c.compileRules("warn-rules", opts.WarnRules); err != nil {
		return nil, err
	}
	if c.errorRules, err = c.compileRules("error-rules", opts.ErrorRules); err != nil {
		return nil, err
	}

	return c, nil
}

func (c *JSONFileChecker) compileRules(list string, specs []ruleSpec) ([]rule, error) {
	var rules []rule
	for i, r := range specs {
		name := fmt.Sprintf("%s[%d]", list, i)
		if r.When == nil {
			return nil, fmt.Errorf("%s: when is required", name)
		}
		var compiled rule
		var err error
		if compiled.when, err = compileCondition(*r.When); err != nil {
			return nil, fmt.Errorf("%s.when: %w", name, err)
		}
		if compiled.message, err = parseTemplate(name+".message", r.Message); err != nil {
			return nil, err
		}
		rules = append(rules, compiled)
	}
	return rules, nil
}

// decodeJSONFileOptions converts the generic options map into the typed
// schema. Unknown keys are rejected so that typos (e.g. "matchs") surface at
// startup instead of silently never matching.
func decodeJSONFileOptions(options map[string]interface{}) (*jsonFileOptions, error) {
	node, err := toYAMLNode(options)
	if err != nil {
		return nil, fmt.Errorf("encoding options: %w", err)
	}
	raw, err := yaml.Marshal(node)
	if err != nil {
		return nil, fmt.Errorf("encoding options: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	opts := &jsonFileOptions{}
	if err := dec.Decode(opts); err != nil {
		var te *yaml.TypeError
		if errors.As(err, &te) {
			return nil, fmt.Errorf("invalid options: %s", strings.Join(cleanYAMLErrors(te.Errors), "; "))
		}
		return nil, fmt.Errorf("invalid options: %w", err)
	}
	return opts, nil
}

// toYAMLNode builds a node tree from a decoded YAML value. Strings are
// emitted in double-quoted style: yaml.v3 (including Node.Encode) loses
// strings that start with a newline, such as "\n", when it picks block style.
func toYAMLNode(v interface{}) (*yaml.Node, error) {
	switch val := v.(type) {
	case string:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val, Style: yaml.DoubleQuotedStyle}, nil
	case map[string]interface{}:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, k := range keys {
			kn, _ := toYAMLNode(k)
			vn, err := toYAMLNode(val[k])
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, kn, vn)
		}
		return n, nil
	case map[interface{}]interface{}:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for k, item := range val {
			kn, err := toYAMLNode(k)
			if err != nil {
				return nil, err
			}
			vn, err := toYAMLNode(item)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, kn, vn)
		}
		return n, nil
	case []interface{}:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, item := range val {
			c, err := toYAMLNode(item)
			if err != nil {
				return nil, err
			}
			n.Content = append(n.Content, c)
		}
		return n, nil
	case []string:
		items := make([]interface{}, len(val))
		for i, item := range val {
			items[i] = item
		}
		return toYAMLNode(items)
	default:
		// nil, bool, numbers: no string content, so plain encoding is safe
		n := &yaml.Node{}
		if err := n.Encode(val); err != nil {
			return nil, err
		}
		return n, nil
	}
}

var (
	yamlLinePrefix   = regexp.MustCompile(`^line \d+: `)
	yamlUnknownField = regexp.MustCompile(`field (\S+) not found in type checker\.(\w+)`)
	specNames        = map[string]string{
		"jsonFileOptions": "options",
		"metricSpec":      "metrics[]",
		"detailSpec":      "details[]",
		"ruleSpec":        "rule",
		"conditionSpec":   "condition",
	}
)

// cleanYAMLErrors drops line numbers (they refer to the re-encoded options,
// not to checks.yaml) and replaces Go type names with option names.
func cleanYAMLErrors(errs []string) []string {
	out := make([]string, len(errs))
	for i, e := range errs {
		e = yamlLinePrefix.ReplaceAllString(e, "")
		if m := yamlUnknownField.FindStringSubmatch(e); m != nil {
			e = fmt.Sprintf("unknown key %q in %s", m[1], specNames[m[2]])
		}
		out[i] = e
	}
	return out
}

func compileCondition(s conditionSpec) (*condition, error) {
	c := &condition{
		key:    s.Key,
		metric: s.Metric,
		exists: s.Exists,
		gt:     s.GT, gte: s.GTE, lt: s.LT, lte: s.LTE,
	}

	var err error
	if c.equals, err = decodeValueOp(s.Equals); err != nil {
		return nil, fmt.Errorf("equals: %w", err)
	}
	if c.notEquals, err = decodeValueOp(s.NotEquals); err != nil {
		return nil, fmt.Errorf("not_equals: %w", err)
	}
	if c.contains, err = decodeValueOp(s.Contains); err != nil {
		return nil, fmt.Errorf("contains: %w", err)
	}
	if s.Matches != "" {
		if c.matches, err = regexp.Compile(s.Matches); err != nil {
			return nil, fmt.Errorf("matches: invalid regex: %w", err)
		}
	}

	hasOp := c.exists != nil || c.equals.set || c.notEquals.set || c.contains.set ||
		c.matches != nil || c.gt != nil || c.gte != nil || c.lt != nil || c.lte != nil

	if hasOp {
		if (s.Key == "") == (s.Metric == "") {
			return nil, fmt.Errorf("exactly one of key or metric is required")
		}
	} else if s.Key != "" || s.Metric != "" {
		return nil, fmt.Errorf("no operator given for %q (use exists, equals, not_equals, contains, matches, gt, gte, lt, lte)", s.Key+s.Metric)
	}

	for i, sub := range s.All {
		cc, err := compileCondition(sub)
		if err != nil {
			return nil, fmt.Errorf("all[%d]: %w", i, err)
		}
		c.all = append(c.all, cc)
	}
	for i, sub := range s.Any {
		cc, err := compileCondition(sub)
		if err != nil {
			return nil, fmt.Errorf("any[%d]: %w", i, err)
		}
		c.any = append(c.any, cc)
	}
	if s.Not != nil {
		if c.not, err = compileCondition(*s.Not); err != nil {
			return nil, fmt.Errorf("not: %w", err)
		}
	}

	if !hasOp && len(c.all) == 0 && len(c.any) == 0 && c.not == nil {
		return nil, fmt.Errorf("empty condition")
	}
	return c, nil
}

func decodeValueOp(n yaml.Node) (valueOp, error) {
	if n.Kind == 0 {
		return valueOp{}, nil
	}
	var v interface{}
	if err := n.Decode(&v); err != nil {
		return valueOp{}, err
	}
	return valueOp{set: true, value: normalizeValue(v)}, nil
}

func parseTemplate(name, text string) (*template.Template, error) {
	if text == "" {
		return nil, nil
	}
	t, err := template.New(name).Funcs(templateFuncs).Parse(text)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid template: %w", name, err)
	}
	return t, nil
}

func (c *JSONFileChecker) Name() string { return c.name }
func (c *JSONFileChecker) Type() string { return "jsonfile" }

func (c *JSONFileChecker) Check(ctx context.Context) CheckResult {
	fail := func(format string, a ...interface{}) CheckResult {
		r := errorResult(c.name, c.Type(), fmt.Sprintf(format, a...))
		r.Labels = map[string]string{"path": c.path}
		return r
	}

	info, err := os.Stat(c.path)
	if err != nil {
		return fail("failed to stat file: %v", err)
	}
	if c.maxAge > 0 {
		if age := time.Since(info.ModTime()); age > c.maxAge {
			return fail("file is stale: last modified %s ago (max_age %s)",
				age.Truncate(time.Second), c.maxAge)
		}
	}

	raw, err := os.ReadFile(c.path)
	if err != nil {
		return fail("failed to read file: %v", err)
	}
	var data interface{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return fail("failed to parse file as JSON: %v", err)
	}
	// expand and details need the key order and _metadata
	var doc *jsonDoc
	if c.expands || len(c.details) > 0 {
		// Decoded again to keep the key order, which maps lose.
		if doc, err = decodeJSONDoc(raw); err != nil {
			return fail("failed to parse file as JSON: %v", err)
		}
		data = doc.root
	}

	metrics := []Metric{}
	metricValues := map[string]float64{}
	source := map[string]string{} // metric name -> where it came from, to report duplicates
	for i, m := range c.metrics {
		var found []Metric
		var from []string
		if m.expand {
			found, from = m.expandObject(data, doc)
		} else if v, ok := m.extract(data); ok {
			found = []Metric{{Name: m.name, Value: v, Unit: m.unit, Group: m.group}}
			from = []string{fmt.Sprintf("metrics[%d]", i)}
		}
		for j, mt := range found {
			// OpsBoard identifies a metric by check and metric name
			if prev, dup := source[mt.Name]; dup {
				return fail("duplicate metric name %q (%s and %s): metric names must be unique within a check; "+
					"for expand, give the values different titles in _metadata or set name_prefix", mt.Name, prev, from[j])
			}
			source[mt.Name] = from[j]
			metrics = append(metrics, mt)
			metricValues[mt.Name] = mt.Value
		}
	}

	status := "ok"
	var errMsgs, warnMsgs []string

	// ok-rules: every rule must match. Each failed rule is reported with its
	// message, or with a description of the condition when it has none.
	for i, r := range c.okRules {
		if r.when.eval(data, metricValues) {
			continue
		}
		status = "error"
		text, err := render(r.message, data)
		if err != nil {
			return fail("rendering ok-rules[%d].message: %v", i, err)
		}
		if text == "" {
			text = fmt.Sprintf("ok-rules[%d] not met: %s", i, r.when.describe(data, metricValues))
		}
		errMsgs = append(errMsgs, text)
	}

	// error-rules / warn-rules: any matching rule sets the status.
	for i, r := range c.errorRules {
		if !r.when.eval(data, metricValues) {
			continue
		}
		status = "error"
		text, err := render(r.message, data)
		if err != nil {
			return fail("rendering error-rules[%d].message: %v", i, err)
		}
		if text != "" {
			errMsgs = append(errMsgs, text)
		}
	}
	for i, r := range c.warnRules {
		if !r.when.eval(data, metricValues) {
			continue
		}
		if status == "ok" {
			status = "warn"
		}
		text, err := render(r.message, data)
		if err != nil {
			return fail("rendering warn-rules[%d].message: %v", i, err)
		}
		if text != "" {
			warnMsgs = append(warnMsgs, text)
		}
	}

	var message string
	if msgs := append(errMsgs, warnMsgs...); len(msgs) > 0 {
		message = strings.Join(msgs, c.separator)
	} else if message, err = render(c.message, data); err != nil {
		return fail("rendering message: %v", err)
	}

	labels := map[string]string{}
	for k, t := range c.labels {
		v, err := render(t, data)
		if err != nil {
			return fail("rendering label %q: %v", k, err)
		}
		labels[k] = v
	}
	labels["path"] = c.path

	var details []Detail
	for _, d := range c.details {
		details = append(details, d.build(data, doc)...)
	}

	return CheckResult{
		Name:      c.name,
		Type:      c.Type(),
		Timestamp: time.Now(),
		Status:    status,
		Message:   message,
		Metrics:   metrics,
		Labels:    labels,
		Details:   details,
	}
}

func render(t *template.Template, data interface{}) (string, error) {
	if t == nil {
		return "", nil
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// ---- metric extraction ----

// extract returns the metric value for the configured key:
//   - with regex: the first element (or the value itself) matching the regex;
//     capture group 1 if present, otherwise the whole match, parsed as a number
//   - without regex: numbers as-is, bools as 1/0, numeric strings parsed,
//     arrays/objects as their element count
func (m metricExtractor) extract(data interface{}) (float64, bool) {
	v, found := lookup(data, m.key)
	if !found {
		return 0, false
	}
	if m.re != nil {
		for _, item := range candidates(v) {
			sub := m.re.FindStringSubmatch(stringify(item))
			if sub == nil {
				continue
			}
			s := sub[0]
			if len(sub) > 1 {
				s = sub[1]
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
				return f, true
			}
		}
		return 0, false
	}
	switch val := v.(type) {
	case bool:
		if val {
			return 1, true
		}
		return 0, true
	case []interface{}:
		return float64(len(val)), true
	case map[string]interface{}:
		return float64(len(val)), true
	}
	return toFloat(v)
}

// expandObject returns a metric for each number (and true/false as 1/0)
// directly under the object at m.key, in file order, together with each
// one's key. The name and unit come from _metadata (title / unit), falling
// back to the key and m.unit; the group is m.group, or the object's own
// title. Nulls, strings, arrays and nested objects are skipped.
func (m metricExtractor) expandObject(data interface{}, doc *jsonDoc) ([]Metric, []string) {
	v, found := lookup(data, m.key)
	obj, ok := v.(map[string]interface{})
	n := doc.node(obj)
	if !found || !ok || n == nil || len(n.path) == 0 {
		return nil, nil
	}
	group := m.group
	if group == "" {
		group, _ = doc.meta(n.path)
	}
	var metrics []Metric
	var from []string
	for _, k := range doc.keys(obj) {
		var value float64
		switch val := obj[k].(type) {
		case float64:
			value = val
		case bool:
			if val {
				value = 1
			}
		default:
			continue
		}
		path := appendPath(n.path, k)
		title, unit := doc.meta(path)
		if unit == "" {
			unit = m.unit
		}
		metrics = append(metrics, Metric{Name: m.namePrefix + title, Value: value, Unit: unit, Group: group})
		from = append(from, strings.Join(path, "."))
	}
	return metrics, from
}

// ---- condition evaluation ----

func (c *condition) eval(data interface{}, metrics map[string]float64) bool {
	if c.key != "" || c.metric != "" {
		var v interface{}
		var found bool
		if c.metric != "" {
			var f float64
			if f, found = metrics[c.metric]; found {
				v = f
			}
		} else {
			v, found = lookup(data, c.key)
		}
		if !c.evalLeaf(v, found) {
			return false
		}
	}
	for _, sub := range c.all {
		if !sub.eval(data, metrics) {
			return false
		}
	}
	if len(c.any) > 0 {
		matched := false
		for _, sub := range c.any {
			if sub.eval(data, metrics) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if c.not != nil && c.not.eval(data, metrics) {
		return false
	}
	return true
}

// evalLeaf checks every operator set on the condition (they are ANDed).
// A missing key is treated as null.
func (c *condition) evalLeaf(v interface{}, found bool) bool {
	if c.exists != nil && *c.exists != found {
		return false
	}
	if c.equals.set && !reflect.DeepEqual(v, c.equals.value) {
		return false
	}
	if c.notEquals.set && reflect.DeepEqual(v, c.notEquals.value) {
		return false
	}
	if c.contains.set && !containsValue(v, c.contains.value) {
		return false
	}
	if c.matches != nil {
		if !found || v == nil {
			return false
		}
		hit := false
		for _, item := range candidates(v) {
			if c.matches.MatchString(stringify(item)) {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	if c.gt != nil || c.gte != nil || c.lt != nil || c.lte != nil {
		f, ok := toFloat(v)
		if !ok {
			return false
		}
		if (c.gt != nil && !(f > *c.gt)) || (c.gte != nil && !(f >= *c.gte)) ||
			(c.lt != nil && !(f < *c.lt)) || (c.lte != nil && !(f <= *c.lte)) {
			return false
		}
	}
	return true
}

// describe renders the condition in a compact, human readable form for
// reporting failed ok-rules, e.g. `success == true (actual: false)`.
// The actual value is shown for scalar values and missing keys.
func (c *condition) describe(data interface{}, metrics map[string]float64) string {
	var parts []string
	if c.key != "" || c.metric != "" {
		subject := c.key
		var v interface{}
		var found bool
		if c.metric != "" {
			subject = "metric:" + c.metric
			var f float64
			if f, found = metrics[c.metric]; found {
				v = f
			}
		} else {
			v, found = lookup(data, c.key)
		}

		var ops []string
		if c.exists != nil {
			if *c.exists {
				ops = append(ops, "exists")
			} else {
				ops = append(ops, "does not exist")
			}
		}
		if c.equals.set {
			ops = append(ops, "== "+formatValue(c.equals.value))
		}
		if c.notEquals.set {
			ops = append(ops, "!= "+formatValue(c.notEquals.value))
		}
		if c.contains.set {
			ops = append(ops, "contains "+formatValue(c.contains.value))
		}
		if c.matches != nil {
			ops = append(ops, "matches /"+c.matches.String()+"/")
		}
		for _, cmp := range []struct {
			op string
			v  *float64
		}{{">", c.gt}, {">=", c.gte}, {"<", c.lt}, {"<=", c.lte}} {
			if cmp.v != nil {
				ops = append(ops, cmp.op+" "+formatValue(*cmp.v))
			}
		}

		leaf := subject + " " + strings.Join(ops, " and ")
		switch v.(type) {
		case []interface{}, map[string]interface{}:
			// too long to show
		default:
			if found {
				leaf += " (actual: " + formatValue(v) + ")"
			} else {
				leaf += " (actual: missing)"
			}
		}
		parts = append(parts, leaf)
	}
	describeAll := func(conds []*condition) string {
		items := make([]string, len(conds))
		for i, sub := range conds {
			items[i] = sub.describe(data, metrics)
		}
		return strings.Join(items, ", ")
	}
	if len(c.all) > 0 {
		parts = append(parts, "all("+describeAll(c.all)+")")
	}
	if len(c.any) > 0 {
		parts = append(parts, "any("+describeAll(c.any)+")")
	}
	if c.not != nil {
		parts = append(parts, "not("+c.not.describe(data, metrics)+")")
	}
	return strings.Join(parts, " and ")
}

// formatValue formats a value for describe: strings quoted, others as JSON.
func formatValue(v interface{}) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	if v == nil {
		return "null"
	}
	return stringify(v)
}

// containsValue: array -> any element equals want; string -> substring;
// object -> has key.
func containsValue(v, want interface{}) bool {
	switch val := v.(type) {
	case []interface{}:
		for _, item := range val {
			if reflect.DeepEqual(item, want) {
				return true
			}
		}
	case string:
		if s, ok := want.(string); ok {
			return strings.Contains(val, s)
		}
	case map[string]interface{}:
		if s, ok := want.(string); ok {
			_, has := val[s]
			return has
		}
	}
	return false
}

// ---- value helpers ----

// lookup resolves a dot-separated path ("a.b.0.c"). Numeric segments index
// arrays; negative indexes count from the end ("log.-1" is the last element).
func lookup(data interface{}, path string) (interface{}, bool) {
	cur := data
	for _, seg := range strings.Split(path, ".") {
		switch v := cur.(type) {
		case map[string]interface{}:
			next, ok := v[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []interface{}:
			i, err := strconv.Atoi(seg)
			if err != nil {
				return nil, false
			}
			if i < 0 {
				i += len(v)
			}
			if i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// candidates returns the elements of an array, or the value itself.
func candidates(v interface{}) []interface{} {
	if arr, ok := v.([]interface{}); ok {
		return arr
	}
	return []interface{}{v}
}

func stringify(v interface{}) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return val
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(val)
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprint(val)
		}
		return string(b)
	}
}

func toFloat(v interface{}) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
		return f, err == nil
	}
	return 0, false
}

// normalizeValue converts YAML-decoded values to the shapes encoding/json
// produces (all numbers float64), so they can be compared with DeepEqual.
func normalizeValue(v interface{}) interface{} {
	switch val := v.(type) {
	case int:
		return float64(val)
	case int64:
		return float64(val)
	case uint64:
		return float64(val)
	case float32:
		return float64(val)
	case []interface{}:
		out := make([]interface{}, len(val))
		for i, item := range val {
			out[i] = normalizeValue(item)
		}
		return out
	case map[string]interface{}:
		out := make(map[string]interface{}, len(val))
		for k, item := range val {
			out[k] = normalizeValue(item)
		}
		return out
	}
	return v
}

// ---- template functions ----

var templateFuncs = template.FuncMap{
	// grep "regex" .list -> elements whose string form matches
	"grep": func(pattern string, v interface{}) ([]interface{}, error) {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		out := []interface{}{}
		if v == nil {
			return out, nil
		}
		for _, item := range candidates(v) {
			if re.MatchString(stringify(item)) {
				out = append(out, item)
			}
		}
		return out, nil
	},
	// join ", " .list
	"join": func(sep string, v interface{}) string {
		if v == nil {
			return ""
		}
		parts := []string{}
		for _, item := range candidates(v) {
			parts = append(parts, stringify(item))
		}
		return strings.Join(parts, sep)
	},
	// first .list / last .list ("" when empty)
	"first": func(v interface{}) interface{} {
		items := candidates(v)
		if len(items) == 0 || items[0] == nil {
			return ""
		}
		return items[0]
	},
	"last": func(v interface{}) interface{} {
		items := candidates(v)
		if len(items) == 0 || items[len(items)-1] == nil {
			return ""
		}
		return items[len(items)-1]
	},
	// capture "regex" .value -> group 1 (or whole match) of the first matching element
	"capture": func(pattern string, v interface{}) (string, error) {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return "", err
		}
		for _, item := range candidates(v) {
			if sub := re.FindStringSubmatch(stringify(item)); sub != nil {
				if len(sub) > 1 {
					return sub[1], nil
				}
				return sub[0], nil
			}
		}
		return "", nil
	},
	// replace "regex" "replacement" .value
	"replace": func(pattern, repl string, v interface{}) (string, error) {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return "", err
		}
		return re.ReplaceAllString(stringify(v), repl), nil
	},
}
