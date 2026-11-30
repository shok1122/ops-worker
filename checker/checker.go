package checker

import (
	"context"
	"time"
)

type CheckResult struct {
	Name      string            `json:"name"`
	Type      string            `json:"type"`
	Timestamp time.Time         `json:"timestamp"`
	Status    string            `json:"status"`
	Message   string            `json:"message"`
	Metrics   []Metric          `json:"metrics"`
	Labels    map[string]string `json:"labels"`
	Details   []Detail          `json:"details,omitempty"`
	Error     string            `json:"error,omitempty"`
}

type Metric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
	// Group is an optional display grouping used by the server to show
	// related metrics together. It does not affect the metric's identity:
	// names must still be unique within a check.
	Group string `json:"group,omitempty"`
}

// Detail is a table of item / information pairs shown by the server, for
// information that is not a metric (e.g. hosts with their addresses). Group
// puts it under the same heading as the metrics of that group.
type Detail struct {
	Title string      `json:"title"`
	Group string      `json:"group,omitempty"`
	Rows  []DetailRow `json:"rows"`
}

type DetailRow struct {
	Item string `json:"item"`
	Info string `json:"info"`
}

type Checker interface {
	Name() string
	Type() string
	Check(ctx context.Context) CheckResult
}

func errorResult(name, typ, msg string) CheckResult {
	return CheckResult{
		Name:      name,
		Type:      typ,
		Timestamp: time.Now(),
		Status:    "error",
		Message:   msg,
		Metrics:   []Metric{},
		Labels:    map[string]string{},
		Error:     msg,
	}
}

func okResult(name, typ, msg string, metrics []Metric, labels map[string]string) CheckResult {
	return CheckResult{
		Name:      name,
		Type:      typ,
		Timestamp: time.Now(),
		Status:    "ok",
		Message:   msg,
		Metrics:   metrics,
		Labels:    labels,
	}
}
