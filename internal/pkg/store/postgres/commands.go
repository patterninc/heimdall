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
	"github.com/patterninc/heimdall/pkg/object/command"
	"github.com/patterninc/heimdall/pkg/object/status"
	"github.com/patterninc/heimdall/pkg/plugin"
)

//go:embed queries/command/upsert.sql
var queryCommandUpsert string

//go:embed queries/command/mark_deleted.sql
var queryCommandMarkDeleted string

//go:embed queries/command/statuses_select.sql
var queryCommandStatusesSelect string

//go:embed queries/command/purge_deleted.sql
var queryCommandPurgeDeleted string

//go:embed queries/command/select.sql
var queryCommandSelect string

//go:embed queries/command/status_select.sql
var queryCommandStatusSelect string

//go:embed queries/command/status_update.sql
var queryCommandStatusUpdate string

//go:embed queries/command/tags_delete.sql
var queryCommandTagsDelete string

//go:embed queries/command/tags_insert.sql
var queryCommandTagsInsert string

//go:embed queries/command/cluster_tags_delete.sql
var queryCommandClusterTagsDelete string

//go:embed queries/command/cluster_tags_insert.sql
var queryCommandClusterTagsInsert string

//go:embed queries/command/list.sql
var queryCommandsList string

//go:embed queries/command/tags_select.sql
var queryCommandTagsSelect string

//go:embed queries/command/cluster_tags_select.sql
var queryCommandClusterTagsSelect string

var (
	reconcileCommandsMethod   = telemetry.NewMethod("db_connection", "reconcile_commands")
	getCommandStatusesMethod  = telemetry.NewMethod("db_connection", "get_command_statuses")
	purgeCommandsMethod       = telemetry.NewMethod("db_connection", "purge_deleted_commands")
	getCommandMethod          = telemetry.NewMethod("db_connection", "get_command")
	getCommandStatusMethod    = telemetry.NewMethod("db_connection", "get_command_status")
	updateCommandStatusMethod = telemetry.NewMethod("db_connection", "update_command_status")
	getCommandsMethod         = telemetry.NewMethod("db_connection", "get_commands")
)

// commandStore keeps commands: plugin.CommandStore.
type commandStore struct {
	db *Database
}

func (s *commandStore) Reconcile(ctx context.Context, configured []*command.Command) error {

	defer reconcileCommandsMethod.RecordLatency(time.Now())
	reconcileCommandsMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, true)
	if err != nil {
		reconcileCommandsMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	// in id order, so replicas reconciling at once lock rows in the same order and can't deadlock
	sorted := slices.SortedFunc(slices.Values(configured), func(a, b *command.Command) int { return strings.Compare(a.ID, b.ID) })
	ids := make([]string, len(sorted))
	for i, c := range sorted {
		if err := upsertCommand(sess, c); err != nil {
			reconcileCommandsMethod.LogAndCountError(err, "upsert")
			return err
		}
		ids[i] = c.ID
	}

	if _, err := sess.Exec(queryCommandMarkDeleted, pq.Array(ids)); err != nil {
		reconcileCommandsMethod.LogAndCountError(err, "mark_deleted")
		return err
	}

	if err := sess.Commit(); err != nil {
		reconcileCommandsMethod.LogAndCountError(err, "commit")
		return err
	}

	reconcileCommandsMethod.CountSuccess()
	return nil

}

// upsertCommand records a configured command's definition and tags. Its status is set only when the row is
// new or DELETED: otherwise the status the store has wins.
func upsertCommand(sess *Session, c *command.Command) error {

	commandID, err := sess.InsertRow(queryCommandUpsert, c.Status, c.ID, c.Name, c.Version, c.Plugin, c.Description, c.Context.String(), c.User, c.IsSync)
	if err != nil {
		return err
	}

	if err := replaceSet(sess, queryCommandTagsDelete, queryCommandTagsInsert, commandID, c.Tags.SliceAny()); err != nil {
		return err
	}
	if err := replaceSet(sess, queryCommandClusterTagsDelete, queryCommandClusterTagsInsert, commandID, c.ClusterTags.SliceAny()); err != nil {
		return err
	}

	return nil

}

