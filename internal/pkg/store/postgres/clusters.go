package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/patterninc/heimdall/pkg/object"
	"github.com/patterninc/heimdall/pkg/object/cluster"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

//go:embed queries/cluster/upsert.sql
var queryClusterUpsert string

//go:embed queries/cluster/mark_deleted.sql
var queryClusterMarkDeleted string

//go:embed queries/cluster/statuses_select.sql
var queryClusterStatusesSelect string

//go:embed queries/cluster/purge_deleted.sql
var queryClusterPurgeDeleted string

//go:embed queries/cluster/select.sql
var queryClusterSelect string

//go:embed queries/cluster/status_select.sql
var queryClusterStatusSelect string

//go:embed queries/cluster/status_update.sql
var queryClusterStatusUpdate string

//go:embed queries/cluster/tags_delete.sql
var queryClusterTagsDelete string

//go:embed queries/cluster/tags_insert.sql
var queryClusterTagsInsert string

//go:embed queries/cluster/list.sql
var queryClustersList string

//go:embed queries/cluster/tags_select.sql
var queryClusterTagsSelect string

var (
	telemetryClusterStoreReconcile    = telemetryPackage.Method(`clusterStoreReconcile`)
	telemetryClusterStoreStatuses     = telemetryPackage.Method(`clusterStoreStatuses`)
	telemetryClusterStoreGet          = telemetryPackage.Method(`clusterStoreGet`)
	telemetryClusterStoreGetStatus    = telemetryPackage.Method(`clusterStoreGetStatus`)
	telemetryClusterStoreSetStatus    = telemetryPackage.Method(`clusterStoreSetStatus`)
	telemetryClusterStoreList         = telemetryPackage.Method(`clusterStoreList`)
	telemetryClusterStorePurgeDeleted = telemetryPackage.Method(`clusterStorePurgeDeleted`)
)

// clusterStore keeps clusters: plugin.ClusterStore.
type clusterStore struct {
	db *Database
}

func (s *clusterStore) Reconcile(ctx context.Context, configured []*cluster.Cluster) error {

	defer telemetryClusterStoreReconcile.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		telemetryClusterStoreReconcile.Error("new_session")
		return err
	}
	defer sess.Close()

	// in id order, so replicas reconciling at once lock rows in the same order and can't deadlock
	sorted := slices.SortedFunc(slices.Values(configured), func(a, b *cluster.Cluster) int { return strings.Compare(a.ID, b.ID) })
	ids := make([]string, len(sorted))
	for i, c := range sorted {
		if err := upsertCluster(sess, c); err != nil {
			telemetryClusterStoreReconcile.Error("upsert")
			return err
		}
		ids[i] = c.ID
	}

	if _, err := sess.Exec(queryClusterMarkDeleted, pq.Array(ids)); err != nil {
		telemetryClusterStoreReconcile.Error("mark_deleted")
		return err
	}

	if err := sess.Commit(); err != nil {
		telemetryClusterStoreReconcile.Error("commit")
		return err
	}

	telemetryClusterStoreReconcile.Success()

	return nil

}

// upsertCluster records a configured cluster's definition and tags. Its status is set only when the row is
// new or DELETED: otherwise the status the store has wins.
func upsertCluster(sess *Session, c *cluster.Cluster) error {

	clusterID, err := sess.InsertRow(queryClusterUpsert, c.Status, c.ID, c.Name, c.Version, c.Description, c.Context.String(), c.User)
	if err != nil {
		return err
	}

	if err := replaceSet(sess, queryClusterTagsDelete, queryClusterTagsInsert, clusterID, c.Tags.SliceAny()); err != nil {
		return err
	}

	return nil

}

