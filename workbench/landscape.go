package workspace

import (
	"context"
	"errors"
	"strconv"
	"time"

	api "creatordesk.local/workspace/api"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Landscape struct{ db *pgxpool.Pool }

func NewLandscape(db *pgxpool.Pool) *Landscape { return &Landscape{db: db} }

func (l *Landscape) Describe() *api.DescribeResponse {
	return &api.DescribeResponse{
		Workspace: "landscape", Title: "城市园林绿化智慧养护",
		Resources: []*api.Resource{
			{Key: "sites", Label: "绿地台账"},
			{Key: "assets", Label: "古树名木"},
			{Key: "work_orders", Label: "养护工单", CanCreate: true, CanTransition: true, CanReview: true, CanRework: true},
			{Key: "reviewers", Label: "验收人员"},
			{Key: "pests", Label: "病虫害监测"},
			{Key: "irrigation", Label: "灌溉设施"},
			{Key: "inspections", Label: "设施巡检"},
			{Key: "adoptions", Label: "认建认养"},
			{Key: "feedback", Label: "公众反馈"},
			{Key: "teams", Label: "养护班组"},
		},
	}
}

const orderColumns = `w.id, coalesce(nullif(w.title, ''), '工单 #'||w.id) AS title, w.status,
		g.name AS site, concat_ws(' / ', w.maintenance_type, t.name,
		to_char(w.required_due_at AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI'), nullif(w.detail, '')) AS detail,
		w.updated_at, coalesce(w.acceptance_result, '') AS acceptance_result,
		coalesce(s.display_name, '') AS reviewer, coalesce(w.rework_of_order_id::text, '') AS rework_of_id,
		coalesce(child.id::text, '') AS rework_id, coalesce(w.review_note, '') AS review_note`
const orderJoins = ` JOIN course03_greening.green_spaces g ON g.id=w.green_space_id
		JOIN course03_greening.maintenance_teams t ON t.id=w.assigned_team_id
		LEFT JOIN course03_greening.staff_members s ON s.id=w.accepted_by
		LEFT JOIN course03_greening.work_orders child ON child.rework_of_order_id=w.id`
const orderReturned = `id, title, status, maintenance_type, green_space_id, assigned_team_id,
		detail, required_due_at, updated_at, accepted_by, acceptance_result,
		rework_of_order_id, review_note`

var listQueries = map[string]string{
	"sites": `SELECT g.id, g.name AS title, g.maintenance_grade AS status, d.name AS site,
		concat_ws(' / ', g.code, g.space_type, g.area_m2||' m²') AS detail, g.updated_at
		FROM course03_greening.green_spaces g JOIN course03_greening.administrative_districts d ON d.id=g.district_id`,
	"assets": `SELECT a.id, a.species_name AS title, a.health_status AS status, coalesce(g.name, '') AS site,
		concat_ws(' / ', a.code, a.age_years||' 年', a.detailed_location) AS detail, a.updated_at
		FROM course03_greening.ancient_trees a LEFT JOIN course03_greening.green_spaces g ON g.id=a.green_space_id`,
	"work_orders": `SELECT ` + orderColumns + ` FROM course03_greening.work_orders w` + orderJoins,
	"reviewers": `SELECT s.id, s.display_name AS title, 'active' AS status, '' AS site,
		'' AS detail, s.updated_at FROM course03_greening.staff_members s
		WHERE s.is_active AND s.staff_category='reviewer'`,
	"pests": `SELECT o.id, p.common_name AS title, o.severity AS status, g.name AS site,
		concat_ws(' / ', p.code, o.affected_area_m2||' m²', o.affected_plant_count||' 株') AS detail, o.updated_at
		FROM course03_greening.pest_observations o JOIN course03_greening.pest_types p ON p.id=o.pest_type_id
		JOIN course03_greening.green_spaces g ON g.id=o.green_space_id`,
	"irrigation": `SELECT f.id, f.code AS title, f.operational_status AS status, g.name AS site,
		concat_ws(' / ', f.facility_type, f.covered_area_m2||' m²') AS detail, f.updated_at
		FROM course03_greening.irrigation_facilities f JOIN course03_greening.green_spaces g ON g.id=f.green_space_id`,
	"inspections": `SELECT i.id, f.code AS title, i.disposition AS status, g.name AS site,
		coalesce(i.issue_description, '') AS detail, coalesce(i.completed_at, i.inspected_at) AS updated_at
		FROM course03_greening.facility_inspections i JOIN course03_greening.irrigation_facilities f ON f.id=i.facility_id
		JOIN course03_greening.green_spaces g ON g.id=f.green_space_id`,
	"adoptions": `SELECT a.id, '申请 #'||a.id AS title, a.review_status AS status, coalesce(g.name, '') AS site,
		concat_ws(' / ', a.target_type, a.term_years||' 年') AS detail, a.applied_at AS updated_at
		FROM course03_greening.adoption_applications a
		LEFT JOIN course03_greening.ancient_trees tr ON tr.id=a.ancient_tree_id
		LEFT JOIN course03_greening.irrigation_facilities f ON f.id=a.facility_id
		LEFT JOIN course03_greening.green_spaces g ON g.id=coalesce(a.green_space_id,tr.green_space_id,f.green_space_id)`,
	"feedback": `SELECT f.id, f.feedback_type AS title, f.status, '' AS site,
		f.location_description AS detail, f.updated_at FROM course03_greening.public_feedback f`,
	"teams": `SELECT t.id, t.name AS title, 'active' AS status, u.name AS site, t.code AS detail, t.updated_at
		FROM course03_greening.maintenance_teams t JOIN course03_greening.maintenance_units u ON u.id=t.maintenance_unit_id
		WHERE t.is_active AND ($4::bigint IS NULL OR EXISTS (
			SELECT 1 FROM course03_greening.green_spaces g WHERE g.id=$4 AND g.maintenance_unit_id=u.id))`,
}

func (l *Landscape) CheckSchema(ctx context.Context) error {
	for resource, query := range listQueries {
		args := []any(nil)
		if resource == "work_orders" {
			args = []any{"", 1, 0}
			query = workOrderPageQuery()
		} else if resource == "teams" {
			args = []any{"", 1, 0, nil}
			query = pageQuery(query)
		}
		rows, err := l.db.Query(ctx, "SELECT * FROM ("+query+") startup_check LIMIT 0", args...)
		if err != nil {
			return err
		}
		rows.Close()
		if rows.Err() != nil {
			return rows.Err()
		}
	}
	return nil
}

func pageQuery(projection string) string {
	return `SELECT id, title, status, site, left(detail, 3000), updated_at FROM (` + projection + `) records
		WHERE $1 = '' OR strpos(lower(concat_ws(' ', title, status, site, detail)), lower($1)) > 0
		ORDER BY updated_at DESC, id DESC LIMIT $2 OFFSET $3`
}

func workOrderPageQuery() string {
	return `SELECT id, title, status, site, left(detail, 3000) AS detail, updated_at,
		acceptance_result, reviewer, rework_of_id, rework_id, review_note
		FROM (` + listQueries["work_orders"] + `) records
		WHERE $1 = '' OR strpos(lower(concat_ws(' ', title, status, site, detail)), lower($1)) > 0
		ORDER BY updated_at DESC, id DESC LIMIT $2 OFFSET $3`
}

func (l *Landscape) List(ctx context.Context, req *api.ListRequest) ([]*api.Record, error) {
	projection, ok := listQueries[req.GetResource()]
	if !ok {
		return nil, ErrMissing
	}
	args := []any{req.GetQuery(), req.GetLimit(), req.GetOffset()}
	if req.GetResource() == "teams" {
		var site any
		if req.GetSiteId() != "" {
			id, err := parseID(req.GetSiteId())
			if err != nil {
				return nil, err
			}
			site = id
		}
		args = append(args, site)
	} else if req.GetSiteId() != "" && req.GetResource() != "reviewers" {
		return nil, status.Error(codes.InvalidArgument, "site filter is available for teams")
	}
	query := pageQuery(projection)
	if req.GetResource() == "work_orders" {
		query = workOrderPageQuery()
	}
	rows, err := l.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]*api.Record, 0)
	for rows.Next() {
		var item *api.Record
		var err error
		if req.GetResource() == "work_orders" {
			item, err = scanWorkOrderRecord(rows)
		} else {
			item, err = scanRecord(rows)
		}
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (l *Landscape) Create(ctx context.Context, req *api.CreateRequest) (*api.Record, error) {
	site, err := parseID(req.GetSiteId())
	if err != nil {
		return nil, err
	}
	team, err := parseID(req.GetTeamId())
	if err != nil {
		return nil, err
	}
	switch req.GetMaintenanceType() {
	case "pruning", "weeding", "fertilizing", "replanting", "cleaning", "winterizing":
	default:
		return nil, status.Error(codes.InvalidArgument, "select a maintenance type")
	}
	due, err := time.Parse(time.RFC3339, req.GetDueAt())
	if err != nil || !due.After(time.Now()) {
		return nil, status.Error(codes.InvalidArgument, "select a future due time")
	}
	row := l.db.QueryRow(ctx, `WITH inserted AS (
		INSERT INTO course03_greening.work_orders
			(green_space_id, assigned_team_id, maintenance_type, title, detail, required_due_at)
		SELECT g.id, t.id, $3, $4, $5, $6
		FROM course03_greening.green_spaces g JOIN course03_greening.maintenance_teams t
			ON t.id=$2 AND t.maintenance_unit_id=g.maintenance_unit_id AND t.is_active
		WHERE g.id=$1
		RETURNING `+orderReturned+`
	) SELECT `+orderColumns+` FROM inserted w`+orderJoins,
		site, team, req.GetMaintenanceType(), req.GetTitle(), req.GetDetail(), due)
	return scanWorkOrderRecord(row)
}

func (l *Landscape) Transition(ctx context.Context, req *api.TransitionRequest) (*api.Record, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	prior := map[string]string{"dispatched": "pending_dispatch", "in_progress": "dispatched", "completed": "in_progress"}[req.GetStatus()]
	if prior == "" {
		return nil, status.Error(codes.InvalidArgument, "unsupported target state")
	}
	// The expected prior state is part of the UPDATE, so concurrent clients cannot skip a stage.
	row := l.db.QueryRow(ctx, `WITH changed AS (
		UPDATE course03_greening.work_orders
		SET status=$2, updated_at=statement_timestamp(),
			assigned_at=CASE WHEN $2='dispatched' THEN statement_timestamp() ELSE assigned_at END,
			started_at=CASE WHEN $2='in_progress' THEN statement_timestamp() ELSE started_at END,
			completed_at=CASE WHEN $2='completed' THEN statement_timestamp() ELSE completed_at END
		WHERE id=$1 AND status=$3
		RETURNING `+orderReturned+`
	) SELECT `+orderColumns+` FROM changed w`+orderJoins, id, req.GetStatus(), prior)
	item, err := scanWorkOrderRecord(row)
	if !errors.Is(err, ErrMissing) {
		return item, err
	}
	var exists bool
	if err := l.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM course03_greening.work_orders WHERE id=$1)`, id).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrConflict
	}
	return nil, ErrMissing
}

func (l *Landscape) Review(ctx context.Context, req *api.ReviewRequest) (*api.Record, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	reviewerID, err := parseID(req.GetReviewerId())
	if err != nil {
		return nil, err
	}
	var reviewerActive bool
	if err := l.db.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM course03_greening.staff_members
		WHERE id=$1 AND is_active AND staff_category='reviewer')`, reviewerID).Scan(&reviewerActive); err != nil {
		return nil, err
	}
	if !reviewerActive {
		return nil, status.Error(codes.InvalidArgument, "select an active reviewer")
	}
	row := l.db.QueryRow(ctx, `WITH changed AS (
		UPDATE course03_greening.work_orders w
		SET status=CASE WHEN $3='passed' THEN 'accepted' ELSE 'completed' END,
			acceptance_result=$3, accepted_by=$2, accepted_at=statement_timestamp(),
			review_note=$4, updated_at=statement_timestamp()
		WHERE w.id=$1 AND w.status='completed' AND w.acceptance_result IS NULL
		  AND EXISTS (SELECT 1 FROM course03_greening.staff_members s
			WHERE s.id=$2 AND s.is_active AND s.staff_category='reviewer')
		RETURNING `+orderReturned+`
	) SELECT `+orderColumns+` FROM changed w`+orderJoins, id, reviewerID, req.GetResult(), req.GetNote())
	item, err := scanWorkOrderRecord(row)
	if !errors.Is(err, ErrMissing) {
		return item, err
	}
	return nil, l.workOrderConflictOrMissing(ctx, id)
}

