package tasks

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is the TaskService of the web app (ARCH-V2 R0.6): the same use cases as the REST
// Server, which stays until the web app has run on this for two weeks. Requests are validated by
// the rules in tasks.proto before they get here; what the rules cannot say (a day that does not
// exist, the use cases' own checks) comes back as field errors or the REST API's codes.
type RPCServer struct{ uc UseCases }

var _ tasksv1connect.TaskServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// rpcError gives a use case's error its catalogue code, the code REST's problem answers with.
// Anything else stays as it is: the rpc interceptor answers it as internal and logs it.
func rpcError(err error) error {
	switch {
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, ErrForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_NOT_OWNER, "only the owner may do this").WithCause(err)
	case errors.Is(err, ErrAmbiguousMember):
		// The request named "the other member" where there are several: a field violation of the
		// assignee with the stable rule, which the web app's forms map like protovalidate's.
		return apperr.Field("assignee", ReasonAmbiguousMember, "the household has more than one other member: name one in assign_to_member_id")
	case errors.Is(err, ErrInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return err
}

func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

// optionalID reads an optional member id field; unset is uuid.Nil.
func optionalID(field string, s *string) (uuid.UUID, error) {
	if s == nil {
		return uuid.Nil, nil
	}
	return parseID(field, *s)
}

// memberIDs reads a repeated member id field; empty is nil (unset).
func memberIDs(field string, ss []string) ([]uuid.UUID, error) {
	if len(ss) == 0 {
		return nil, nil
	}
	out := make([]uuid.UUID, len(ss))
	for i, s := range ss {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, apperr.Field(fmt.Sprintf("%s.%d", field, i), "string.uuid", "must be a UUID")
		}
		out[i] = id
	}
	return out, nil
}

// idStrings is ids as the API writes them.
func idStrings(ids []uuid.UUID) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

// optionalDate reads an optional day field; unset is nil.
func optionalDate(field string, s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	d, err := clock.ParseDate(*s)
	if err != nil {
		return nil, apperr.Under(field, err)
	}
	return &d, nil
}

// ListTasks implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) ListTasks(ctx context.Context, req *tasksv1.ListTasksRequest) (*tasksv1.ListTasksResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	ls, err := scope.ListScopeFromProto(req.GetScope())
	if err != nil {
		return nil, apperr.Under("scope", err)
	}
	f := ListFilter{Scope: ListScope(ls), Open: req.GetState() != tasksv1.TaskState_TASK_STATE_CLOSED, Limit: int(req.GetPageSize())}
	items, err := s.uc.List(ctx, sc, f)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &tasksv1.ListTasksResponse{Items: make([]*tasksv1.Task, len(items))}
	for i, t := range items {
		out.Items[i] = taskToProto(t, sc)
	}
	return out, nil
}

// CreateTask implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) CreateTask(ctx context.Context, req *tasksv1.CreateTaskRequest) (*tasksv1.CreateTaskResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	n := NewTask{Title: req.GetTitle(), Notes: req.GetNotes(), Origin: OriginUser}
	if n.Due, err = optionalDate("due", req.Due); err != nil {
		return nil, err
	}
	if v := req.GetVisibility(); v != commonv1.Visibility_VISIBILITY_UNSPECIFIED {
		if n.Visibility, err = scope.VisibilityFromProto(v); err != nil {
			return nil, apperr.Under("visibility", err)
		}
	}
	if r := req.GetRecurrence(); r != tasksv1.Recurrence_RECURRENCE_UNSPECIFIED {
		n.Recurrence = recurrenceFromProto(r)
	}
	if req.RecurEvery != nil {
		n.RecurEvery = int(req.GetRecurEvery())
	}
	if req.RecurUnit != nil {
		n.RecurUnit = Unit(protoconv.Short(req.GetRecurUnit()))
	}
	if req.RecurFrom != nil {
		n.RecurFrom = RecurFrom(protoconv.Short(req.GetRecurFrom()))
	}
	if req.Assignee != nil {
		n.Assign = assignName(protoconv.Short(req.GetAssignee()))
	}
	if req.Rotation != nil {
		n.Rotation = rotationName(protoconv.Short(req.GetRotation()))
	}
	if n.AssignMemberID, err = optionalID("assign_to_member_id", req.AssignToMemberId); err != nil {
		return nil, err
	}
	if n.RotationMembers, err = memberIDs("rotation_member_ids", req.GetRotationMemberIds()); err != nil {
		return nil, err
	}
	t, _, err := s.uc.Create(ctx, sc, n)
	if err != nil {
		return nil, rpcError(err)
	}
	return &tasksv1.CreateTaskResponse{Task: taskToProto(t, sc)}, nil
}

