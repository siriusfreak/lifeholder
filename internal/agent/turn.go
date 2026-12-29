package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	adkagent "google.golang.org/adk/agent"
	"google.golang.org/adk/agent/llmagent"
	"google.golang.org/adk/model"
	"google.golang.org/adk/runner"
	"google.golang.org/adk/session"
	"google.golang.org/adk/tool"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// FrameType names a streamed event of a turn.
type FrameType string

const (
	FrameUserMessage FrameType = "user_message" // the stored question (View)
	FrameDelta       FrameType = "delta"        // answer text as it arrives (Text)
	FrameToolCall    FrameType = "tool_call"    // a tool started (Tool)
	FrameToolResult  FrameType = "tool_result"  // a tool finished (Tool, OK set)
	FrameProposal    FrameType = "proposal"     // a proposed action waits for approval (Proposal)
	FrameDone        FrameType = "done"         // the stored answer with resolved citations (View)
)

// Frame is one streamed event.
type Frame struct {
	Type     FrameType
	Text     string
	Tool     *ToolCall
	Proposal *ProposalRef
	View     *View
}

// Error codes stored on failed or stopped answers; the UI translates them.
const (
	CodeBudget    = "budget_exceeded"
	CodeStepLimit = "step_limit"
	CodeLLM       = "llm_error"
	CodeStopped   = "stopped"
	// CodeUnavailable: the turn could not start safely (its agent session was not tracked).
	CodeUnavailable = "unavailable"
)

// agentName is the ADK agent's name and the author of its events.
const agentName = "lifeholder"

var (
	errStepLimit = errors.New("agent: too many model calls in one turn")
	// errRunBudget: a scheduled run used up its tokens.
	errRunBudget = errors.New("agent: the run's token budget is used up")
)

// turnState is what the agent's own tools need to know about the running turn.
type turnState struct {
	scope     scope.Scope
	sessionID uuid.UUID
	// agentSession is the conversation's agent session (agent_sessions); uuid.Nil when untracked.
	agentSession uuid.UUID
	locale       string
	// touched is set once a tool that reads the household's records was called in this
	// conversation; a web search then needs confirmation (§9.3).
	touched atomic.Bool

	mu        sync.Mutex
	summaries map[uuid.UUID]string // summaries of proposals the agent's own tools created
	// risks are the base classes of the turn's tools, starts when each running call began (by
	// function call id): the call journal's columns.
	risks  map[string]string
	starts map[string]time.Time

	// given are the standing instructions the agent got in its prompt (agent_instructions).
	given []Instruction
	// run is a scheduled run's budget and counters; nil in a conversation with the person.
	run *runSpec
}

// runSpec is what a scheduled run may spend and what it spent (agent_schedules).
type runSpec struct {
	scheduleID  uuid.UUID
	runID       uuid.UUID
	allowMail   bool
	maxSteps    int
	tokenBudget int
	maxPlans    int

	steps  atomic.Int32
	tokens atomic.Int64
	plans  atomic.Int32
	calls  atomic.Int32
	// planCalls are the planning calls admitted so far (reservePlan): the model may call several
	// tools in one step, so the bound is taken before a call runs, not counted after.
	planCalls atomic.Int32
}

// reservePlan takes a slot for one more planning call and reports whether the run's max_plans
// admits it. Every planning call takes one, admitted or not; releasePlan gives it back when the
// call ended in an error (a refusal here included: ADK runs the after-callbacks for it too).
func (r *runSpec) reservePlan() bool {
	return int(r.planCalls.Add(1)) <= r.maxPlans
}

// releasePlan gives back the slot of a planning call that failed (it made no plan).
func (r *runSpec) releasePlan() { r.planCalls.Add(-1) }

// surface is the turn's agent surface.
func (st *turnState) surface() string {
	if st.run != nil {
		return agenttools.SurfaceSchedule
	}
	return agenttools.SurfaceChat
}

// caller is who the turn's tools run for: the person's assistant in a conversation, or the
// schedule (it reads and plans, autonomously; the owner's mail only when the schedule allows it).
func (st *turnState) caller() agenttools.Caller {
	if st.run == nil {
		return agenttools.ChatCaller
	}
	return agenttools.Caller{Surface: agenttools.SurfaceSchedule, Ref: st.run.scheduleID.String(), Mail: st.run.allowMail, Write: true,
		Mode: agenttools.ModeAutonomous}
}

func (st *turnState) noteProposal(id uuid.UUID, summary string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.summaries[id] = summary
}

