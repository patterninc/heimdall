package database

import (
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// testQuery mirrors the real list queries: an optional where clause.
const testQuery = `select * from t{{ if .Clause }} where {{ .Clause }}{{ end }}`

var testConfig = &FilterConfig{
	Join: ` and `,
	Parameters: map[string]*FilterParameter{
		`name`:     {Value: `name like $%d`},
		`username`: {Value: `username like $%d`},
		`status`: {
			IsSlice: true,
			Item:    `$%d`,
			Join:    `, `,
			Value:   `status in ({{ .Slice }})`,
		},
	},
}

func TestRenderSingleFilters(t *testing.T) {
	tests := []struct {
		name      string
		filter    Filter
		prior     []any // args the caller already bound
		wantQuery string
		wantArgs  []any
	}{
		{
			name:      `no filters`,
			filter:    Filter{},
			wantQuery: `select * from t`,
		},
		{
			name:      `unknown keys never reach SQL`,
			filter:    Filter{`1=1; drop table t; --`: `x`, `password`: `y`},
			wantQuery: `select * from t`,
		},
		{
			name:      `value is bound, not interpolated`,
			filter:    Filter{`name`: `x'; drop table t; --`},
			wantQuery: `select * from t where name like $1`,
			wantArgs:  []any{`x'; drop table t; --`},
		},
		{
			name:      `placeholders continue after prior args`,
			filter:    Filter{`name`: `a`},
			prior:     []any{`p1`, `p2`},
			wantQuery: `select * from t where name like $3`,
			wantArgs:  []any{`p1`, `p2`, `a`},
		},
		{
			name:      `slice expands and joins`,
			filter:    Filter{`status`: `NEW,RUNNING`},
			wantQuery: `select * from t where status in ($1, $2)`,
			wantArgs:  []any{`NEW`, `RUNNING`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, args, err := tt.filter.Render(testQuery, testConfig, tt.prior...)
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			if query != tt.wantQuery {
				t.Errorf("query = %q, want %q", query, tt.wantQuery)
			}
			if len(args) != 0 || len(tt.wantArgs) != 0 {
				if !reflect.DeepEqual(args, tt.wantArgs) {
					t.Errorf("args = %#v, want %#v", args, tt.wantArgs)
				}
			}
		})
	}
}

// Filter is a map, so condition order varies between calls; what must hold is that every
// placeholder binds the value of its own filter.
func TestRenderPlaceholdersMatchValues(t *testing.T) {
	filter := Filter{`name`: `job-a`, `username`: `alice`, `status`: `NEW,FAILED`}
	want := map[string][]string{`name`: {`job-a`}, `username`: {`alice`}, `status`: {`NEW`, `FAILED`}}

	query, args, err := filter.Render(testQuery, testConfig, `prior`)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if len(args) != 5 || args[0] != `prior` {
		t.Fatalf("args = %#v, want the prior arg first and 4 filter values", args)
	}

	clause := strings.TrimPrefix(query, `select * from t where `)
	conditions := strings.Split(clause, ` and `)
	if len(conditions) != 3 {
		t.Fatalf("query %q: want 3 conditions", query)
	}

	placeholder := regexp.MustCompile(`\$(\d+)`)
	for _, cond := range conditions {
		column := strings.Fields(cond)[0]
		var got []string
		for _, m := range placeholder.FindAllStringSubmatch(cond, -1) {
			n, _ := strconv.Atoi(m[1])
			got = append(got, fmt.Sprint(args[n-1]))
		}
		if !reflect.DeepEqual(got, want[column]) {
			t.Errorf("condition %q binds %v, want %v", cond, got, want[column])
		}
	}
}

func TestRenderTemplateErrors(t *testing.T) {
	if _, _, err := (&Filter{}).Render(`select {{ .Clause`, testConfig); err == nil {
		t.Errorf("Render with a broken query template: no error")
	}

	broken := &FilterConfig{Parameters: map[string]*FilterParameter{
		`status`: {IsSlice: true, Item: `$%d`, Join: `, `, Value: `status in ({{ .Slice }`},
	}}
	if _, _, err := (&Filter{`status`: `NEW`}).Render(testQuery, broken); err == nil {
		t.Errorf("Render with a broken slice template: no error")
	}
}

// WHAT: Render must not share a template between calls. In filter.go, drop the package-level
// queryTemplateParser / sliceTemplateParser and parse per call, or cache parsed templates by text:
//
//	var parsedTemplates sync.Map // template text -> *template.Template
//	func parse(text string) (*template.Template, error) {
//		if t, ok := parsedTemplates.Load(text); ok { return t.(*template.Template), nil }
//		t, err := template.New(``).Parse(text)
//		if err != nil { return nil, err }
//		parsedTemplates.Store(text, t)
//		return t, nil
//	}
//
// WHY: every call Parses into the same *template.Template and then Executes it. Two concurrent
// list requests (GET /jobs and GET /commands) race on it, and one can execute the other's query
// text: the client gets rows from the wrong table, or a query with the wrong placeholders.
// Production serves requests concurrently, so this is live, not theoretical.
func TestWantFilterRenderConcurrent(t *testing.T) {
	t.Skip("want: concurrent Render calls don't share a template")

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			table := fmt.Sprintf("t%d", i%2) // two "endpoints", alternating
			queryTemplate := `select * from ` + table + `{{ if .Clause }} where {{ .Clause }}{{ end }}`
			<-start
			for range 20 {
				query, _, err := (&Filter{`name`: `a`}).Render(queryTemplate, testConfig)
				if err != nil {
					t.Errorf("Render: %v", err)
					return
				}
				if want := `select * from ` + table + ` where name like $1`; query != want {
					t.Errorf("Render for %s returned %q", table, query)
					return
				}
			}
		}()
	}
	close(start)
	wg.Wait()
}
