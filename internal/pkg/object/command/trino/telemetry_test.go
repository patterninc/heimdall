package trino

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/job"
	"github.com/patterninc/heimdall/pkg/plugin"
	"github.com/patterninc/heimdall/test/pkg/telemetrytest"
)

const (
	methodSuccess = `heimdall_method_counter_success_total`
	methodErrors  = `heimdall_method_counter_errors_total`
)

// Every access check records exactly one outcome: allowed, warned (the query runs, the job's stderr
// says which rbac would deny it), denied (the check worked and said no), or a check_query error
// when the check itself couldn't run.
func TestCheckAccessTelemetry(t *testing.T) {

	telemetrytest.Start(t)

	series := []string{`package`, `object/command/trino`, `method`, `checkAccess`}
	outcomes := map[string][]string{
		`ok`:          {methodSuccess, `tag`, `ok`},
		`warned`:      {methodSuccess, `tag`, `warned`},
		`denied`:      {methodSuccess, `tag`, `denied`},
		`check_query`: {methodErrors, `error`, `check_query`},
	}

	tests := []struct {
		name string
		rbac *cluster.RBAC
		want string // the one outcome recorded
	}{
		{`allowed`, &cluster.RBAC{Name: `lake`, OnDeny: cluster.OnDenyBlock, AccessChecker: fixedVerdict(true)}, `ok`},
		{`denied, warn`, &cluster.RBAC{Name: `lake`, OnDeny: cluster.OnDenyWarn, AccessChecker: fixedVerdict(false)}, `warned`},
		{`denied, block`, &cluster.RBAC{Name: `lake`, OnDeny: cluster.OnDenyBlock, AccessChecker: fixedVerdict(false)}, `denied`},
		{`check fails`, &cluster.RBAC{Name: `lake`, OnDeny: cluster.OnDenyBlock}, `check_query`}, // not built
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			count := func(outcome string) float64 {
				o := outcomes[outcome]
				return telemetrytest.Value(t, o[0], append(append([]string{}, series...), o[1:]...)...)
			}
			before := map[string]float64{}
			for outcome := range outcomes {
				before[outcome] = count(outcome)
			}

			stderr, err := os.Create(filepath.Join(t.TempDir(), `stderr`))
			if err != nil {
				t.Fatal(err)
			}
			defer stderr.Close()
			j := &job.Job{}
			j.ID, j.User = `job-1`, `alice`

			checkAccess(t.Context(), &plugin.Runtime{Stderr: stderr}, j, &cluster.Cluster{RBACs: []*cluster.RBAC{tt.rbac}}, `select 1`)

			for outcome := range outcomes {
				want := 0.0
				if outcome == tt.want {
					want = 1
				}
				if got := count(outcome) - before[outcome]; got != want {
					t.Errorf("%s went up by %v, want %v", outcome, got, want)
				}
			}
		})
	}

}