func (st *turnState) summary(id uuid.UUID) string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.summaries[id]
}

type turnKey struct{}

func withTurn(ctx context.Context, st *turnState) context.Context {
	return context.WithValue(ctx, turnKey{}, st)
}

func turnFrom(ctx context.Context) (*turnState, bool) {
	st, ok := ctx.Value(turnKey{}).(*turnState)
	return st, ok
}

// outcome is what a turn produced.
type outcome struct {
	text      strings.Builder
	calls     []ToolCall
	proposals []ProposalRef
	status    Status
	code      string
	// planIDs are every plan the turn's tools made (generated plan tools included).
	planIDs []uuid.UUID
}

// Send starts one turn: it stores the question and returns the turn's frames. The turn runs the
// agent with the conversation's bounded history and every scope-bound tool, stores the answer
// (also when ctx is cancelled: the person pressed stop, and what arrived is kept as stopped),
// sends it as the last frame and then folds old turns into the summary when the history grew too
// long. The channel closes when the turn is over; the caller must drain it or cancel ctx.
func (s *Service) Send(ctx context.Context, sc scope.Scope, sessionID uuid.UUID, text string) (<-chan Frame, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > MaxMessageRunes {
		return nil, fmt.Errorf("%w: message must be 1..%d characters", ErrInvalid, MaxMessageRunes)
	}
	if s.models == nil {
		return nil, ErrUnavailable
	}
	release, ok := s.claim(sessionID)
	if !ok {
		return nil, ErrBusy
	}
	var sess Session
	var hist []Message
	var p prefs
	var question Message
	var given []Instruction
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if sess, err = getSession(ctx, tx, sessionID, true); err != nil {
			return err
		}
		if p, err = userPrefs(ctx, tx); err != nil {
			return err
		}
		if hist, err = listMessages(ctx, tx, sessionID, sess.SummarizedSeq, historyMessages); err != nil {
			return err
		}
		if given, err = activeInstructions(ctx, tx); err != nil {
			return err
		}
		if question, err = insertMessage(ctx, tx, sc, Message{SessionID: sessionID, Role: RoleUser, Content: text}); err != nil {
			return err
		}
		if sess.Title == "" {
			if _, err := renameSession(ctx, tx, sessionID, titleFrom(text)); err != nil {
				return err
			}
		}
		return touchSession(ctx, tx, sessionID, false)
	})
	if err != nil {
		release()
		return nil, err
	}
	s.householdPeople(ctx, sc, &p)
	frames := make(chan Frame, 16)
	go func() {
		defer release()
		defer close(frames)
		s.turn(ctx, sc, sess, p, hist, question, frames, given, nil)
	}()
	return frames, nil
}

