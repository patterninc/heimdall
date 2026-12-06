package e2e

import (
	"net/http"
	"net/url"
	"testing"
)

// TestListJobs checks /jobs filters and keyset pagination.
func TestListJobs(t *testing.T) {
	c := newClient(t)

	// two jobs sharing a name no other run uses
	name := uniqueName(t)
	first := c.submitJob(t, pingJob(name))
	second := c.submitJob(t, pingJob(name))

	list := func(t *testing.T, query url.Values) listResponse[jobResponse] {
		t.Helper()
		return decode[listResponse[jobResponse]](t, c.mustDo(t, http.MethodGet, `/jobs?`+query.Encode(), nil, http.StatusOK))
	}

	t.Run(`by name`, func(t *testing.T) {
		got := list(t, url.Values{`name`: {name}})
		ids := map[string]bool{}
		for _, j := range got.Data {
			ids[j.ID] = true
		}
		if len(got.Data) != 2 || !ids[first.ID] || !ids[second.ID] {
			t.Errorf("GET /jobs?name=%s returned %+v, want jobs %s and %s", name, got.Data, first.ID, second.ID)
		}
	})

	t.Run(`by username`, func(t *testing.T) {
		got := list(t, url.Values{`username`: {testUser}})
		if len(got.Data) == 0 {
			t.Fatalf("GET /jobs?username=%s returned no jobs", testUser)
		}
		for _, j := range got.Data {
			if j.User != testUser {
				t.Errorf("GET /jobs?username=%s returned a job of %s", testUser, j.User)
			}
		}
	})

	t.Run(`paging`, func(t *testing.T) {
		page1 := list(t, url.Values{`name`: {name}, `limit`: {`1`}})
		if len(page1.Data) != 1 || !page1.HasMore || page1.NextCursor == `` {
			t.Fatalf("page 1 = %+v, want 1 job, has_more and a next_cursor", page1)
		}

		page2 := list(t, url.Values{`name`: {name}, `limit`: {`1`}, `cursor`: {page1.NextCursor}})
		if len(page2.Data) != 1 || page2.HasMore {
			t.Fatalf("page 2 = %+v, want 1 job and no more", page2)
		}
		if page2.Data[0].ID == page1.Data[0].ID {
			t.Errorf("page 2 repeats job %s from page 1", page1.Data[0].ID)
		}
	})
}

// A malformed /jobs cursor returns 400. It used to return 500: a stale or hand-edited cursor is the
// client's mistake, and as a server error it hid real ones and pointed the client at the wrong fix.
func TestBadCursorReturns400(t *testing.T) {
	c := newClient(t)

	c.mustDo(t, http.MethodGet, `/jobs?cursor=not-a-cursor`, nil, http.StatusBadRequest)
}
