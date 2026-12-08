package heimdall

import (
	"errors"
	"reflect"
	"testing"

	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

// The query string of GET /commands and GET /clusters becomes the store's typed query. Status names
// are matched as everywhere else in the API: in any case, and an unknown one is the client's mistake.
func TestCatalogFilterQuery(t *testing.T) {

	tests := []struct {
		name    string
		filter  catalogFilter
		want    plugin.CatalogQuery
		wantErr error
	}{
		{`empty matches everything`, catalogFilter{}, plugin.CatalogQuery{}, nil},
		{`patterns`, catalogFilter{ID: `a%`, Name: `b_`, Version: `1`, Username: `bob`, Plugin: `shell`},
			plugin.CatalogQuery{ID: `a%`, Name: `b_`, Version: `1`, User: `bob`, Plugin: `shell`}, nil},
		{`status list`, catalogFilter{Status: `ACTIVE,INACTIVE`}, plugin.CatalogQuery{Statuses: []status.Status{status.Active, status.Inactive}}, nil},
		{`status names in any case, with spaces`, catalogFilter{Status: ` active , Deleted,`}, plugin.CatalogQuery{Statuses: []status.Status{status.Active, status.Deleted}}, nil},
		{`unknown status`, catalogFilter{Status: `ACTIVE,NOPE`}, plugin.CatalogQuery{}, ErrBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.filter.query()
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("got %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}

}
