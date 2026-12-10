package status

import (
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

var names = map[Status]string{
	New:       `NEW`,
	Accepted:  `ACCEPTED`,
	Running:   `RUNNING`,
	Failed:    `FAILED`,
	Killed:    `KILLED`,
	Succeeded: `SUCCEEDED`,
	Canceling: `CANCELING`,
	Canceled:  `CANCELED`,
}

func TestMarshalJSON(t *testing.T) {
	for s, name := range names {
		got, err := json.Marshal(&s)
		if err != nil || string(got) != `"`+name+`"` {
			t.Errorf("marshal %d = %s, %v; want %q", s, got, err, name)
		}
	}

	unknown := Status(99)
	if _, err := json.Marshal(&unknown); err == nil {
		t.Errorf("marshal of unknown status 99: no error")
	}
}

func TestUnmarshalYAML(t *testing.T) {
	for s, name := range names {
		for _, spelling := range []string{name, `x` + name[1:]} {
			var v struct {
				Status Status `yaml:"status"`
			}
			err := yaml.Unmarshal([]byte(`status: `+spelling), &v)
			if spelling == name && (err != nil || v.Status != s) {
				t.Errorf("yaml %q = %d, %v; want %d", spelling, v.Status, err, s)
			}
			if spelling != name && err == nil {
				t.Errorf("yaml %q: no error for an unknown status", spelling)
			}
		}
	}

	var v struct {
		Status Status `yaml:"status"`
	}
	if err := yaml.Unmarshal([]byte(`status: succeeded`), &v); err != nil || v.Status != Succeeded {
		t.Errorf("yaml lower-case succeeded = %d, %v; want Succeeded", v.Status, err)
	}
}

func TestNames(t *testing.T) {
	want := []string{`ACCEPTED`, `CANCELED`, `CANCELING`, `FAILED`, `KILLED`, `NEW`, `RUNNING`, `SUCCEEDED`}
	if got := Names(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestIsFinal(t *testing.T) {
	final := map[Status]bool{Failed: true, Killed: true, Succeeded: true, Canceled: true}
	for _, s := range []Status{New, Accepted, Running, Failed, Killed, Succeeded, Canceling, Canceled} {
		if got := s.IsFinal(); got != final[s] {
			t.Errorf("Status(%d).IsFinal() = %v, want %v", s, got, final[s])
		}
	}
}