func (l *Landscape) Rework(ctx context.Context, req *api.ReworkRequest) (*api.Record, error) {
	id, err := parseID(req.GetId())
	if err != nil {
		return nil, err
	}
	due, err := time.Parse(time.RFC3339, req.GetDueAt())
	if err != nil || !due.After(time.Now()) {
		return nil, status.Error(codes.InvalidArgument, "select a future due time")
	}
	row := l.db.QueryRow(ctx, `WITH inserted AS (
		INSERT INTO course03_greening.work_orders
			(plan_id, green_space_id, maintenance_type, assigned_team_id, title, detail,
			 required_due_at, rework_of_order_id)
		SELECT parent.plan_id, parent.green_space_id, parent.maintenance_type,
			parent.assigned_team_id,
			'返工：'||coalesce(nullif(parent.title, ''), '工单 #'||parent.id),
			concat_ws(E'\n', nullif(parent.detail, ''),
				CASE WHEN nullif(parent.review_note, '') IS NOT NULL THEN '返工原因：'||parent.review_note END),
			$2, parent.id
		FROM course03_greening.work_orders parent
		WHERE parent.id=$1 AND parent.status='completed' AND parent.acceptance_result='rejected'
		  AND $2 > statement_timestamp()
		ON CONFLICT (rework_of_order_id) DO NOTHING
		RETURNING `+orderReturned+`
	) SELECT `+orderColumns+` FROM inserted w`+orderJoins, id, due)
	item, err := scanWorkOrderRecord(row)
	if !errors.Is(err, ErrMissing) {
		return item, err
	}
	var stillFuture bool
	if err := l.db.QueryRow(ctx, `SELECT $1::timestamptz > statement_timestamp()`, due).Scan(&stillFuture); err != nil {
		return nil, err
	}
	if !stillFuture {
		return nil, status.Error(codes.InvalidArgument, "select a future due time")
	}
	return nil, l.workOrderConflictOrMissing(ctx, id)
}