// turn runs the agent and stores the answer; frames is closed by the caller. given are the
// standing instructions in the prompt; run is a scheduled run's budget (nil in a conversation).
func (s *Service) turn(ctx context.Context, sc scope.Scope, sess Session, p prefs, hist []Message, question Message, frames chan<- Frame,
	given []Instruction, run *runSpec) *outcome {
	emit := func(f Frame) {
		select {
		case frames <- f:
		case <-ctx.Done():
		}
	}
	qv := View{Message: question}
	emit(Frame{Type: FrameUserMessage, View: &qv})

	st := &turnState{scope: sc, sessionID: sess.ID, locale: p.Locale, summaries: map[uuid.UUID]string{}, given: given, run: run}
	st.touched.Store(sess.TouchedPrivate)
	// The tools see the assistant (or the schedule) as their caller: generated tools refuse a call
	// without one. The conversation is one agent session: its plans carry it, and what its tools
	// read marks it.
	caller := st.caller()
	var out *outcome
	if s.sessions != nil {
		track := agenttools.SessionTrack{Surface: st.surface(), ConversationID: sess.ID}
		if run != nil {
			track.ScheduleID = run.scheduleID
		}
		sid, err := s.sessions.Track(ctx, sc, track)
		if err != nil || sid == uuid.Nil {
			// Fail closed: without its session a turn's plans would carry no provenance (no mail
			// taint, no untrusted reads), so the agent does not run at all.
			s.logger.WarnContext(ctx, "agent: session not tracked, the turn fails", "session_id", sess.ID, "error", err)
			out = &outcome{status: StatusFailed, code: CodeUnavailable}
		}
		caller.Session = sid
		st.agentSession = sid
	}
	if out == nil {
		out = s.run(agenttools.WithCaller(withTurn(ctx, st), caller), st, sess, p, hist, question.Content, emit)
	}

	// The answer is stored even when the client went away: it is the record of what the agent
	// read and proposed.
	bg := context.WithoutCancel(ctx)
	answer := Message{SessionID: sess.ID, Role: RoleAssistant, Content: out.text.String(), ToolCalls: out.calls,
		Citations: keyStrings(citationKeys(out.text.String())), Proposals: out.proposals, Status: out.status,
		ErrorCode: out.code, Model: s.cfg.ModelID}
	var view View
	err := s.db.InScope(bg, sc, func(tx pgx.Tx) error {
		if _, err := getSession(bg, tx, sess.ID, true); err != nil {
			return err
		}
		stored, err := insertMessage(bg, tx, sc, answer)
		if err != nil {
			return err
		}
		if err := touchSession(bg, tx, sess.ID, st.touched.Load()); err != nil {
			return err
		}
		conv := sess.ID
		if err := recordUses(bg, tx, sc, quoted(out.text.String(), given), &conv, runIDOf(run)); err != nil {
			return err
		}
		views, err := s.views(bg, tx, []Message{stored})
		if err != nil {
			return err
		}
		view = views[0]
		return s.publishUpdated(bg, tx, sc, sess.ID, "user")
	})
	if err != nil {
		// The session was deleted meanwhile, or the database failed: nothing to show.
		s.logger.WarnContext(bg, "agent: answer not stored", "session_id", sess.ID, "error", err)
		return out
	}
	emit(Frame{Type: FrameDone, View: &view})
	if err := s.maybeSummarize(bg, sc, sess.ID, p); err != nil {
		s.logger.WarnContext(bg, "agent: summarising old turns failed", "session_id", sess.ID, "error", err)
	}
	return out
}

func (s *Service) publishUpdated(ctx context.Context, tx pgx.Tx, sc scope.Scope, sessionID uuid.UUID, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindSessionUpdated, SubjectKind: SubjectKind, SubjectID: sessionID,
		OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Origin: origin})
}

// run executes the agent and translates its events into frames.
func (s *Service) run(ctx context.Context, st *turnState, sess Session, p prefs, hist []Message, text string, emit func(Frame)) *outcome {
	out := &outcome{status: StatusComplete}
	fail := func(code string) *outcome {
		out.status, out.code = StatusFailed, code
		return out
	}
	if s.budget != nil {
		if err := s.budget.Allow(ctx); err != nil {
			return fail(CodeBudget)
		}
	}
	r, sessID, err := s.newRunner(ctx, st, sess, p, hist)
	if err != nil {
		s.logger.ErrorContext(ctx, "agent: building the runner failed", "error", err)
		return fail(CodeLLM)
	}

	calls := map[string]int{} // function call id -> index in out.calls
	sep := false              // a finished model text precedes: separate the next one
	sawPartial := false
	write := func(t string) {
		if t == "" {
			return
		}
		if sep {
			t = "\n\n" + t
			sep = false
		}
		out.text.WriteString(t)
		emit(Frame{Type: FrameDelta, Text: t})
	}
	var runErr error
	for ev, err := range r.Run(ctx, st.scope.UserID.String(), sessID, genai.NewContentFromText(text, genai.RoleUser),
		adkagent.RunConfig{StreamingMode: adkagent.StreamingModeSSE}) {
		if err != nil {
			runErr = err
			break
		}
		if ev == nil || ev.Author == "user" {
			continue
		}
		if ev.ErrorCode != "" {
			runErr = fmt.Errorf("agent: model error %s", ev.ErrorCode)
			break
		}
		if ev.Content != nil {
			for _, part := range ev.Content.Parts {
				switch {
				case part == nil || part.Thought:
				case part.FunctionCall != nil:
					tc := ToolCall{ID: part.FunctionCall.ID, Name: part.FunctionCall.Name, Label: toolLabel(part.FunctionCall.Args)}
					calls[tc.ID] = len(out.calls)
					out.calls = append(out.calls, tc)
					emit(Frame{Type: FrameToolCall, Tool: &tc})
				case part.FunctionResponse != nil:
					s.toolResult(st, part.FunctionResponse, calls, out, emit)
				case part.Text != "":
					switch {
					case ev.Partial:
						sawPartial = true
						write(part.Text)
					case !sawPartial:
						write(part.Text)
					}
				}
			}
		}
		if !ev.Partial {
			sep, sawPartial = out.text.Len() > 0, false
		}
	}
	switch {
	case runErr == nil && ctx.Err() == nil:
		return out
	case ctx.Err() != nil:
		out.status, out.code = StatusStopped, CodeStopped
		return out
	case errors.Is(runErr, llm.ErrBudgetExceeded):
		return fail(CodeBudget)
	case errors.Is(runErr, errStepLimit):
		return fail(CodeStepLimit)
	case errors.Is(runErr, errRunBudget):
		return fail(CodeBudget)
	}
	s.logger.WarnContext(ctx, "agent: turn failed", "session_id", sess.ID, "error", runErr)
	return fail(CodeLLM)
}

