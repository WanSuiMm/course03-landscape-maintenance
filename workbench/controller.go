package workspace

import (
	"context"
	"errors"
	"log"
	"strings"
	"unicode/utf8"

	api "creatordesk.local/workspace/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	ErrMissing  = errors.New("record not found")
	ErrConflict = errors.New("transition not permitted from current state")
)

// Adapter is the domain boundary. Registering another workspace does not change the wire API.
type Adapter interface {
	Describe() *api.DescribeResponse
	List(context.Context, *api.ListRequest) ([]*api.Record, error)
	Create(context.Context, *api.CreateRequest) (*api.Record, error)
	Transition(context.Context, *api.TransitionRequest) (*api.Record, error)
	Review(context.Context, *api.ReviewRequest) (*api.Record, error)
	Rework(context.Context, *api.ReworkRequest) (*api.Record, error)
}

type Controller struct {
	api.UnimplementedWorkspaceServiceServer
	adapters map[string]Adapter
}

func NewController(adapters ...Adapter) *Controller {
	c := &Controller{adapters: make(map[string]Adapter, len(adapters))}
	for _, adapter := range adapters {
		id := adapter.Describe().GetWorkspace()
		if id == "" || c.adapters[id] != nil {
			panic("empty or duplicate workspace id")
		}
		c.adapters[id] = adapter
	}
	return c
}

func (c *Controller) lookup(id string) (Adapter, error) {
	if adapter := c.adapters[id]; adapter != nil {
		return adapter, nil
	}
	return nil, status.Error(codes.NotFound, "unknown workspace")
}

func (c *Controller) resource(id, key string) (Adapter, *api.Resource, error) {
	adapter, err := c.lookup(id)
	if err != nil {
		return nil, nil, err
	}
	for _, resource := range adapter.Describe().GetResources() {
		if resource.GetKey() == key {
			return adapter, resource, nil
		}
	}
	return nil, nil, status.Error(codes.NotFound, "unknown resource")
}

func (c *Controller) Describe(_ context.Context, req *api.DescribeRequest) (*api.DescribeResponse, error) {
	adapter, err := c.lookup(req.GetWorkspace())
	if err != nil {
		return nil, err
	}
	return adapter.Describe(), nil
}

func (c *Controller) List(ctx context.Context, req *api.ListRequest) (*api.ListResponse, error) {
	adapter, _, err := c.resource(req.GetWorkspace(), req.GetResource())
	if err != nil {
		return nil, err
	}
	limit, offset, query := req.GetLimit(), req.GetOffset(), strings.TrimSpace(req.GetQuery())
	if limit == 0 {
		limit = 30
	}
	if limit < 1 || limit > 100 || offset < 0 || offset > 100000 || !validText(query, 100) || !validText(req.GetSiteId(), 100) {
		return nil, status.Error(codes.InvalidArgument, "invalid list filter or page")
	}
	rows, err := adapter.List(ctx, &api.ListRequest{
		Workspace: req.GetWorkspace(), Resource: req.GetResource(),
		Query: query, Limit: limit + 1, Offset: offset, SiteId: req.GetSiteId(),
	})
	if err != nil {
		return nil, rpcError(ctx, "list", err)
	}
	hasMore := len(rows) > int(limit)
	if hasMore {
		rows = rows[:limit]
	}
	return &api.ListResponse{Records: rows, HasMore: hasMore}, nil
}

