package status

import (
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestMarshalJSON(t *testing.T) {
	for s, want := range map[Status]string{Active: `"ACTIVE"`, Inactive: `"INACTIVE"`, Deleted: `"DELETED"`} {
		got, err := json.Marshal(&s)
		if err != nil || string(got) != want {
			t.Errorf("marshal %d = %s, %v; want %s", s, got, err, want)
		}
	}

	unknown := Status(99)
	if _, err := json.Marshal(&unknown); err == nil {
		t.Errorf("marshal of unknown status 99: no error")
	}
}

func TestUnmarshal(t *testing.T) {
	tests := []struct {
		in      string
		want    Status
		wantErr bool
	}{
		{in: `active`, want: Active},
		{in: `INACTIVE`, want: Inactive},
		{in: `Deleted`, want: Deleted},
		{in: `archived`, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(`json/`+tt.in, func(t *testing.T) {
			var s Status
			err := json.Unmarshal([]byte(`"`+tt.in+`"`), &s)
			if (err != nil) != tt.wantErr || s != tt.want {
				t.Errorf("json %q = %d, %v; want %d, error %v", tt.in, s, err, tt.want, tt.wantErr)
			}
		})
		t.Run(`yaml/`+tt.in, func(t *testing.T) {
			var v struct {
				Status Status `yaml:"status"`
			}
			err := yaml.Unmarshal([]byte(`status: `+tt.in), &v)
			if (err != nil) != tt.wantErr || v.Status != tt.want {
				t.Errorf("yaml %q = %d, %v; want %d, error %v", tt.in, v.Status, err, tt.want, tt.wantErr)
			}
		})
	}

	t.Run(`json number`, func(t *testing.T) {
		var s Status
		if err := json.Unmarshal([]byte(`1`), &s); err == nil {
			t.Errorf("json 1 = %d, want an error: statuses are names", s)
		}
	})
}

func TestNames(t *testing.T) {
	want := []string{`ACTIVE`, `DELETED`, `INACTIVE`}
	if got := Names(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
