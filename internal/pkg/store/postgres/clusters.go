package postgres

import (
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/hladush/go-telemetry/pkg/telemetry"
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
	reconcileClustersMethod   = telemetry.NewMethod("db_connection", "reconcile_clusters")
	getClusterStatusesMethod  = telemetry.NewMethod("db_connection", "get_cluster_statuses")
	purgeClustersMethod       = telemetry.NewMethod("db_connection", "purge_deleted_clusters")
	getClusterMethod          = telemetry.NewMethod("db_connection", "get_cluster")
	getClusterStatusMethod    = telemetry.NewMethod("db_connection", "get_cluster_status")
	updateClusterStatusMethod = telemetry.NewMethod("db_connection", "update_cluster_status")
	getClustersMethod         = telemetry.NewMethod("db_connection", "get_clusters")
)

// clusterStore keeps clusters: plugin.ClusterStore.
type clusterStore struct {
	db *Database
}

func (s *clusterStore) Reconcile(ctx context.Context, configured []*cluster.Cluster) error {

	defer reconcileClustersMethod.RecordLatency(time.Now())
	reconcileClustersMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		reconcileClustersMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	// in id order, so replicas reconciling at once lock rows in the same order and can't deadlock
	sorted := slices.SortedFunc(slices.Values(configured), func(a, b *cluster.Cluster) int { return strings.Compare(a.ID, b.ID) })
	ids := make([]string, len(sorted))
	for i, c := range sorted {
		if err := upsertCluster(sess, c); err != nil {
			reconcileClustersMethod.LogAndCountError(err, "upsert")
			return err
		}
		ids[i] = c.ID
	}

	if _, err := sess.Exec(queryClusterMarkDeleted, pq.Array(ids)); err != nil {
		reconcileClustersMethod.LogAndCountError(err, "mark_deleted")
		return err
	}

	if err := sess.Commit(); err != nil {
		reconcileClustersMethod.LogAndCountError(err, "commit")
		return err
	}

	reconcileClustersMethod.CountSuccess()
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

	defer getClusterStatusesMethod.RecordLatency(time.Now())
	getClusterStatusesMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getClusterStatusesMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryClusterStatusesSelect)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	statuses := map[string]status.Status{}
	for rows.Next() {
		var id string
		var st status.Status
		if err := rows.Scan(&id, &st); err != nil {
			return nil, err
		}
		statuses[id] = st
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	getClusterStatusesMethod.CountSuccess()
	return statuses, nil

}

func (s *clusterStore) Get(ctx context.Context, id string) (*cluster.Cluster, error) {

	defer getClusterMethod.RecordLatency(time.Now())
	getClusterMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getClusterMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryClusterSelect, id)
	if err != nil {
		return nil, err
	}

	r := &cluster.Cluster{Object: object.Object{ID: id}}
	var clusterContext string
	if err := row.Scan(&r.SystemID, &r.Status, &r.Name, &r.Version, &r.Description, &clusterContext,
		&r.User, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, notFound(err, `cluster`, id)
	}

	if err := clusterParseContextAndTags(r, clusterContext, sess); err != nil {
		getClusterMethod.LogAndCountError(err, "cluster_parse_context_and_tags")
		return nil, err
	}

	getClusterMethod.CountSuccess()
	return r, nil

}

func (s *clusterStore) GetStatus(ctx context.Context, id string) (*cluster.Cluster, error) {

	defer getClusterStatusMethod.RecordLatency(time.Now())
	getClusterStatusMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getClusterStatusMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryClusterStatusSelect, id)
	if err != nil {
		return nil, err
	}

	r := &cluster.Cluster{}
	if err := row.Scan(&r.Status, &r.UpdatedAt); err != nil {
		return nil, notFound(err, `cluster`, id)
	}

	getClusterStatusMethod.CountSuccess()
	return r, nil

}

func (s *clusterStore) SetStatus(ctx context.Context, id string, st status.Status, user string) error {

	defer updateClusterStatusMethod.RecordLatency(time.Now())
	updateClusterStatusMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		updateClusterStatusMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	rowsAffected, err := sess.Exec(queryClusterStatusUpdate, id, st, user)
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		// unknown, or DELETED: the update skips DELETED rows
		return deletedOrMissing(sess, queryClusterStatusSelect, `cluster`, id)
	}

	updateClusterStatusMethod.CountSuccess()
	return nil

}

func (s *clusterStore) List(ctx context.Context, q plugin.CatalogQuery) ([]*cluster.Cluster, error) {

	defer getClustersMethod.RecordLatency(time.Now())
	getClustersMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getClustersMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryClustersList, q.ID, q.Name, q.Version, q.User, intArray(q.Statuses))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]*cluster.Cluster, 0, 100)
	for rows.Next() {

		clusterContext := ``
		r := &cluster.Cluster{}

		if err := rows.Scan(&r.SystemID, &r.Status, &r.ID, &r.Name, &r.Version, &r.Description,
			&clusterContext, &r.User, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}

		if err := clusterParseContextAndTags(r, clusterContext, sess); err != nil {
			return nil, err
		}

		result = append(result, r)

	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	getClustersMethod.CountSuccess()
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

	defer purgeClustersMethod.RecordLatency(time.Now())
	purgeClustersMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		purgeClustersMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	// one statement: the rows and their tags go together
	if _, err := sess.Exec(queryClusterPurgeDeleted, before.Unix()); err != nil {
		purgeClustersMethod.LogAndCountError(err, "purge")
		return err
	}

	purgeClustersMethod.CountSuccess()
	return nil

}
