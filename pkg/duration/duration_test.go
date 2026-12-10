package duration

import (
	"encoding/json"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		json    string
		want    time.Duration
		wantErr bool
	}{
		{name: `seconds`, yaml: `15s`, json: `"15s"`, want: 15 * time.Second},
		{name: `compound`, yaml: `1h30m`, json: `"1h30m"`, want: 90 * time.Minute},
		{name: `bare number`, yaml: `15`, json: `15`, wantErr: true},
		{name: `garbage`, yaml: `soon`, json: `"soon"`, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(`yaml/`+tt.name, func(t *testing.T) {
			var v struct {
				D Duration `yaml:"d"`
			}
			err := yaml.Unmarshal([]byte(`d: `+tt.yaml), &v)
			if (err != nil) != tt.wantErr || time.Duration(v.D) != tt.want {
				t.Errorf("yaml %q = %v, %v; want %v, error %v", tt.yaml, time.Duration(v.D), err, tt.want, tt.wantErr)
			}
		})
		t.Run(`json/`+tt.name, func(t *testing.T) {
			var d Duration
			err := json.Unmarshal([]byte(tt.json), &d)
			if (err != nil) != tt.wantErr || time.Duration(d) != tt.want {
				t.Errorf("json %s = %v, %v; want %v, error %v", tt.json, time.Duration(d), err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestMarshalJSONRoundTrip(t *testing.T) {
	data, err := json.Marshal(Duration(90 * time.Second))
	if err != nil || string(data) != `"1m30s"` {
		t.Fatalf("marshal = %s, %v; want \"1m30s\"", data, err)
	}
	var back Duration
	if err := json.Unmarshal(data, &back); err != nil || time.Duration(back) != 90*time.Second {
		t.Errorf("round trip = %v, %v; want 1m30s", time.Duration(back), err)
	}
}