func (c *Controller) Create(ctx context.Context, req *api.CreateRequest) (*api.Record, error) {
	adapter, resource, err := c.resource(req.GetWorkspace(), req.GetResource())
	if err != nil {
		return nil, err
	}
	if !resource.GetCanCreate() {
		return nil, status.Error(codes.Unimplemented, "resource does not support creation")
	}
	title, detail := strings.TrimSpace(req.GetTitle()), strings.TrimSpace(req.GetDetail())
	site := strings.TrimSpace(req.GetSiteId())
	if title == "" || !validText(title, 120) || !validText(detail, 2000) || !validText(site, 100) ||
		!validText(req.GetTeamId(), 100) || !validText(req.GetMaintenanceType(), 40) || !validText(req.GetDueAt(), 40) {
		return nil, status.Error(codes.InvalidArgument, "invalid record title, detail or site")
	}
	item, err := adapter.Create(ctx, &api.CreateRequest{
		Workspace: req.GetWorkspace(), Resource: req.GetResource(), Title: title, SiteId: site, Detail: detail,
		TeamId: req.GetTeamId(), MaintenanceType: req.GetMaintenanceType(), DueAt: req.GetDueAt(),
	})
	return item, rpcError(ctx, "create", err)
}

func (c *Controller) Transition(ctx context.Context, req *api.TransitionRequest) (*api.Record, error) {
	adapter, resource, err := c.resource(req.GetWorkspace(), req.GetResource())
	if err != nil {
		return nil, err
	}
	if !resource.GetCanTransition() {
		return nil, status.Error(codes.Unimplemented, "resource does not support transitions")
	}
	if req.GetId() == "" || req.GetStatus() == "" || !validText(req.GetId(), 100) || !validText(req.GetStatus(), 40) {
		return nil, status.Error(codes.InvalidArgument, "invalid record id or target state")
	}
	item, err := adapter.Transition(ctx, req)
	return item, rpcError(ctx, "transition", err)
}

func (c *Controller) Review(ctx context.Context, req *api.ReviewRequest) (*api.Record, error) {
	adapter, resource, err := c.resource(req.GetWorkspace(), req.GetResource())
	if err != nil {
		return nil, err
	}
	if !resource.GetCanReview() {
		return nil, status.Error(codes.Unimplemented, "resource does not support review")
	}
	id, reviewerID, note := strings.TrimSpace(req.GetId()), strings.TrimSpace(req.GetReviewerId()), strings.TrimSpace(req.GetNote())
	if id == "" || reviewerID == "" || !validText(id, 100) || !validText(reviewerID, 100) || !validText(note, 1000) {
		return nil, status.Error(codes.InvalidArgument, "invalid record, reviewer or review note")
	}
	if req.GetResult() != "passed" && req.GetResult() != "rejected" {
		return nil, status.Error(codes.InvalidArgument, "review result must be passed or rejected")
	}
	if req.GetResult() == "rejected" && note == "" {
		return nil, status.Error(codes.InvalidArgument, "a rejection reason is required")
	}
	item, err := adapter.Review(ctx, &api.ReviewRequest{
		Workspace: req.GetWorkspace(), Resource: req.GetResource(), Id: id,
		ReviewerId: reviewerID, Result: req.GetResult(), Note: note,
	})
	return item, rpcError(ctx, "review", err)
}

func (c *Controller) Rework(ctx context.Context, req *api.ReworkRequest) (*api.Record, error) {
	adapter, resource, err := c.resource(req.GetWorkspace(), req.GetResource())
	if err != nil {
		return nil, err
	}
	if !resource.GetCanRework() {
		return nil, status.Error(codes.Unimplemented, "resource does not support rework")
	}
	id, dueAt := strings.TrimSpace(req.GetId()), strings.TrimSpace(req.GetDueAt())
	if id == "" || !validText(id, 100) || dueAt == "" || !validText(dueAt, 40) {
		return nil, status.Error(codes.InvalidArgument, "invalid parent record or due time")
	}
	item, err := adapter.Rework(ctx, &api.ReworkRequest{
		Workspace: req.GetWorkspace(), Resource: req.GetResource(), Id: id, DueAt: dueAt,
	})
	return item, rpcError(ctx, "rework", err)
}

func validText(value string, max int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= max && !strings.ContainsRune(value, 0)
}

func rpcError(ctx context.Context, method string, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, ErrMissing):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrConflict):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		if _, ok := status.FromError(err); ok {
			return err
		}
		log.Printf("workspace %s failed (%T)", method, err)
		return status.Error(codes.Internal, "workspace storage request failed")
	}
}