func (s *commandStore) Statuses(ctx context.Context) (map[string]status.Status, error) {

	defer getCommandStatusesMethod.RecordLatency(time.Now())
	getCommandStatusesMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getCommandStatusesMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryCommandStatusesSelect)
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

	getCommandStatusesMethod.CountSuccess()
	return statuses, nil

}

func (s *commandStore) Get(ctx context.Context, id string) (*command.Command, error) {

	defer getCommandMethod.RecordLatency(time.Now())
	getCommandMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getCommandMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryCommandSelect, id)
	if err != nil {
		return nil, err
	}

	r := &command.Command{Object: object.Object{ID: id}}
	var commandContext string
	if err := row.Scan(&r.SystemID, &r.Status, &r.Name, &r.Version, &r.Plugin, &r.Description, &commandContext,
		&r.User, &r.IsSync, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, notFound(err, `command`, id)
	}

	if err := commandParseContextAndTags(r, commandContext, sess); err != nil {
		getCommandMethod.LogAndCountError(err, "command_parse_context_and_tags")
		return nil, err
	}

	getCommandMethod.CountSuccess()
	return r, nil

}

func (s *commandStore) GetStatus(ctx context.Context, id string) (*command.Command, error) {

	defer getCommandStatusMethod.RecordLatency(time.Now())
	getCommandStatusMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getCommandStatusMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	row, err := sess.QueryRow(queryCommandStatusSelect, id)
	if err != nil {
		return nil, err
	}

	r := &command.Command{}
	if err := row.Scan(&r.Status, &r.UpdatedAt); err != nil {
		return nil, notFound(err, `command`, id)
	}

	getCommandStatusMethod.CountSuccess()
	return r, nil

}

func (s *commandStore) SetStatus(ctx context.Context, id string, st status.Status, user string) error {

	defer updateCommandStatusMethod.RecordLatency(time.Now())
	updateCommandStatusMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		updateCommandStatusMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	rowsAffected, err := sess.Exec(queryCommandStatusUpdate, id, st, user)
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		// unknown, or DELETED: the update skips DELETED rows
		return deletedOrMissing(sess, queryCommandStatusSelect, `command`, id)
	}

	updateCommandStatusMethod.CountSuccess()
	return nil

}

func (s *commandStore) List(ctx context.Context, q plugin.CatalogQuery) ([]*command.Command, error) {

	defer getCommandsMethod.RecordLatency(time.Now())
	getCommandsMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		getCommandsMethod.LogAndCountError(err, "new_session")
		return nil, err
	}
	defer sess.Close()

	rows, err := sess.Query(queryCommandsList, q.ID, q.Name, q.Version, q.User, q.Plugin, intArray(q.Statuses))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := make([]*command.Command, 0, 100)
	for rows.Next() {

		commandContext := ``
		r := &command.Command{}

		if err := rows.Scan(&r.SystemID, &r.Status, &r.ID, &r.Name, &r.Version, &r.Plugin, &r.Description,
			&commandContext, &r.User, &r.IsSync, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}

		if err := commandParseContextAndTags(r, commandContext, sess); err != nil {
			return nil, err
		}

		result = append(result, r)

	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	getCommandsMethod.CountSuccess()
	return result, nil

}

func commandParseContextAndTags(c *command.Command, commandContext string, sess *Session) (err error) {

	if commandContext != `` {
		if err = json.Unmarshal([]byte(commandContext), &c.Context); err != nil {
			return err
		}
	}

	if c.Tags, err = sess.SelectSet(queryCommandTagsSelect, c.SystemID); err != nil {
		return err
	}

	if c.ClusterTags, err = sess.SelectSet(queryCommandClusterTagsSelect, c.SystemID); err != nil {
		return err
	}

	return nil

}

func (s *commandStore) PurgeDeleted(ctx context.Context, before time.Time) error {

	defer purgeCommandsMethod.RecordLatency(time.Now())
	purgeCommandsMethod.CountRequest()

	sess, err := s.db.NewSessionContext(ctx, false)
	if err != nil {
		purgeCommandsMethod.LogAndCountError(err, "new_session")
		return err
	}
	defer sess.Close()

	// one statement: the rows and their tags go together
	if _, err := sess.Exec(queryCommandPurgeDeleted, before.Unix()); err != nil {
		purgeCommandsMethod.LogAndCountError(err, "purge")
		return err
	}

	purgeCommandsMethod.CountSuccess()
	return nil

}