// GetTask implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) GetTask(ctx context.Context, req *tasksv1.GetTaskRequest) (*tasksv1.GetTaskResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	t, err := s.uc.Get(ctx, sc, id)
	if err != nil {
		return nil, rpcError(err)
	}
	return &tasksv1.GetTaskResponse{Task: taskToProto(t, sc)}, nil
}

// UpdateTask implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) UpdateTask(ctx context.Context, req *tasksv1.UpdateTaskRequest) (*tasksv1.UpdateTaskResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	p, err := patchFromProto(req)
	if err != nil {
		return nil, err
	}
	t, err := s.uc.Update(ctx, sc, id, p)
	if err != nil {
		return nil, rpcError(err)
	}
	return &tasksv1.UpdateTaskResponse{Task: taskToProto(t, sc)}, nil
}

func patchFromProto(req *tasksv1.UpdateTaskRequest) (Patch, error) {
	p := Patch{Title: req.Title, Notes: req.Notes, ClearDue: req.GetClearDue(), ClearSnooze: req.GetClearSnooze(),
		Swap: req.GetSwap(), Skip: req.GetSkip(), ClearRotationMembers: req.GetClearRotationMembers()}
	var err error
	if p.Due, err = optionalDate("due", req.Due); err != nil {
		return Patch{}, err
	}
	if p.AssignMemberID, err = optionalID("assign_to_member_id", req.AssignToMemberId); err != nil {
		return Patch{}, err
	}
	if p.RotationMembers, err = memberIDs("rotation_member_ids", req.GetRotationMemberIds()); err != nil {
		return Patch{}, err
	}
	if p.SnoozedUntil, err = optionalDate("snoozed_until", req.SnoozedUntil); err != nil {
		return Patch{}, err
	}
	if req.Status != nil {
		st := Status(protoconv.Short(req.GetStatus()))
		p.Status = &st
	}
	if req.Visibility != nil {
		v, err := scope.VisibilityFromProto(req.GetVisibility())
		if err != nil {
			return Patch{}, apperr.Under("visibility", err)
		}
		p.Visibility = &v
	}
	if req.Priority != nil {
		pr := Priority(protoconv.Short(req.GetPriority()))
		p.Priority = &pr
	}
	if req.Recurrence != nil {
		r := recurrenceFromProto(req.GetRecurrence())
		p.Recurrence = &r
	}
	if req.RecurEvery != nil {
		e := int(req.GetRecurEvery())
		p.RecurEvery = &e
	}
	if req.RecurUnit != nil {
		u := Unit(protoconv.Short(req.GetRecurUnit()))
		p.RecurUnit = &u
	}
	if req.RecurFrom != nil {
		f := RecurFrom(protoconv.Short(req.GetRecurFrom()))
		p.RecurFrom = &f
	}
	if req.Assignee != nil {
		a := assignName(protoconv.Short(req.GetAssignee()))
		p.Assign = &a
	}
	if req.Rotation != nil {
		r := rotationName(protoconv.Short(req.GetRotation()))
		p.Rotation = &r
	}
	return p, nil
}

// DeleteTask implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) DeleteTask(ctx context.Context, req *tasksv1.DeleteTaskRequest) (*tasksv1.DeleteTaskResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	if err := s.uc.Delete(ctx, sc, id); err != nil {
		return nil, rpcError(err)
	}
	return &tasksv1.DeleteTaskResponse{}, nil
}

