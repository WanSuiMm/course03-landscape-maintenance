package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	api "creatordesk.local/workspace/api"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestCourse03PasswordAcceptance(t *testing.T) {
	if os.Getenv("COURSE03_PASSWORD_VERIFY") != "isolated" {
		t.Skip("requires fresh isolated PostgreSQL and course services")
	}
	address, loginAddress := os.Getenv("P3_WORKSPACE_LISTEN"), os.Getenv("P3_PASSWORD_AUTH_LISTEN")
	for _, address := range []string{address, loginAddress} {
		host, _, err := net.SplitHostPort(address)
		if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
			t.Fatal("only isolated loopback targets are allowed")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := pgx.Connect(ctx, os.Getenv("COURSE03_TEST_ADMIN_DSN"))
	if err != nil {
		t.Fatal("isolated database setup connection failed")
	}
	defer db.Close(context.Background())
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal("could not generate private fixture")
	}
	password := hex.EncodeToString(secret)
	users := []struct {
		name     string
		role     string
		reviewer any
		id       int64
		hash     string
	}{{name: "audit_viewer", role: "viewer"}, {name: "audit_dispatch", role: "dispatcher"}, {name: "audit_review", role: "reviewer", reviewer: int64(5)}}
	for i := range users {
		member := &users[i]
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			t.Fatal("bcrypt fixture failed")
		}
		member.hash = string(hash)
		err = db.QueryRow(ctx, `INSERT INTO course03_greening.workspace_accounts
			(username, password_hash, role, reviewer_id) VALUES ($1, $2, $3, $4) RETURNING id`,
			member.name, member.hash, member.role, member.reviewer).Scan(&member.id)
		if err != nil {
			t.Fatal("account fixture provisioning failed")
		}
	}
	var hashCount int
	if err := db.QueryRow(ctx, `SELECT count(DISTINCT password_hash)
		FROM course03_greening.workspace_accounts WHERE username IN ('audit_viewer','audit_dispatch','audit_review')`).Scan(&hashCount); err != nil || hashCount != 3 {
		t.Fatal("stored hashes for the same fixture password must differ")
	}
	t.Log("PASS: same password produced distinct stored bcrypt hashes")

	httpClient := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{}}
	defer httpClient.CloseIdleConnections()
	call := func(path string, body []byte, token string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+loginAddress+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal("request setup failed")
		}
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := httpClient.Do(req)
		if err != nil {
			t.Fatal("HTTP login service unavailable")
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return res.StatusCode, ""
		}
		var result struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(res.Body).Decode(&result); err != nil || len(result.Token) < 32 {
			t.Fatal("expected a session token")
		}
		return res.StatusCode, result.Token
	}
	login := func(username, secret string) (int, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": username, "password": secret})
		return call("/login", body, "")
	}
	tokens := make([]string, len(users))
	getToken := func(i int) {
		t.Helper()
		code, token := login(users[i].name, password)
		if code != http.StatusOK {
			t.Fatalf("valid login returned HTTP %d", code)
		}
		tokens[i] = token
	}
	for i := 1; i <= 5; i++ {
		code, _ := login(users[0].name, "incorrect-course-test")
		if code != http.StatusUnauthorized && code != http.StatusLocked && code != http.StatusTooManyRequests {
			t.Fatalf("failed attempt %d unexpectedly returned HTTP %d", i, code)
		}
		var locked bool
		if err := db.QueryRow(ctx, `SELECT coalesce(locked_until > clock_timestamp(), false)
			FROM course03_greening.workspace_accounts WHERE id=$1`, users[0].id).Scan(&locked); err != nil || locked != (i == 5) {
			t.Fatalf("incorrect lock state after attempt %d", i)
		}
	}
	code, _ := login(users[0].name, password)
	var lockRange bool
	if err := db.QueryRow(ctx, `SELECT locked_until BETWEEN clock_timestamp() + interval '14 minutes'
		AND clock_timestamp() + interval '15 minutes' FROM course03_greening.workspace_accounts WHERE id=$1`, users[0].id).Scan(&lockRange); err != nil || !lockRange || code == http.StatusOK {
		t.Fatal("fifth failure did not set a 15-minute lock or correct password bypassed lock")
	}
	if _, err := db.Exec(ctx, `UPDATE course03_greening.workspace_accounts
		SET locked_until=clock_timestamp()-interval '1 second' WHERE id=$1`, users[0].id); err != nil {
		t.Fatal("could not age lock test fixture")
	}
	for i := range users {
		getToken(i)
	}
	t.Log("PASS: five failures lock for 15 minutes; correct password denied while locked; aged lock permits login")

	grpcConn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal("could not initialize workspace client")
	}
	defer grpcConn.Close()
	client := api.NewWorkspaceServiceClient(grpcConn)
	bearer := func(token string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}
	viewer, dispatch, review := bearer(tokens[0]), bearer(tokens[1]), bearer(tokens[2])
	describe := &api.DescribeRequest{Workspace: "landscape"}
	if _, err := client.Describe(bearer("invalid-legacy-course03-shared-credential"), describe); status.Code(err) != codes.Unauthenticated {
		t.Fatal("session-only mode did not deny an invalid or legacy token")
	}
	for i, member := range users {
		description, err := client.Describe(bearer(tokens[i]), describe)
		if err != nil {
			t.Fatal("could not read role capabilities")
		}
		found := false
		for _, resource := range description.GetResources() {
			if resource.GetKey() != "work_orders" {
				continue
			}
			found = true
			if resource.GetCanCreate() != (member.role == "dispatcher") ||
				resource.GetCanReview() != (member.role == "reviewer") {
				t.Fatal("visible write capabilities do not match authenticated role")
			}
		}
		if !found {
			t.Fatal("could not find work-order capabilities")
		}
	}
	sites, err := client.List(viewer, &api.ListRequest{Workspace: "landscape", Resource: "sites", Limit: 10})
	if err != nil || len(sites.GetRecords()) == 0 {
		t.Fatal("viewer could not read sites")
	}
	site := sites.GetRecords()[0].GetId()
	teams, err := client.List(dispatch, &api.ListRequest{Workspace: "landscape", Resource: "teams", SiteId: site, Limit: 10})
	if err != nil || len(teams.GetRecords()) == 0 {
		t.Fatal("dispatcher could not read active teams")
	}
	due := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	req := &api.CreateRequest{Workspace: "landscape", Resource: "work_orders", SiteId: site,
		TeamId: teams.GetRecords()[0].GetId(), MaintenanceType: "pruning", Title: "COURSE03_SECURITY_FIXTURE", DueAt: due}
	if _, err := client.Create(viewer, req); status.Code(err) != codes.PermissionDenied {
		t.Fatal("viewer can write work orders")
	}
	record, err := client.Create(dispatch, req)
	if err != nil || record.GetStatus() != "pending_dispatch" {
		t.Fatalf("authenticated create failed: %s", status.Code(err))
	}
	advance := func(id string) {
		t.Helper()
		for _, state := range []string{"dispatched", "in_progress", "completed"} {
			if _, err := client.Transition(dispatch, &api.TransitionRequest{Workspace: "landscape", Resource: "work_orders", Id: id, Status: state}); err != nil {
				t.Fatalf("authenticated transition failed: %s", status.Code(err))
			}
		}
	}
	id := record.GetId()
	advance(id)
	if _, err := client.Review(review, &api.ReviewRequest{Workspace: "landscape", Resource: "work_orders",
		Id: id, ReviewerId: "1", Result: "passed"}); status.Code(err) != codes.PermissionDenied {
		t.Fatal("reviewer impersonation was not denied")
	}
	if result, err := client.Review(review, &api.ReviewRequest{Workspace: "landscape", Resource: "work_orders",
		Id: id, ReviewerId: "5", Result: "rejected", Note: "Synthetic note must not appear in audit values."}); err != nil || result.GetAcceptanceResult() != "rejected" {
		t.Fatalf("authenticated review failed: %s", status.Code(err))
	}
	rework, err := client.Rework(dispatch, &api.ReworkRequest{Workspace: "landscape", Resource: "work_orders", Id: id, DueAt: due})
	if err != nil || rework.GetReworkOfId() != id {
		t.Fatalf("authenticated rework failed: %s", status.Code(err))
	}
	parse := func(value string) int64 {
		t.Helper()
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			t.Fatal("invalid fixture work-order ID")
		}
		return n
	}
	original, child := parse(id), parse(rework.GetId())
	var auditTotal, dispatchCount, reviewCount, privateValues int
	err = db.QueryRow(ctx, `SELECT count(*),
	  count(*) FILTER (WHERE account_id=$3),
	  count(*) FILTER (WHERE account_id=$4 AND action='update'
	    AND 'review_note'=ANY(changed_fields) AND after_values->>'acceptance_result'='rejected'),
	  count(*) FILTER (WHERE before_values ?| ARRAY['review_note','title','detail'] OR after_values ?| ARRAY['review_note','title','detail'])
	  FROM course03_greening.work_order_audit WHERE work_order_id IN ($1,$2)`,
		original, child, users[1].id, users[2].id).Scan(&auditTotal, &dispatchCount, &reviewCount, &privateValues)
	if err != nil || auditTotal != 6 || dispatchCount != 5 || reviewCount != 1 || privateValues != 0 {
		t.Fatal("audit did not match actors, order changes and data-minimization rules")
	}
	if _, err := db.Exec(ctx, `BEGIN; SET LOCAL ROLE course03_p3`); err != nil {
		t.Fatal("could not check append-only boundary")
	}
	if _, err := db.Exec(ctx, `DELETE FROM course03_greening.work_order_audit`); err == nil {
		t.Fatal("P3 was able to delete audit rows")
	}
	if _, err := db.Exec(ctx, "ROLLBACK"); err != nil {
		t.Fatal("could not reset audit probe")
	}
	t.Logf("PASS: orders #%d/%d, six audit rows with correct actors; text values excluded; P3 cannot delete audit", original, child)

	serviceDB, err := pgx.Connect(ctx, os.Getenv("P3_DATABASE_URL"))
	if err != nil {
		t.Fatal("could not open isolated service role probe")
	}
	defer serviceDB.Close(context.Background())
	const updateFixture = `UPDATE course03_greening.work_orders
		SET status='dispatched', assigned_at=statement_timestamp() WHERE id=$1`
	if _, err := serviceDB.Exec(ctx, updateFixture, child); err == nil {
		t.Fatal("service role wrote without authenticated actor")
	}
	tx, err := serviceDB.Begin(ctx)
	if err != nil {
		t.Fatal("could not begin rollback probe")
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "SELECT set_config('course03.audit_actor',$1,true)", strconv.FormatInt(users[1].id, 10)); err != nil {
		t.Fatal("could not set authenticated fixture actor")
	}
	if _, err := tx.Exec(ctx, updateFixture, child); err != nil {
		t.Fatal("rollback fixture mutation failed")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal("rollback failed")
	}
	var currentState string
	var childAuditCount int
	if err := db.QueryRow(ctx, `SELECT w.status, (SELECT count(*) FROM course03_greening.work_order_audit
		WHERE work_order_id=w.id) FROM course03_greening.work_orders w WHERE w.id=$1`, child).
		Scan(&currentState, &childAuditCount); err != nil || currentState != "pending_dispatch" || childAuditCount != 1 {
		t.Fatal("rollback left a changed work order or an extra audit row")
	}
	t.Log("PASS: unattributed service write rejected; rollback removed business change and its audit row together")

	if _, err := db.Exec(ctx, `UPDATE course03_greening.workspace_sessions
		SET created_at=clock_timestamp()-interval '32 minutes',
		    last_seen_at=clock_timestamp()-interval '31 minutes' WHERE account_id=$1`, users[0].id); err != nil {
		t.Fatal("could not age session fixture")
	}
	if _, err := client.Describe(viewer, describe); status.Code(err) != codes.Unauthenticated {
		t.Fatal("idle session remained valid")
	}
	if code, _ := call("/logout", nil, tokens[1]); code != http.StatusNoContent {
		t.Fatalf("logout returned HTTP %d", code)
	}
	if _, err := client.Describe(dispatch, describe); status.Code(err) != codes.Unauthenticated {
		t.Fatal("logged-out session remained valid")
	}
	t.Log("PASS: aged 31-minute idle session and explicitly logged-out session both rejected")
}
