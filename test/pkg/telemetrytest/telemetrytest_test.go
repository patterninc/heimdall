package telemetrytest

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {

	exposition := `# HELP heimdall_job_duration_microseconds Method execution duration in microseconds
# TYPE heimdall_job_duration_microseconds histogram
heimdall_job_duration_microseconds_bucket{cluster="c, 1",command="say \"hi\"",le="1e+06"} 2
heimdall_job_duration_microseconds_bucket{cluster="c, 1",command="say \"hi\"",le="+Inf"} 3
heimdall_up 1

heimdall_lines{text="a\\b\nc"} 4.5
`

	got, err := Parse(strings.NewReader(exposition))
	if err != nil {
		t.Fatal(err)
	}

	want := []Sample{
		{`heimdall_job_duration_microseconds_bucket`, map[string]string{`cluster`: `c, 1`, `command`: `say "hi"`, `le`: `1e+06`}, 2},
		{`heimdall_job_duration_microseconds_bucket`, map[string]string{`cluster`: `c, 1`, `command`: `say "hi"`, `le`: `+Inf`}, 3},
		{`heimdall_up`, map[string]string{}, 1},
		{`heimdall_lines`, map[string]string{`text`: "a\\b\nc"}, 4.5},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

}

func TestParseRejects(t *testing.T) {

	for name, line := range map[string]string{
		`no value`:        `heimdall_up`,
		`bad value`:       `heimdall_up one`,
		`unterminated`:    `heimdall_up{a="b} 1`,
		`no label quotes`: `heimdall_up{a=b} 1`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(strings.NewReader(line)); err == nil {
				t.Errorf("%q parsed", line)
			}
		})
	}

}