// toolResult records a finished tool call and surfaces proposals it created.
func (s *Service) toolResult(st *turnState, fr *genai.FunctionResponse, calls map[string]int, out *outcome, emit func(Frame)) {
	_, failed := fr.Response["error"]
	tc := ToolCall{ID: fr.ID, Name: fr.Name, OK: !failed}
	if i, ok := calls[fr.ID]; ok {
		out.calls[i].OK = !failed
		tc = out.calls[i]
	}
	emit(Frame{Type: FrameToolResult, Tool: &tc})
	if failed {
		return
	}
	for _, id := range agenttools.ResultPlanIDs(fr.Response) {
		if !slices.Contains(out.planIDs, id) {
			out.planIDs = append(out.planIDs, id)
			if st.run != nil {
				st.run.plans.Add(1)
			}
		}
	}
	// Proposing tools (agenttools.ProposalResult and the agent's own) answer with a proposal id.
	raw, _ := fr.Response["proposal_id"].(string)
	id, err := uuid.Parse(raw)
	if err != nil {
		return
	}
	for _, p := range out.proposals {
		if p.ID == id {
			return
		}
	}
	// Other modules' proposing tools (pipelines' propose_rule, gmail labels) do not hand back their
	// summary; the call's label (rule name, query) stands in until the card loads the params.
	ref := ProposalRef{ID: id, Summary: st.summary(id)}
	if ref.Summary == "" {
		ref.Summary = tc.Label
	}
	out.proposals = append(out.proposals, ref)
	emit(Frame{Type: FrameProposal, Proposal: &ref})
}

// toolLabel is the short text on a tool chip: the query or name the agent passed, if any.
func toolLabel(args map[string]any) string {
	for _, k := range []string{"query", "q", "text", "name", "event_kind"} {
		if v, ok := args[k].(string); ok && strings.TrimSpace(v) != "" {
			v = strings.Join(strings.Fields(v), " ")
			if utf8.RuneCountInString(v) > 60 {
				v = string([]rune(v)[:60]) + "…"
			}
			return v
		}
	}
	return ""
}