// ListDeadlines implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) ListDeadlines(ctx context.Context, req *tasksv1.ListDeadlinesRequest) (*tasksv1.ListDeadlinesResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	items, today, err := s.uc.Deadlines(ctx, sc, int(req.GetHorizonDays()))
	if err != nil {
		return nil, rpcError(err)
	}
	out := &tasksv1.ListDeadlinesResponse{Today: clock.FormatDate(today), Items: make([]*tasksv1.Deadline, len(items))}
	for i, it := range items {
		d := &tasksv1.Deadline{Key: it.Key, Category: enum[tasksv1.Category](string(it.Category)), Kind: it.Kind,
			Label: it.Label, Due: optionalDay(it.Due)}
		if it.Year != 0 {
			y := int32(it.Year)
			d.Year = &y
		}
		switch {
		case it.Task != nil:
			t := taskToProto(*it.Task, sc)
			d.Task, d.Source, d.Visibility, d.IsMine = t, t.GetSource(), t.GetVisibility(), t.GetIsMine()
		case it.Upcoming != nil:
			u := it.Upcoming
			// No owner = the household's deadline (a tax year): shared, not another member's.
			d.Visibility, d.IsMine = scope.VisibilityToProto(u.Visibility), u.OwnerID == sc.UserID || u.OwnerID == uuid.Nil
			if u.SourceID != uuid.Nil {
				d.Source = &commonv1.EvidenceRef{SubjectKind: u.SourceKind, SubjectId: u.SourceID.String()}
			}
		}
		out.Items[i] = d
	}
	return out, nil
}

// GetActivity implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) GetActivity(ctx context.Context, req *tasksv1.GetActivityRequest) (*tasksv1.GetActivityResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var month time.Time
	if m := req.GetMonth(); m != "" {
		if month, err = clock.ParseMonth(m); err != nil {
			return nil, apperr.Under("month", err)
		}
	}
	a, err := s.uc.Activity(ctx, sc, month)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &tasksv1.GetActivityResponse{Month: clock.FormatMonth(a.Month), Members: make([]*tasksv1.MemberActivity, len(a.Members)),
		Items: make([]*tasksv1.DoneItem, len(a.Items))}
	for i, m := range a.Members {
		out.Members[i] = &tasksv1.MemberActivity{IsMe: m.UserID == sc.UserID, Name: m.Name, Done: int32(m.Done), Assigned: int32(m.Assigned),
			MemberId: m.UserID.String()}
	}
	for i, it := range a.Items {
		out.Items[i] = &tasksv1.DoneItem{TaskId: it.TaskID.String(), Title: it.Title, CompletedAt: timestamppb.New(it.CompletedAt),
			ByMe: it.By == sc.UserID, Recurring: it.Recurring, ByMemberId: it.By.String()}
	}
	return out, nil
}

// ListTemplates implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) ListTemplates(ctx context.Context, _ *tasksv1.ListTemplatesRequest) (*tasksv1.ListTemplatesResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	items, err := s.uc.Templates(ctx, sc)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &tasksv1.ListTemplatesResponse{Items: make([]*tasksv1.Template, len(items))}
	for i, it := range items {
		out.Items[i] = templateToProto(it, sc)
	}
	return out, nil
}

// SetTemplate implements tasksv1connect.TaskServiceHandler.
func (s *RPCServer) SetTemplate(ctx context.Context, req *tasksv1.SetTemplateRequest) (*tasksv1.SetTemplateResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	ch := TemplateChange{Enabled: req.GetEnabled()}
	if ch.FirstDue, err = optionalDate("first_due", req.FirstDue); err != nil {
		return nil, err
	}
	if ch.CertExpiresOn, err = optionalDate("cert_expires_on", req.CertExpiresOn); err != nil {
		return nil, err
	}
	st, err := s.uc.SetTemplate(ctx, sc, req.GetKey(), ch)
	if err != nil {
		return nil, rpcError(err)
	}
	return &tasksv1.SetTemplateResponse{Template: templateToProto(st, sc)}, nil
}

// enum is the value of E named by a domain string (they are the short names); an unknown one is
// the zero value.
func enum[E interface {
	~int32
	Descriptor() protoreflect.EnumDescriptor
}](s string) E {
	v, _ := protoconv.Enum[E](s)
	return v
}

func recurrenceFromProto(r tasksv1.Recurrence) Recurrence {
	if r == tasksv1.Recurrence_RECURRENCE_NONE {
		return RecurNone
	}
	return Recurrence(protoconv.Short(r))
}