func (l *Landscape) workOrderConflictOrMissing(ctx context.Context, id int64) error {
	var exists bool
	if err := l.db.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM course03_greening.work_orders WHERE id=$1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrConflict
	}
	return ErrMissing
}

func parseID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, status.Error(codes.InvalidArgument, "select an existing record")
	}
	return id, nil
}

func scanRecord(row interface{ Scan(...any) error }) (*api.Record, error) {
	item := &api.Record{}
	var id int64
	var updated time.Time
	if err := row.Scan(&id, &item.Title, &item.Status, &item.Site, &item.Detail, &updated); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMissing
		}
		return nil, err
	}
	item.Id = strconv.FormatInt(id, 10)
	item.UpdatedAt = updated.UTC().Format(time.RFC3339Nano)
	return item, nil
}

func scanWorkOrderRecord(row interface{ Scan(...any) error }) (*api.Record, error) {
	item := &api.Record{}
	var id int64
	var updated time.Time
	if err := row.Scan(&id, &item.Title, &item.Status, &item.Site, &item.Detail, &updated,
		&item.AcceptanceResult, &item.Reviewer, &item.ReworkOfId, &item.ReworkId, &item.ReviewNote); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMissing
		}
		return nil, err
	}
	item.Id = strconv.FormatInt(id, 10)
	item.UpdatedAt = updated.UTC().Format(time.RFC3339Nano)
	return item, nil
}