// newRunner builds the ADK agent for one turn over an in-memory session preloaded with the bounded
// history; the database stays the conversation's only store.
func (s *Service) newRunner(ctx context.Context, st *turnState, sess Session, p prefs, hist []Message) (*runner.Runner, string, error) {
	// Chat may read private mail and documents: the fallback processor only with the person's
	// opt-in (§9.3).
	mdl := s.models.Model(s.cfg.ModelID, llm.Policy{AllowFallback: p.FallbackPrivate, Task: "agent.turn"})
	st.mu.Lock()
	st.risks, st.starts = map[string]string{}, map[string]time.Time{}
	st.mu.Unlock()
	tools := s.tools.BuildWhere(st.scope, func(t agenttools.Tool) bool {
		if st.run != nil && !s.offeredOnSchedule(t, st.run) {
			return false
		}
		st.mu.Lock()
		st.risks[t.Name()] = agenttools.ToolRisk(t)
		st.mu.Unlock()
		return true
	})
	// The agent's own tools (web search, which needs the person's confirmation) are for a
	// conversation only.
	if st.run == nil {
		for _, t := range s.own {
			st.risks[t.Name()] = agenttools.ToolRisk(t)
			tools = append(tools, t.Build(st.scope))
		}
	}
	sys := instruction(p.Locale, p.Household, prompts.For(ctx, st.scope), s.now(), sess.Summary, s.web != nil && st.run == nil)
	instr := sys.Text + instructionsBlock(p.Locale, st.given)
	mdl = promptVersioned{LLM: mdl, version: sys.Version}
	if st.run != nil {
		instr += scheduledNote(p.Locale)
	}
	maxSteps := s.cfg.MaxSteps
	if st.run != nil {
		maxSteps = st.run.maxSteps
	}
	var steps atomic.Int32
	a, err := llmagent.New(llmagent.Config{
		Name:        agentName,
		Description: "household assistant",
		Model:       mdl,
		Tools:       tools,
		InstructionProvider: func(adkagent.ReadonlyContext) (string, error) {
			return instr, nil
		},
		BeforeModelCallbacks: []llmagent.BeforeModelCallback{
			func(adkagent.CallbackContext, *model.LLMRequest) (*model.LLMResponse, error) {
				n := steps.Add(1)
				if st.run != nil {
					st.run.steps.Store(n)
					if st.run.tokens.Load() >= int64(st.run.tokenBudget) {
						return nil, errRunBudget
					}
				}
				if int(n) > maxSteps {
					return nil, errStepLimit
				}
				return nil, nil
			},
		},
		// Before any tool of a response runs: a call to a record-reading tool marks the
		// conversation as private, so a web search in the same response already needs
		// confirmation.
		AfterModelCallbacks: []llmagent.AfterModelCallback{
			func(cbx adkagent.CallbackContext, resp *model.LLMResponse, _ error) (*model.LLMResponse, error) {
				if st.run != nil && resp != nil && resp.UsageMetadata != nil {
					st.run.tokens.Add(int64(resp.UsageMetadata.TotalTokenCount))
				}
				if readsRecords(resp) {
					st.touched.Store(true)
				}
				// Before the tools run: the session is marked with what they can bring in, so a plan
				// made in the same response already counts it (AGENT-FIRST §4, mail taint in chat).
				if err := s.markSession(cbx, st, resp); err != nil {
					return nil, err
				}
				return nil, nil
			},
		},
		// Every result goes through the envelope (A0.5) as on MCP: the model sees which fields are
		// untrusted and from where, the size ceiling applies, and what the fields carried marks the
		// conversation (mail reached through search hits, receipts or parcels taints it too).
		BeforeToolCallbacks: []llmagent.BeforeToolCallback{
			func(tcx adkagent.ToolContext, t tool.Tool, _ map[string]any) (map[string]any, error) {
				st.mu.Lock()
				st.starts[tcx.FunctionCallID()] = s.now()
				risk := st.risks[t.Name()]
				st.mu.Unlock()
				// The member's call budget over every surface (AGENT-FIRST §3.5): a used-up limit
				// answers rate_limited (budget_exceeded for writes), which the model reads and the journal keeps.
				if st.run != nil {
					st.run.calls.Add(1)
					// A run's plans are bounded: past max_plans it may only read and sum up.
					if risk != "" && risk != "R" && !st.run.reservePlan() {
						return nil, &agenttools.ToolError{Code: agenttools.CodeBudgetExceeded,
							Message: fmt.Sprintf("this scheduled run may make at most %d plans", st.run.maxPlans),
							Hint:    "do not plan more; finish with a short summary of what is left"}
					}
				}
				if s.limiter != nil {
					write := risk != "" && risk != "R"
					if err := s.limiter.Take(tcx, st.scope, s.rates.For(st.scope.UserID, uuid.Nil, write)); err != nil {
						return nil, err
					}
				}
				return nil, nil
			},
		},
		AfterToolCallbacks: []llmagent.AfterToolCallback{
			func(tcx adkagent.ToolContext, t tool.Tool, args, result map[string]any, err error) (map[string]any, error) {
				if st.run != nil && err != nil {
					st.mu.Lock()
					risk := st.risks[t.Name()]
					st.mu.Unlock()
					if risk != "" && risk != "R" {
						st.run.releasePlan()
					}
				}
				out, serr := s.sealResult(tcx, st, t.Name(), result, err)
				s.journal(tcx, st, tcx.FunctionCallID(), t.Name(), args, result, serr)
				return out, serr
			},
		},
	})
	if err != nil {
		return nil, "", err
	}
	sessions := session.InMemoryService()
	created, err := sessions.Create(ctx, &session.CreateRequest{AppName: agentName, UserID: st.scope.UserID.String()})
	if err != nil {
		return nil, "", err
	}
	for _, m := range hist {
		ev := historyEvent(m, p.Locale)
		if ev == nil {
			continue
		}
		if err := sessions.AppendEvent(ctx, created.Session, ev); err != nil {
			return nil, "", err
		}
	}
	r, err := runner.New(runner.Config{AppName: agentName, Agent: a, SessionService: sessions})
	if err != nil {
		return nil, "", err
	}
	return r, created.Session.ID(), nil
}