func optionalDay(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func optionalTimestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func taskToProto(t Task, sc scope.Scope) *tasksv1.Task {
	out := &tasksv1.Task{Id: t.ID.String(), OwnerId: t.OwnerID.String(), IsMine: t.OwnerID == sc.UserID,
		Visibility: scope.VisibilityToProto(t.Visibility), Title: t.Title, Notes: t.Notes,
		Status: enum[tasksv1.TaskStatus](string(t.Status)), CompletedAt: optionalTimestamp(t.CompletedAt),
		Origin: enum[tasksv1.TaskOrigin](string(t.Origin)), Priority: enum[tasksv1.TaskPriority](string(t.Priority)),
		EscalatedAt: optionalTimestamp(t.EscalatedAt), Recurrence: tasksv1.Recurrence_RECURRENCE_NONE,
		Category: enum[tasksv1.Category](string(CategoryOf(t.SourceKind))), RecurFrom: tasksv1.RecurFrom_RECUR_FROM_DUE,
		Rotation: tasksv1.Rotation_ROTATION_NONE, CreatedAt: timestamppb.New(t.CreatedAt), UpdatedAt: timestamppb.New(t.UpdatedAt),
		Due: optionalDay(t.Due), SnoozedUntil: optionalDay(t.SnoozedUntil)}
	if t.Recurrence != RecurNone {
		out.Recurrence = enum[tasksv1.Recurrence](string(t.Recurrence))
	}
	if t.RecurFrom != "" {
		out.RecurFrom = enum[tasksv1.RecurFrom](string(t.RecurFrom))
	}
	if t.Rotation != "" {
		out.Rotation = enum[tasksv1.Rotation](string(t.Rotation))
	}
	if t.Recurrence == RecurCustom {
		every, unit := int32(t.RecurEvery), enum[tasksv1.RecurUnit](string(t.RecurUnit))
		out.RecurEvery, out.RecurUnit = &every, &unit
	}
	if t.AssigneeID != uuid.Nil {
		a, id := tasksv1.Assignee_ASSIGNEE_OTHER, t.AssigneeID.String()
		if t.AssigneeID == sc.UserID {
			a = tasksv1.Assignee_ASSIGNEE_ME
		}
		out.Assignee, out.AssigneeMemberId = &a, &id
	}
	if t.Rotation == RotationRoundRobin {
		out.RotationMemberIds = idStrings(t.RotationMembers)
	}
	if t.CompletedBy != uuid.Nil && t.Status == StatusDone {
		me := t.CompletedBy == sc.UserID
		out.CompletedByMe = &me
	}
	if t.SourceKind != "" {
		out.Source = &commonv1.EvidenceRef{SubjectKind: t.SourceKind, SubjectId: t.SourceID.String()}
	}
	return out
}

func templateToProto(st TemplateState, sc scope.Scope) *tasksv1.Template {
	out := &tasksv1.Template{Key: st.Key, Shared: st.Shared, Enabled: st.Enabled, EnabledByMe: st.EnabledByMe,
		NeedsCertDate: st.NeedsCertDate, Recurrence: tasksv1.Recurrence_RECURRENCE_NONE, RecurFrom: tasksv1.RecurFrom_RECUR_FROM_DUE,
		CertExpiresOn: optionalDay(st.CertExpiresOn)}
	if st.Enabled && st.EnabledBy != uuid.Nil {
		out.EnabledByMemberId = st.EnabledBy.String()
	}
	if st.Every > 0 {
		r, every, unit, err := Interval(st.Every, st.Unit)
		if err == nil {
			out.Recurrence, out.RecurFrom = enum[tasksv1.Recurrence](string(r)), enum[tasksv1.RecurFrom](string(st.From))
			if r == RecurCustom {
				e, u := int32(every), enum[tasksv1.RecurUnit](string(unit))
				out.RecurEvery, out.RecurUnit = &e, &u
			}
		}
	}
	if st.Next != nil {
		out.Next = taskToProto(*st.Next, sc)
	}
	if f := st.Rundfunk; f != nil {
		out.Rundfunk = &tasksv1.RundfunkFinding{Since: clock.FormatDate(f.Since), Debits: int32(f.Debits),
			Accounts: int32(f.Accounts), Numbers: append([]string{}, f.Numbers...), Double: f.Double}
	}
	return out
}
