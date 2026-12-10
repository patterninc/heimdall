// Package telemetrytest starts the telemetry exporter in tests and reads back what it serves at
// /metrics, the way Prometheus would scrape it.
package telemetrytest

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/babourine/x/pkg/telemetry"
)

// Prefix is the one heimdall exports its metrics under (heimdall.Metrics); tests read names with it.
const Prefix = `heimdall`

// Starter starts the exporter at address. A package whose own code starts the exporter sets it, in an
// init func of its tests, so they serve metrics the way it does in production.
var Starter = func(address string) error {
	return telemetry.New(telemetry.Prometheus, telemetry.WithAddress(address), telemetry.WithPrefix(Prefix))
}

var (
	startOnce sync.Once
	address   string
	startErr  error
)

// Sample is one line of the text exposition: a series and its value.
type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
}

// Start starts the exporter on a free local port with Starter, once per test binary. Samples recorded before it
// are dropped, so call it before the code under test runs.
func Start(t testing.TB) {

	t.Helper()

	startOnce.Do(func() {
		ln, err := net.Listen(`tcp`, `127.0.0.1:0`)
		if err != nil {
			startErr = err
			return
		}
		address = ln.Addr().String()
		ln.Close()
		startErr = Starter(address)
	})
	if startErr != nil {
		t.Fatalf("start telemetry: %v", startErr)
	}

}

// Find scrapes /metrics and returns the samples named name whose labels include labels, given as
// name, value pairs.
func Find(t testing.TB, name string, labels ...string) []Sample {

	t.Helper()

	if len(labels)%2 != 0 {
		t.Fatalf("labels %v: want name, value pairs", labels)
	}

	resp, err := http.Get(`http://` + address + `/metrics`)
	if err != nil {
		t.Fatalf("scrape: %v", err)
	}
	defer resp.Body.Close()

	samples, err := Parse(resp.Body)
	if err != nil {
		t.Fatalf("scrape: %v", err)
	}

	var found []Sample
	for _, s := range samples {
		if s.Name == name && hasLabels(s, labels) {
			found = append(found, s)
		}
	}

	return found

}

// Value is the sum of the values Find returns: 0 when there's no such series.
func Value(t testing.TB, name string, labels ...string) float64 {

	t.Helper()

	var sum float64
	for _, s := range Find(t, name, labels...) {
		sum += s.Value
	}

	return sum

}

// Buckets returns the upper bounds of histogram name's buckets, +Inf included, for the series with
// labels.
func Buckets(t testing.TB, name string, labels ...string) []float64 {

	t.Helper()

	var bounds []float64
	for _, s := range Find(t, name+`_bucket`, labels...) {
		le, err := strconv.ParseFloat(s.Labels[`le`], 64)
		if err != nil {
			t.Fatalf("%s: bucket bound %q: %v", name, s.Labels[`le`], err)
		}
		bounds = append(bounds, le)
	}

	return bounds

}

// Parse reads the Prometheus text exposition format: comments are skipped, every other line is a sample.
func Parse(r io.Reader) ([]Sample, error) {

	var samples []Sample

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		if line == `` || strings.HasPrefix(line, `#`) {
			continue
		}
		s, err := parseLine(line)
		if err != nil {
			return nil, err
		}
		samples = append(samples, s)
	}

	return samples, scanner.Err()

}

// parseLine reads one sample: name{label="value",...} value
func parseLine(line string) (Sample, error) {

	s := Sample{Labels: map[string]string{}}

	series, value, ok := strings.Cut(line, ` `)
	if i := strings.LastIndex(line, `} `); i >= 0 {
		series, value, ok = line[:i+1], line[i+2:], true
	}
	if !ok {
		return s, fmt.Errorf("sample %q: no value", line)
	}

	v, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return s, fmt.Errorf("sample %q: %w", line, err)
	}
	s.Value = v

	name, rest, hasLabels := strings.Cut(series, `{`)
	s.Name = name
	if !hasLabels {
		return s, nil
	}

	rest = strings.TrimSuffix(rest, `}`)
	for rest != `` {
		label, quoted, ok := strings.Cut(rest, `="`)
		if !ok {
			return s, fmt.Errorf("sample %q: bad labels", line)
		}
		value, tail, err := unquote(quoted)
		if err != nil {
			return s, fmt.Errorf("sample %q: %w", line, err)
		}
		s.Labels[label] = value
		rest = strings.TrimPrefix(tail, `,`)
	}

	return s, nil

}

// unquote reads a label value up to its closing quote, undoing the format's \\, \" and \n escapes,
// and returns the value and what follows the quote.
func unquote(s string) (value, tail string, err error) {

	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			return b.String(), s[i+1:], nil
		case '\\':
			if i++; i == len(s) {
				return ``, ``, fmt.Errorf("unterminated escape")
			}
			if s[i] == 'n' {
				b.WriteByte('\n')
			} else {
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(c)
		}
	}

	return ``, ``, fmt.Errorf("unterminated label value")

}

func hasLabels(s Sample, labels []string) bool {

	for i := 0; i < len(labels); i += 2 {
		if s.Labels[labels[i]] != labels[i+1] {
			return false
		}
	}

	return true

}
