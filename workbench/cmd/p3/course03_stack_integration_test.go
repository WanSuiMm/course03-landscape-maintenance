package main

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	api "creatordesk.local/workspace/api"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestCourseEightWorkspace(t *testing.T) {
	if os.Getenv("COURSE03_STACK_VERIFY") != "isolated" {
		t.Skip("server-only Course 03 isolated stack verification")
	}
	address, token := os.Getenv("P3_WORKSPACE_LISTEN"), os.Getenv("P3_WORKSPACE_TOKEN")
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() || len(token) < 24 {
		t.Fatal("expected isolated server loopback and a private course token")
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal("could not initialize workspace client")
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	client := api.NewWorkspaceServiceClient(conn)
	list := func(resource, siteID string) *api.Record {
		t.Helper()
		response, err := client.List(ctx, &api.ListRequest{
			Workspace: "landscape", Resource: resource, SiteId: siteID, Limit: 10,
		})
		if err != nil || len(response.GetRecords()) == 0 {
			t.Fatalf("course %s readback failed: %s", resource, status.Code(err))
		}
		return response.GetRecords()[0]
	}
	site := list("sites", "")
	team := list("teams", site.GetId())
	order, err := client.Create(ctx, &api.CreateRequest{
		Workspace: "landscape", Resource: "work_orders", SiteId: site.GetId(), TeamId: team.GetId(),
		MaintenanceType: "pruning", Title: "STACK8_SERVER_CHECK_" + time.Now().UTC().Format("20060102T150405Z"),
		DueAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
	if err != nil || order.GetStatus() != "pending_dispatch" {
		t.Fatalf("course test order creation failed: %s", status.Code(err))
	}
	dispatched, err := client.Transition(ctx, &api.TransitionRequest{
		Workspace: "landscape", Resource: "work_orders", Id: order.GetId(), Status: "dispatched",
	})
	if err != nil || dispatched.GetStatus() != "dispatched" || dispatched.GetId() != order.GetId() {
		t.Fatalf("course test order dispatch failed: %s", status.Code(err))
	}
	t.Logf("COURSE03_VERIFY_ORDER_ID=%s", dispatched.GetId())
}

func TestCourse03RoleAcceptance(t *testing.T) {
	if os.Getenv("COURSE03_ROLE_VERIFY") != "isolated" {
		t.Skip("server-only Course 03 role acceptance verification")
	}
	address := os.Getenv("P3_WORKSPACE_LISTEN")
	viewerToken := os.Getenv("P3_VIEWER_TOKEN")
	dispatcherToken := os.Getenv("P3_DISPATCHER_TOKEN")
	reviewerToken := os.Getenv("P3_REVIEWER_TOKEN")
	reviewerID := os.Getenv("P3_REVIEWER_ID")
	host, _, err := net.SplitHostPort(address)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("expected isolated server loopback")
	}
	tokens := []string{viewerToken, dispatcherToken, reviewerToken}
	for _, token := range tokens {
		if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") {
			t.Fatal("expected three long role tokens")
		}
	}
	if viewerToken == dispatcherToken || viewerToken == reviewerToken || dispatcherToken == reviewerToken {
		t.Fatal("role tokens must be unique")
	}
	reviewerNumber, err := strconv.ParseInt(reviewerID, 10, 64)
	if err != nil || reviewerNumber <= 0 || strconv.FormatInt(reviewerNumber, 10) != reviewerID {
		t.Fatal("expected P3_REVIEWER_ID to be a positive database ID")
	}

	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal("could not initialize workspace client")
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client := api.NewWorkspaceServiceClient(conn)
	withToken := func(token string) context.Context {
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}
	expectCode := func(label string, err error, want codes.Code) {
		t.Helper()
		if got := status.Code(err); got != want {
			t.Fatalf("%s: got %s, want %s", label, got, want)
		}
	}
	describe := func(token string) {
		t.Helper()
		response, err := client.Describe(withToken(token), &api.DescribeRequest{Workspace: "landscape"})
		if err != nil || response == nil || response.GetWorkspace() != "landscape" {
			t.Fatalf("workspace describe failed: %s", status.Code(err))
		}
	}
	list := func(token, resource, query, siteID string) *api.ListResponse {
		t.Helper()
		response, err := client.List(withToken(token), &api.ListRequest{
			Workspace: "landscape", Resource: resource, Query: query, SiteId: siteID, Limit: 20,
		})
		if err != nil || response == nil {
			t.Fatalf("workspace %s list failed: %s", resource, status.Code(err))
		}
		return response
	}

	describe(viewerToken)
	describe(dispatcherToken)
	describe(reviewerToken)
	invalidToken := "invalid-course03-role-token"
	for invalidToken == viewerToken || invalidToken == dispatcherToken || invalidToken == reviewerToken {
		invalidToken += "x"
	}
	_, err = client.Describe(withToken(invalidToken), &api.DescribeRequest{Workspace: "landscape"})
	expectCode("invalid credential", err, codes.Unauthenticated)
	legacyToken := os.Getenv("P3_WORKSPACE_TOKEN")
	if legacyToken != "" && legacyToken != viewerToken && legacyToken != dispatcherToken && legacyToken != reviewerToken {
		_, err = client.Describe(withToken(legacyToken), &api.DescribeRequest{Workspace: "landscape"})
		expectCode("legacy shared credential in role mode", err, codes.Unauthenticated)
	}

	sites := list(viewerToken, "sites", "", "")
	if len(sites.GetRecords()) == 0 {
		t.Fatal("viewer site list was empty")
	}
	if reviewerSites := list(reviewerToken, "sites", "", ""); len(reviewerSites.GetRecords()) == 0 {
		t.Fatal("reviewer site list was empty")
	}
	siteID := sites.GetRecords()[0].GetId()
	teams := list(dispatcherToken, "teams", "", siteID)
	if len(teams.GetRecords()) == 0 {
		t.Fatal("dispatcher team list was empty")
	}
	teamID := teams.GetRecords()[0].GetId()
	title := "COURSE03_ROLE_CHECK_" + time.Now().UTC().Format("20060102T150405.000000000Z")
	dueAt := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	createRequest := &api.CreateRequest{
		Workspace: "landscape", Resource: "work_orders", SiteId: siteID, TeamId: teamID,
		MaintenanceType: "pruning", Title: title, DueAt: dueAt,
	}
	_, err = client.Create(withToken(viewerToken), createRequest)
	expectCode("viewer create denied", err, codes.PermissionDenied)

	dispatcherCtx := withToken(dispatcherToken)
	created, err := client.Create(dispatcherCtx, createRequest)
	if err != nil || created == nil || created.GetStatus() != "pending_dispatch" {
		t.Fatalf("dispatcher order creation failed: %s", status.Code(err))
	}
	if created.GetId() == "" {
		t.Fatal("dispatcher create returned no order ID")
	}
	if orders := list(dispatcherToken, "work_orders", title, ""); len(orders.GetRecords()) == 0 || orders.GetRecords()[0].GetId() != created.GetId() {
		t.Fatal("dispatcher could not read the created order")
	}

	_, err = client.Transition(withToken(viewerToken), &api.TransitionRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), Status: "dispatched",
	})
	expectCode("viewer transition denied", err, codes.PermissionDenied)
	_, err = client.Review(withToken(viewerToken), &api.ReviewRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), ReviewerId: reviewerID, Result: "passed",
	})
	expectCode("viewer review denied", err, codes.PermissionDenied)
	_, err = client.Rework(withToken(viewerToken), &api.ReworkRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), DueAt: dueAt,
	})
	expectCode("viewer rework denied", err, codes.PermissionDenied)

	_, err = client.Review(dispatcherCtx, &api.ReviewRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), ReviewerId: reviewerID, Result: "passed",
	})
	expectCode("dispatcher review denied", err, codes.PermissionDenied)
	_, err = client.Transition(withToken(reviewerToken), &api.TransitionRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), Status: "dispatched",
	})
	expectCode("reviewer dispatch denied", err, codes.PermissionDenied)
	_, err = client.Create(withToken(reviewerToken), createRequest)
	expectCode("reviewer create denied", err, codes.PermissionDenied)
	_, err = client.Rework(withToken(reviewerToken), &api.ReworkRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), DueAt: dueAt,
	})
	expectCode("reviewer rework denied", err, codes.PermissionDenied)
	_, err = client.Rework(dispatcherCtx, &api.ReworkRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), DueAt: dueAt,
	})
	expectCode("dispatcher rework reaches workflow validation", err, codes.FailedPrecondition)

	transition := func(target string) *api.Record {
		t.Helper()
		record, err := client.Transition(dispatcherCtx, &api.TransitionRequest{
			Workspace: "landscape", Resource: "work_orders", Id: created.GetId(), Status: target,
		})
		if err != nil || record == nil || record.GetStatus() != target || record.GetId() != created.GetId() {
			t.Fatalf("dispatcher transition to %s failed: %s", target, status.Code(err))
		}
		return record
	}
	transition("dispatched")
	transition("in_progress")
	completed := transition("completed")
	if completed.GetAcceptanceResult() != "" {
		t.Fatal("completed order unexpectedly has an acceptance result")
	}

	conflictingReviewerID := "1"
	if conflictingReviewerID == reviewerID {
		conflictingReviewerID = "2"
	}
	_, err = client.Review(withToken(reviewerToken), &api.ReviewRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(),
		ReviewerId: conflictingReviewerID, Result: "passed",
	})
	expectCode("reviewer impersonation denied", err, codes.PermissionDenied)
	accepted, err := client.Review(withToken(reviewerToken), &api.ReviewRequest{
		Workspace: "landscape", Resource: "work_orders", Id: created.GetId(),
		ReviewerId: reviewerID, Result: "passed",
	})
	if err != nil || accepted == nil || accepted.GetId() != created.GetId() ||
		accepted.GetStatus() != "accepted" || accepted.GetAcceptanceResult() != "passed" {
		t.Fatalf("reviewer acceptance failed: %s", status.Code(err))
	}
	readback := list(viewerToken, "work_orders", title, "")
	if len(readback.GetRecords()) == 0 || readback.GetRecords()[0].GetId() != created.GetId() ||
		readback.GetRecords()[0].GetStatus() != "accepted" || readback.GetRecords()[0].GetAcceptanceResult() != "passed" {
		t.Fatal("viewer readback did not show the accepted order")
	}
	t.Logf("COURSE03_ROLE_ORDER_ID=%s", accepted.GetId())
}
