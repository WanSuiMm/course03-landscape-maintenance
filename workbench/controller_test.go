package workspace

import (
	"context"
	"strings"
	"testing"

	api "creatordesk.local/workspace/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type exampleAdapter struct {
	listLimit int32
	review    *api.ReviewRequest
	rework    *api.ReworkRequest
}

func (*exampleAdapter) Describe() *api.DescribeResponse {
	return &api.DescribeResponse{
		Workspace: "example",
		Resources: []*api.Resource{
			{Key: "read"},
			{Key: "write", CanCreate: true, CanTransition: true, CanReview: true, CanRework: true},
		},
	}
}
func (a *exampleAdapter) List(_ context.Context, req *api.ListRequest) ([]*api.Record, error) {
	a.listLimit = req.GetLimit()
	return []*api.Record{{Id: "1"}, {Id: "2"}}, nil
}
func (*exampleAdapter) Create(_ context.Context, req *api.CreateRequest) (*api.Record, error) {
	return &api.Record{Title: req.GetTitle()}, nil
}
func (*exampleAdapter) Transition(context.Context, *api.TransitionRequest) (*api.Record, error) {
	return nil, ErrConflict
}
func (a *exampleAdapter) Review(_ context.Context, req *api.ReviewRequest) (*api.Record, error) {
	a.review = req
	return &api.Record{AcceptanceResult: req.GetResult(), ReviewNote: req.GetNote()}, nil
}
func (a *exampleAdapter) Rework(_ context.Context, req *api.ReworkRequest) (*api.Record, error) {
	a.rework = req
	return &api.Record{ReworkOfId: req.GetId()}, nil
}

func TestWorkspaceRoutingAndPageBound(t *testing.T) {
	adapter := &exampleAdapter{}
	c := NewController(adapter)
	ctx := context.Background()
	result, err := c.List(ctx, &api.ListRequest{Workspace: "example", Resource: "read", Limit: 1})
	if err != nil || !result.GetHasMore() || len(result.GetRecords()) != 1 || adapter.listLimit != 2 {
		t.Fatalf("page contract violated: %v, %v", result, err)
	}
	for _, req := range []*api.ListRequest{
		{Workspace: "missing", Resource: "read"}, {Workspace: "example", Resource: "unknown"},
	} {
		if _, err := c.List(ctx, req); status.Code(err) != codes.NotFound {
			t.Fatalf("unknown workspace/resource should be rejected: %v", err)
		}
	}
	if _, err := c.List(ctx, &api.ListRequest{Workspace: "example", Resource: "read", Limit: 101}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversized page should be rejected: %v", err)
	}
}

func TestWorkspaceWritePermissionsAndErrors(t *testing.T) {
	c := NewController(&exampleAdapter{})
	ctx := context.Background()
	if _, err := c.Create(ctx, &api.CreateRequest{Workspace: "example", Resource: "read", Title: "test"}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("write should fail for read-only resource: %v", err)
	}
	if _, err := c.Create(ctx, &api.CreateRequest{Workspace: "example", Resource: "write", Title: " \n "}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty title should be rejected: %v", err)
	}
	created, err := c.Create(ctx, &api.CreateRequest{Workspace: "example", Resource: "write", Title: " valid title "})
	if err != nil || created.GetTitle() != "valid title" {
		t.Fatalf("title should be normalized: %v / %v", created, err)
	}
	if _, err := c.Transition(ctx, &api.TransitionRequest{Workspace: "example", Resource: "write", Id: "1", Status: "done"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("invalid state change should be reported: %v", err)
	}
}

func TestReviewAndReworkRoutingAndValidation(t *testing.T) {
	adapter := &exampleAdapter{}
	c := NewController(adapter)
	ctx := context.Background()
	reviewed, err := c.Review(ctx, &api.ReviewRequest{
		Workspace: "example", Resource: "write", Id: " 12 ", ReviewerId: " 7 ",
		Result: "rejected", Note: "  incomplete pruning  ",
	})
	if err != nil || reviewed.GetAcceptanceResult() != "rejected" || reviewed.GetReviewNote() != "incomplete pruning" {
		t.Fatalf("review should route normalized fields: %v / %v", reviewed, err)
	}
	if adapter.review.GetId() != "12" || adapter.review.GetReviewerId() != "7" {
		t.Fatalf("review identifiers were not normalized: %+v", adapter.review)
	}
	if _, err := c.Review(ctx, &api.ReviewRequest{
		Workspace: "example", Resource: "write", Id: "12", ReviewerId: "7", Result: "rejected",
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("rejection without a reason should be rejected: %v", err)
	}
	if _, err := c.Review(ctx, &api.ReviewRequest{
		Workspace: "example", Resource: "write", Id: "12", ReviewerId: "7",
		Result: "passed", Note: strings.Repeat("x", 1001),
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("review note over 1000 characters should be rejected: %v", err)
	}
	if _, err := c.Review(ctx, &api.ReviewRequest{
		Workspace: "example", Resource: "read", Id: "12", ReviewerId: "7", Result: "passed",
	}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("review should require the resource capability: %v", err)
	}
	reworked, err := c.Rework(ctx, &api.ReworkRequest{
		Workspace: "example", Resource: "write", Id: "12", DueAt: "2030-01-01T00:00:00Z",
	})
	if err != nil || reworked.GetReworkOfId() != "12" || adapter.rework.GetDueAt() == "" {
		t.Fatalf("rework should route to the adapter: %v / %v", reworked, err)
	}
}