func (s *clusterStore) Statuses(ctx context.Context) (map[string]status.Status, error) {

	defer telemetryClusterStoreStatuses.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryClusterStoreStatuses.Error("new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryClusterStatusesSelect)
	if err != nil {
		telemetryClusterStoreStatuses.Error("query")
		return nil, err
	}
	defer rows.Close()

	statuses := map[string]status.Status{}
	for rows.Next() {
		var id string
		var st status.Status
		if err := rows.Scan(&id, &st); err != nil {
			telemetryClusterStoreStatuses.Error("scan")
			return nil, err
		}
		statuses[id] = st
	}
	if err := rows.Err(); err != nil {
		telemetryClusterStoreStatuses.Error("rows")
		return nil, err
	}

	telemetryClusterStoreStatuses.Success()

	return statuses, nil

}

func (s *clusterStore) Get(ctx context.Context, id string) (*cluster.Cluster, error) {

	defer telemetryClusterStoreGet.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryClusterStoreGet.Error("new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryClusterSelect, id)
	if err != nil {
		telemetryClusterStoreGet.Error("query")
		return nil, err
	}

	r := &cluster.Cluster{Object: object.Object{ID: id}}
	var clusterContext string
	if err := row.Scan(&r.SystemID, &r.Status, &r.Name, &r.Version, &r.Description, &clusterContext,
		&r.User, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, notFound(err, `cluster`, id)
	}

	if err := clusterParseContextAndTags(r, clusterContext, sess); err != nil {
		telemetryClusterStoreGet.Error("cluster_parse_context_and_tags")
		return nil, err
	}

	telemetryClusterStoreGet.Success()

	return r, nil

}

func (s *clusterStore) GetStatus(ctx context.Context, id string) (*cluster.Cluster, error) {

	defer telemetryClusterStoreGetStatus.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryClusterStoreGetStatus.Error("new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryClusterStatusSelect, id)
	if err != nil {
		telemetryClusterStoreGetStatus.Error("query")
		return nil, err
	}

	r := &cluster.Cluster{}
	if err := row.Scan(&r.Status, &r.UpdatedAt); err != nil {
		return nil, notFound(err, `cluster`, id)
	}

	telemetryClusterStoreGetStatus.Success()

	return r, nil

}

func (s *clusterStore) SetStatus(ctx context.Context, id string, st status.Status, user string) error {

	defer telemetryClusterStoreSetStatus.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryClusterStoreSetStatus.Error("new_session")
		return err
	}
	defer sess.Close()

	rowsAffected, err := sess.Exec(queryClusterStatusUpdate, id, st, user)
	if err != nil {
		telemetryClusterStoreSetStatus.Error("update")
		return err
	}
	if rowsAffected == 0 {
		// unknown, or DELETED: the update skips DELETED rows
		return deletedOrMissing(sess, queryClusterStatusSelect, `cluster`, id)
	}

	telemetryClusterStoreSetStatus.Success()

	return nil

}

func (s *clusterStore) List(ctx context.Context, q plugin.CatalogQuery) ([]*cluster.Cluster, error) {

	defer telemetryClusterStoreList.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryClusterStoreList.Error("new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryClustersList, q.ID, q.Name, q.Version, q.User, intArray(q.Statuses))
	if err != nil {
		telemetryClusterStoreList.Error("query")
		return nil, err
	}
	defer rows.Close()

	result := make([]*cluster.Cluster, 0, 100)
	for rows.Next() {

		clusterContext := ``
		r := &cluster.Cluster{}

		if err := rows.Scan(&r.SystemID, &r.Status, &r.ID, &r.Name, &r.Version, &r.Description,
			&clusterContext, &r.User, &r.CreatedAt, &r.UpdatedAt); err != nil {
			telemetryClusterStoreList.Error("scan")
			return nil, err
		}

		if err := clusterParseContextAndTags(r, clusterContext, sess); err != nil {
			telemetryClusterStoreList.Error("cluster_parse_context_and_tags")
			return nil, err
		}

		result = append(result, r)

	}
	if err := rows.Err(); err != nil {
		telemetryClusterStoreList.Error("rows")
		return nil, err
	}

	telemetryClusterStoreList.Success()

	return result, nil

}

func clusterParseContextAndTags(c *cluster.Cluster, clusterContext string, sess *Session) (err error) {

	if clusterContext != `` {
		if err = json.Unmarshal([]byte(clusterContext), &c.Context); err != nil {
			return err
		}
	}

	if c.Tags, err = sess.SelectSet(queryClusterTagsSelect, c.SystemID); err != nil {
		return err
	}

	return nil

}

func (s *clusterStore) PurgeDeleted(ctx context.Context, before time.Time) error {

	defer telemetryClusterStorePurgeDeleted.Latency(time.Now())

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		telemetryClusterStorePurgeDeleted.Error("new_session")
		return err
	}
	defer sess.Close()

	// one statement: the rows and their tags go together
	if _, err := sess.Exec(queryClusterPurgeDeleted, before.Unix()); err != nil {
		telemetryClusterStorePurgeDeleted.Error("purge")
		return err
	}

	telemetryClusterStorePurgeDeleted.Success()

	return nil

}