// sealResult puts a tool's result into the envelope and marks the session with it; an error
// becomes the ToolError JSON ({code, message, ...}) the model reads.
func (s *Service) sealResult(ctx context.Context, st *turnState, name string, result map[string]any, err error) (map[string]any, error) {
	if err != nil {
		return nil, agenttools.Classify(err, s.codes)
	}
	out, env := agenttools.Sealer{Sources: s.sources}.Seal(name, result, st.scope.UserID)
	if s.sessions != nil {
		if err := agenttools.MarkFromEnvelope(ctx, s.sessions, st.scope, st.agentSession, env); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// journal writes one tool call of the turn into the person's call journal (agent_calls): what
// the assistant called, a summary of the arguments, how it ended and how long it took.
func (s *Service) journal(ctx context.Context, st *turnState, callID, name string, args, result map[string]any, err error) {
	if s.calls == nil {
		return
	}
	st.mu.Lock()
	start, ok := st.starts[callID]
	delete(st.starts, callID)
	risk := st.risks[name]
	st.mu.Unlock()
	c := agenttools.Call{Surface: st.surface(), ClientLabel: "", Session: st.agentSession, Tool: name, Risk: risk,
		Args: args, Result: result, MailTaint: s.sources.Of(name).Mail}
	if ok {
		c.Duration = s.now().Sub(start)
	}
	if err != nil {
		c.ErrorCode, c.Result = agenttools.Classify(err, s.codes).Code, nil
	}
	s.calls.RecordCall(context.WithoutCancel(ctx), st.scope, c)
}

// markSession marks the turn's agent session with the sources of the tools resp calls.
func (s *Service) markSession(ctx context.Context, st *turnState, resp *model.LLMResponse) error {
	if s.sessions == nil || st.agentSession == uuid.Nil || resp == nil || resp.Content == nil {
		return nil
	}
	var src agenttools.Sources
	called := false
	for _, p := range resp.Content.Parts {
		if p != nil && p.FunctionCall != nil {
			src = src.Merge(s.sources.Of(p.FunctionCall.Name))
			called = true
		}
	}
	if !called {
		return nil
	}
	track := agenttools.SessionTrack{Surface: st.surface(), ConversationID: st.sessionID, Sources: src}
	if st.run != nil {
		track.ScheduleID = st.run.scheduleID
	}
	_, err := s.sessions.Track(ctx, st.scope, track)
	return err
}

// readsRecords reports a model response calling any tool other than web search: every other tool
// reads the household's records.
func readsRecords(resp *model.LLMResponse) bool {
	if resp == nil || resp.Content == nil {
		return false
	}
	for _, p := range resp.Content.Parts {
		if p != nil && p.FunctionCall != nil && p.FunctionCall.Name != WebSearchTool {
			return true
		}
	}
	return false
}

// historyEvent turns a stored message into a session event for the model's context. Web results
// go in as the agent's own (model-side) context, fenced as untrusted data, never as user input.
func historyEvent(m Message, locale string) *session.Event {
	var c *genai.Content
	author := agentName
	switch m.Role {
	case RoleUser:
		c, author = genai.NewContentFromText(m.Content, genai.RoleUser), "user"
	case RoleAssistant:
		if strings.TrimSpace(m.Content) == "" {
			return nil
		}
		c = genai.NewContentFromText(m.Content, genai.RoleModel)
	case RoleWeb:
		c = genai.NewContentFromText(webResultsIntro(locale)+"\n<untrusted_web_content>\n"+m.Content+"\n</untrusted_web_content>",
			genai.RoleModel)
	default:
		return nil
	}
	ev := session.NewEvent("history")
	ev.Author = author
	ev.Content = c
	ev.Timestamp = m.CreatedAt
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	return ev
}

// runIDOf is the scheduled run's id, nil in a conversation.
func runIDOf(run *runSpec) *uuid.UUID {
	if run == nil {
		return nil
	}
	return &run.runID
}

// offeredOnSchedule reports whether a scheduled run gets t: a generated tool only where its proto
// option offers surface schedule, and nothing that reads the owner's mail unless the schedule may.
func (s *Service) offeredOnSchedule(t agenttools.Tool, run *runSpec) bool {
	if spec, ok := agenttools.ProtoSpec(t); ok && !slices.Contains(spec.Tool.GetSurfaces(), agentv1.Surface_SURFACE_SCHEDULE) {
		return false
	}
	return run.allowMail || !s.sources.Of(t.Name()).Mail
}
