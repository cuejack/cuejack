package local

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/wire"
)

var statusOf = map[service.Code]int{
	service.InvalidArgument:  http.StatusBadRequest,
	service.PermissionDenied: http.StatusForbidden,
	service.NotFound:         http.StatusNotFound,
	service.Conflict:         http.StatusConflict,
	service.Unavailable:      http.StatusServiceUnavailable,
	service.Internal:         http.StatusInternalServerError,
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = service.EncodeJSON(w, value)
}

// respond writes a value or a {"code","message"} error body. Errors that are not
// service errors become internal without exposing their text.
func respond(w http.ResponseWriter, r *http.Request, value any, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, value)
		return
	}
	e := answerError(r, err).Fitted()
	status, ok := statusOf[e.Code]
	if !ok {
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, e)
}

// answerError is the service error a request answers with. An untyped error
// of a request whose context did not end is internal without its text.
func answerError(r *http.Request, err error) *service.Error {
	var e *service.Error
	if !errors.As(err, &e) || e.Code == service.Internal {
		if r.Context().Err() != nil {
			return service.ErrCancelled
		}
	}
	if e == nil {
		e = &service.Error{Code: service.Internal, Message: "internal service error"}
	}
	return e
}

func invalid(message string) error {
	return &service.Error{Code: service.InvalidArgument, Message: message}
}

func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1024*1024)
	if err := decodeOne(r.Body, value); errors.Is(err, errNotOne) {
		respond(w, r, nil, invalid(err.Error()))
		return false
	} else if e := (*service.Error)(nil); errors.As(err, &e) {
		// A field's own refusal (service.Given) says what it needs.
		respond(w, r, nil, e)
		return false
	} else if err != nil {
		respond(w, r, nil, invalid(decodeMessage(err)))
		return false
	}
	return true
}

var errNotOne = service.ErrNotOneDocument

// decodeOne reads exactly one JSON document of value's form from body
// (service.DecodeStrict).
func decodeOne(body io.Reader, value any) error { return service.DecodeStrict(body, value) }

// decodeMessage describes a body error in terms of JSON fields, never Go types.
func decodeMessage(err error) string {
	var typeErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &typeErr):
		if typeErr.Field == "" {
			return "request body must be a JSON object"
		}
		return "field " + typeErr.Field + " must be " + jsonKind(typeErr.Type)
	case errors.As(err, &syntaxErr), errors.Is(err, io.ErrUnexpectedEOF):
		return "request body is not valid JSON"
	case errors.As(err, &tooLarge):
		return "request body exceeds 1 MiB"
	case errors.Is(err, io.EOF):
		return "request body is empty"
	case errors.Is(err, service.ErrInput):
		return err.Error()
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return "unknown field " + strings.TrimPrefix(err.Error(), "json: unknown field ")
	}
	return "request body must be a JSON object"
}

func jsonKind(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "an integer"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Bool:
		return "true or false"
	case reflect.String:
		return "a string"
	case reflect.Slice, reflect.Array:
		return "an array"
	}
	return "an object"
}

func cursor(r *http.Request) (int64, error) {
	return intQuery(r, "after")
}

func intQuery(r *http.Request, name string) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, invalid(name + " must be a nonnegative integer")
	}
	return n, nil
}

func boolQuery(r *http.Request, name string) (bool, error) {
	switch r.URL.Query().Get(name) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	}
	return false, invalid(name + " must be true or false")
}

// waitQuery reads the wait query parameter of a bounded long read and extends
// the server's write deadline for that read only. It responds with the error
// and reports false when the parameter is bad.
func waitQuery(w http.ResponseWriter, r *http.Request) (time.Duration, bool) {
	var wait time.Duration
	if raw := r.URL.Query().Get("wait"); raw != "" {
		var err error
		if wait, err = time.ParseDuration(raw); err != nil {
			respond(w, r, nil, invalid("wait must be a duration such as 30s"))
			return 0, false
		}
	}
	if wait > 0 && wait <= service.MaxNoticeWait {
		err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(wait + 5*time.Second))
		if err != nil && !errors.Is(err, http.ErrNotSupported) {
			respond(w, r, nil, err)
			return 0, false
		}
	}
	return wait, true
}

// purgeWrite bounds a purge request's answer: one delete-only host runs
// for at most four minutes (executor.Purge).
const purgeWrite = 5 * time.Minute

// profileWrite bounds a profile's answer: a CPU profile runs at most
// service.MaxProfileSecs.
const profileWrite = (service.MaxProfileSecs + 30) * time.Second

// priceWrite bounds an asked price refresh's answer.
const priceWrite = service.MaxPriceWait + 5*time.Second

// compactWrite bounds a compact's answer: VACUUM of a ledger of a few
// hundred megabytes takes seconds.
const compactWrite = 10 * time.Minute

// call decodes a JSON body into In and responds with the operation's result.
func call[In, Out any](op func(*http.Request, In) (Out, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in In
		if decode(w, r, &in) {
			out, err := op(r, in)
			respond(w, r, out, err)
		}
	}
}

// get responds with a read operation's result.
func get[Out any](op func(*http.Request) (Out, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := op(r)
		respond(w, r, out, err)
	}
}

// newHandler routes every operation on both sockets. The role is fixed by the
// listener that owns this handler; the service enforces it per operation, so
// owner-only routes on the agent socket answer permission_denied.
// served names the TCP listeners that serve now for health: remoteMCP, ownerWeb.
// Each socket's entry checks the originators a request names (checkedEntry).
func newHandler(svc *service.Service, role service.Role, env Environment, relayed *relays, served func() map[string]string) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST "+relayPath, relayed.serve(role))
	q := func(r *http.Request, name string) string { return r.URL.Query().Get(name) }
	m.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		h := map[string]string{"status": "ok", "api": "v1", "role": role.String()}
		if env.Summary != "" {
			h["environment"] = env.Summary
		}
		if role == service.Owner && env.Build != "" {
			h["build"] = env.Build
		}
		if role == service.Owner && len(env.Names) > 0 {
			h["environmentNames"] = strings.Join(env.Names, " ")
		}
		// The digest follows the daemon's reloads of the file; a daemon given
		// its configuration in memory reports the one it started with.
		if role == service.Owner {
			if digest := cmp.Or(svc.ProfilesDigest(), env.Profiles); digest != "" {
				h["profilesDigest"] = digest
			}
			// A capability, so setup never restarts a daemon that loads the
			// file by itself.
			if svc.ReloadsProfiles() {
				h["profilesReload"] = "on"
			}
		}
		if served != nil {
			maps.Copy(h, served())
		}
		writeJSON(w, 200, h)
	})
	m.HandleFunc("POST "+filesPath, func(w http.ResponseWriter, r *http.Request) {
		// The body is the file's bytes, bounded here; the
		// caller-side reader read them.
		name, err := url.QueryUnescape(r.Header.Get(FileNameHeader))
		if err != nil {
			respond(w, r, nil, invalid("the file name header is not valid"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, files.MaxFileBytes+1)
		out, err := svc.Upload(r.Context(), role, name, r.Body)
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			err = invalid(files.ErrTooLarge.Error() + ".")
		}
		respond(w, r, out, err)
	})
	m.HandleFunc("POST /v1/delegate", call(func(r *http.Request, in service.DelegateRequest) (service.Task, error) {
		return svc.Delegate(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/tasks", get(func(r *http.Request) (service.TaskPage, error) {
		all, err := boolQuery(r, "all")
		if err != nil {
			return service.TaskPage{}, err
		}
		assigned, err := boolQuery(r, "assigned")
		if err != nil {
			return service.TaskPage{}, err
		}
		limit, err := intQuery(r, "limit")
		if err != nil {
			return service.TaskPage{}, err
		}
		asking, err := boolQuery(r, "asking")
		if err != nil {
			return service.TaskPage{}, err
		}
		return svc.Tasks(r.Context(), role, service.TasksQuery{Asking: asking, Originator: q(r, "originator"), State: q(r, "state"), Reason: q(r, "reason"),
			All: all, Cursor: q(r, "cursor"), Assigned: assigned, View: q(r, "view"), Limit: int(limit)})
	}))
	m.HandleFunc("GET /v1/tasks/{id}", get(func(r *http.Request) (service.TaskDetail, error) {
		n, err := intQuery(r, "activity")
		if err != nil {
			return service.TaskDetail{}, err
		}
		head, err := boolQuery(r, "head")
		if err != nil {
			return service.TaskDetail{}, err
		}
		prewake, err := boolQuery(r, "prewake")
		if err != nil {
			return service.TaskDetail{}, err
		}
		return svc.Task(r.Context(), role, r.PathValue("id"), service.TaskQuery{Originator: q(r, "originator"), Activity: int(min(n, 1<<20)), Head: head,
			Prewake: prewake, ExecutorIncarnation: q(r, "executorIncarnation"), ApprovalID: q(r, "approval")})
	}))
	m.HandleFunc("GET /v1/tasks/{id}/now", get(func(r *http.Request) ([]service.StatusLine, error) {
		return svc.TaskNow(r.Context(), role, r.PathValue("id"))
	}))
	m.HandleFunc("POST /v1/tasks/{id}/message", call(func(r *http.Request, in service.MessageRequest) (service.Message, error) {
		return svc.Message(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("POST /v1/tasks/{id}/cancel", call(func(r *http.Request, in service.CancelRequest) (service.Task, error) {
		return svc.Cancel(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("POST /v1/tasks/accept", call(func(r *http.Request, in service.AcceptRequest) (service.Acceptances, error) {
		return svc.AcceptTasks(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/tasks/{id}/accept", call(func(r *http.Request, in service.OriginatorRequest) (service.Task, error) {
		return svc.Accept(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("POST /v1/tasks/{id}/resolve", call(func(r *http.Request, in service.ResolveRequest) (service.Task, error) {
		return svc.Resolve(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("POST /v1/notices", func(w http.ResponseWriter, r *http.Request) {
		wait, ok := waitQuery(w, r)
		var in service.NoticesRequest
		if ok && decode(w, r, &in) {
			in.Wait = wait
			out, err := svc.Notices(r.Context(), role, in)
			respond(w, r, out, err)
		}
	})
	m.HandleFunc("GET /v1/watch", func(w http.ResponseWriter, r *http.Request) {
		in := service.WatchRequest{Originator: q(r, "originator"), TaskID: q(r, "task"), ContextID: q(r, "context"), Cursor: q(r, "cursor")}
		limit, err := intQuery(r, "limit")
		if err != nil {
			respond(w, r, nil, err)
			return
		}
		in.Limit = int(min(limit, 1<<20))
		switch q(r, "detail") {
		case "", "lines":
		case "full":
			in.Full = true
		default:
			respond(w, r, nil, invalid("detail must be lines or full"))
			return
		}
		if raw := q(r, "wait"); raw != "" {
			if in.Wait, err = time.ParseDuration(raw); err != nil {
				respond(w, r, nil, invalid("wait must be a duration such as 20s"))
				return
			}
		}
		if in.Wait > 0 && in.Wait <= service.MaxWatchWait {
			// Only this bounded read extends the normal server write deadline.
			err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(in.Wait + 5*time.Second))
			if err != nil && !errors.Is(err, http.ErrNotSupported) {
				respond(w, r, nil, err)
				return
			}
		}
		out, err := svc.Watch(r.Context(), role, in)
		respond(w, r, out, err)
	})
	m.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		closed, err := boolQuery(r, "closed")
		if err != nil {
			respond(w, r, nil, err)
			return
		}
		in := service.StatusRequest{Closed: closed, Since: q(r, "since")}
		if in.Usage, err = boolQuery(r, "usage"); err != nil {
			respond(w, r, nil, err)
			return
		}
		if in.RefreshUsage, err = boolQuery(r, "refresh"); err != nil {
			respond(w, r, nil, err)
			return
		}
		if raw := q(r, "wait"); raw != "" {
			if in.Wait, err = time.ParseDuration(raw); err != nil {
				respond(w, r, nil, invalid("wait must be a duration such as 20s"))
				return
			}
		}
		if in.Wait > 0 && in.Wait <= service.MaxStatusWait {
			// Only this bounded read extends the normal server write deadline.
			err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(in.Wait + 5*time.Second))
			if err != nil && !errors.Is(err, http.ErrNotSupported) {
				respond(w, r, nil, err)
				return
			}
		}
		out, err := svc.Status(r.Context(), role, in)
		respond(w, r, out, err)
	})
	m.HandleFunc("GET /v1/setup", get(func(r *http.Request) (service.Setup, error) {
		return svc.Setup(r.Context(), role, service.SetupRequest{Check: r.URL.Query()["check"]})
	}))
	agents := func(r *http.Request) (service.AgentsRequest, error) {
		gone, err := boolQuery(r, "gone")
		return service.AgentsRequest{Originator: q(r, "originator"), Scope: q(r, "scope"), Cwd: q(r, "cwd"), Gone: gone}, err
	}
	m.HandleFunc("GET /v1/agents", get(func(r *http.Request) (service.AgentList, error) {
		in, err := agents(r)
		if err != nil {
			return service.AgentList{}, err
		}
		return svc.Agents(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/agents/{agent}", get(func(r *http.Request) (service.AgentDetail, error) {
		in, err := agents(r)
		if err != nil {
			return service.AgentDetail{}, err
		}
		return svc.Agent(r.Context(), role, service.AgentRequest{AgentsRequest: in, Agent: r.PathValue("agent")})
	}))
	m.HandleFunc("POST /v1/agents/forget", call(func(r *http.Request, in service.ForgetAgentRequest) (service.AgentView, error) {
		return svc.ForgetAgent(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/agents/hide", call(func(r *http.Request, in service.HideSessionsRequest) (struct{}, error) {
		return struct{}{}, svc.HideSessions(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/agents/unhide", call(func(r *http.Request, in service.AgentRequest) (service.AgentView, error) {
		return svc.UnhideAgent(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/agents/observe", call(func(r *http.Request, in service.ObserveRequest) (service.Observed, error) {
		return svc.Observe(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/agents/usage", call(func(r *http.Request, in service.UsageReportRequest) (service.Observed, error) {
		return svc.ReportUsage(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/waiters", call(func(r *http.Request, in service.WaiterRequest) (service.Liveness, error) {
		return svc.RegisterWaiter(service.WithPeer(r.Context(), peerPID(r)), role, in)
	}))
	m.HandleFunc("POST /v1/calls", call(func(r *http.Request, in service.CallSessionRequest) (struct{}, error) {
		return svc.NameCall(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/waiters/release", call(func(r *http.Request, in service.WaiterRequest) (map[string]bool, error) {
		return svc.ReleaseWaiter(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/waiters/poll", func(w http.ResponseWriter, r *http.Request) {
		wait, ok := waitQuery(w, r)
		var in service.WaiterRequest
		if ok && decode(w, r, &in) {
			out, err := svc.Poll(r.Context(), role, in, wait)
			respond(w, r, out, err)
		}
	})
	m.HandleFunc("POST /v1/hooks/turn", call(func(r *http.Request, in service.HookRequest) (service.HookAnswer, error) {
		return svc.Hook(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/prompts", call(func(r *http.Request, in service.PromptOpenRequest) (service.PromptOpened, error) {
		return svc.OpenPrompt(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/prompts/wait", func(w http.ResponseWriter, r *http.Request) {
		wait, ok := waitQuery(w, r)
		var in service.PromptRef
		if ok && decode(w, r, &in) {
			out, err := svc.WaitPrompt(r.Context(), role, in, wait)
			respond(w, r, out, err)
		}
	})
	m.HandleFunc("POST /v1/prompts/close", call(func(r *http.Request, in service.PromptClose) (map[string]bool, error) {
		return svc.ClosePrompt(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/waiters/unknown", call(func(r *http.Request, in service.PeerUnknownRequest) (map[string]bool, error) {
		return svc.PeerUnknown(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/waiters/delivery", call(func(r *http.Request, in service.DeliveryReportRequest) (map[string]bool, error) {
		return svc.DeliveryReport(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/waiters/input", call(func(r *http.Request, in service.InputReportRequest) (map[string]bool, error) {
		return svc.InputReport(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/waiters/stop", call(func(r *http.Request, in service.StopReportRequest) (map[string]bool, error) {
		return svc.StopReport(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/inputs", call(func(r *http.Request, in service.InputRequest) (service.InputView, error) {
		return svc.SendInput(r.Context(), role, "", in)
	}))
	m.HandleFunc("GET /v1/agents/{handle}/conversation", get(func(r *http.Request) (service.Conversation, error) {
		return svc.Conversation(r.Context(), role, service.ConversationRequest{Handle: r.PathValue("handle"), Before: q(r, "before")})
	}))
	m.HandleFunc("GET /v1/inputs/{id}", get(func(r *http.Request) (service.InputView, error) {
		return svc.Input(r.Context(), role, r.PathValue("id"))
	}))
	m.HandleFunc("POST /v1/waiters/offers", call(func(r *http.Request, in service.WaiterRequest) (service.Offers, error) {
		return svc.Offers(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/notices/ack", call(func(r *http.Request, in service.AckRequest) (map[string]int, error) {
		return svc.Ack(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/digests/{id}", get(func(r *http.Request) (service.DigestView, error) {
		return svc.Digest(r.Context(), role, q(r, "originator"), r.PathValue("id"))
	}))
	m.HandleFunc("GET /v1/sessions/view", get(func(r *http.Request) (service.SessionView, error) {
		return svc.SessionView(r.Context(), role, service.SessionViewRequest{Sessions: r.URL.Query()["session"]})
	}))
	m.HandleFunc("POST /v1/digests/{id}/release", call(func(r *http.Request, in service.ReleaseDigestRequest) (service.ReleasedDigest, error) {
		return svc.ReleaseDigest(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("GET /v1/originators", get(func(r *http.Request) (service.RegistrationPage, error) {
		return svc.Originators(r.Context(), role, q(r, "plugin"), q(r, "cursor"))
	}))
	m.HandleFunc("GET /v1/approvals", get(func(r *http.Request) (service.ApprovalPage, error) {
		all, err := boolQuery(r, "all")
		if err != nil {
			return service.ApprovalPage{}, err
		}
		return svc.Approvals(r.Context(), role, q(r, "originator"), q(r, "cursor"), all)
	}))
	m.HandleFunc("GET /v1/approvals/{id}", get(func(r *http.Request) (service.Approval, error) {
		return svc.Approval(r.Context(), role, q(r, "originator"), r.PathValue("id"))
	}))
	m.HandleFunc("POST /v1/approvals/{id}/decide", call(func(r *http.Request, in service.DecideRequest) (service.Approval, error) {
		return svc.Decide(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("GET /v1/questions", get(func(r *http.Request) (service.QuestionPage, error) {
		all, err := boolQuery(r, "all")
		if err != nil {
			return service.QuestionPage{}, err
		}
		return svc.Questions(r.Context(), role, q(r, "originator"), q(r, "cursor"), all)
	}))
	m.HandleFunc("GET /v1/questions/{id}", get(func(r *http.Request) (service.Question, error) {
		return svc.Question(r.Context(), role, q(r, "originator"), r.PathValue("id"))
	}))
	m.HandleFunc("POST /v1/questions/{id}/answer", call(func(r *http.Request, in service.AnswerRequest) (service.Question, error) {
		return svc.Answer(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("GET /v1/usage", get(func(r *http.Request) (service.UsageAnswer, error) {
		limit := 0
		if v := q(r, "limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return service.UsageAnswer{}, &service.Error{Code: service.InvalidArgument, Message: "limit must be 1 to 200."}
			}
			limit = n
		}
		// machines asks for the read across machines: a request without it,
		// as an earlier client sends it, gets this machine's answer in the
		// shape that client reads.
		prices, err := boolQuery(r, "prices")
		if err != nil {
			return service.UsageAnswer{}, err
		}
		machines, err := boolQuery(r, "machines")
		if err != nil {
			return service.UsageAnswer{}, err
		}
		return svc.Usage(r.Context(), role, service.UsageQuery{Originator: q(r, "originator"), Since: q(r, "since"), Until: q(r, "until"),
			By: q(r, "by"), Limit: limit, Zone: q(r, "zone"), Prices: prices, Machines: machines, Machine: q(r, "machine")})
	}))
	// The shaped usage view: the owner's, from one read.
	m.HandleFunc("GET /v1/usage/view", get(func(r *http.Request) (usageview.View, error) {
		if role != service.Owner {
			return usageview.View{}, &service.Error{Code: service.PermissionDenied, Message: "Only the owner reads the usage view."}
		}
		seq, err := seqQuery(r)
		if err != nil {
			return usageview.View{}, err
		}
		sel := usageview.Selection{Period: q(r, "period"), From: q(r, "from"), To: q(r, "to"), By: q(r, "by"), Machine: q(r, "machine"), Zone: q(r, "zone")}
		return usageview.Read(r.Context(), ownerUsage{svc}, sel, seq, time.Now())
	}))
	// The limit cards' document: the owner's, merged across machines.
	m.HandleFunc("GET /v1/limits/view", get(func(r *http.Request) (limitsview.View, error) {
		if role != service.Owner {
			return limitsview.View{}, &service.Error{Code: service.PermissionDenied, Message: "Only the owner reads the limits."}
		}
		seq, err := seqQuery(r)
		if err != nil {
			return limitsview.View{}, err
		}
		return limitsview.Read(r.Context(), ownerLimits{svc}, seq, time.Now())
	}))
	m.HandleFunc("GET /v1/providers", get(func(r *http.Request) (service.ProviderList, error) {
		return svc.MachineProviders(r.Context(), role, q(r, "machine"))
	}))
	m.HandleFunc("POST /v1/contexts/{id}/adjust", call(func(r *http.Request, in service.AdjustRequest) (service.Context, error) {
		return svc.Adjust(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("POST /v1/contexts/{id}/close", call(func(r *http.Request, in service.OriginatorRequest) (service.Context, error) {
		return svc.Close(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("POST /v1/workspaces", call(func(r *http.Request, in service.WorkspaceCreateRequest) (service.CreatedWorkspace, error) {
		return svc.CreateWorkspace(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/workspaces", get(func(r *http.Request) (service.WorkspaceList, error) {
		all, err := boolQuery(r, "all")
		if err != nil {
			return service.WorkspaceList{}, err
		}
		return svc.Workspaces(r.Context(), role, service.WorkspacesQuery{Originator: q(r, "originator"), All: all})
	}))
	m.HandleFunc("GET /v1/workspaces/{ref}", get(func(r *http.Request) (service.Workspace, error) {
		return svc.Workspace(r.Context(), role, r.PathValue("ref"), service.OriginatorRequest{Originator: q(r, "originator")})
	}))
	m.HandleFunc("POST /v1/workspaces/{ref}/close", call(func(r *http.Request, in service.WorkspaceCloseRequest) (service.Workspace, error) {
		return svc.CloseWorkspace(r.Context(), role, r.PathValue("ref"), in)
	}))
	m.HandleFunc("POST /v1/finished", call(func(r *http.Request, in service.FinishedRequest) (service.FinishedList, error) {
		return svc.Finished(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/finished/{id}/close", call(func(r *http.Request, _ struct{}) (service.FinishedWorkspace, error) {
		return svc.CloseFinished(r.Context(), role, r.PathValue("id"))
	}))
	m.HandleFunc("GET /v1/repo-bases", get(func(r *http.Request) (service.RepoBaseList, error) {
		return svc.RepoBases(r.Context(), role)
	}))
	m.HandleFunc("POST /v1/repo-bases/clear", call(func(r *http.Request, in service.RepoBaseClearRequest) (service.RepoBase, error) {
		return svc.ClearRepoBase(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/sessions/handoff", call(func(r *http.Request, in service.HandoffRequest) (service.Handoff, error) {
		return svc.Handoff(r.Context(), role, in)
	}))
	// A purge reads harness files and runs a delete-only host: these two
	// alone extend the write deadline.
	m.HandleFunc("POST /v1/sessions/purge-candidates", func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(purgeWrite))
		call(func(r *http.Request, in service.PurgeRequest) (service.PurgeList, error) {
			return svc.PurgeCandidates(r.Context(), role, in)
		})(w, r)
	})
	m.HandleFunc("POST /v1/sessions/{id}/purge", func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(purgeWrite))
		call(func(r *http.Request, in service.PurgeRequest) (service.PurgeSession, error) {
			return svc.PurgeOne(r.Context(), role, r.PathValue("id"), in)
		})(w, r)
	})
	// The CLI imported a key file: the push worker reads it again. Owner
	// only, as the service checks.
	m.HandleFunc("POST /v1/push/reload", call(func(r *http.Request, _ struct{}) (service.PushReload, error) {
		return svc.ReloadPush(r.Context(), role)
	}))
	// An asked price refresh answers within service.MaxPriceWait.
	m.HandleFunc("POST /v1/prices/refresh", func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(priceWrite))
		call(func(r *http.Request, _ struct{}) (price.Result, error) {
			return svc.RefreshPrices(r.Context(), role)
		})(w, r)
	})
	m.HandleFunc("GET /v1/runtime", get(func(r *http.Request) (service.RuntimeHealth, error) {
		return svc.Runtime(r.Context(), role)
	}))
	// A CPU profile answers after its seconds.
	m.HandleFunc("POST /v1/runtime/profile", func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(profileWrite))
		call(func(r *http.Request, in service.RuntimeProfileRequest) (service.RuntimeProfile, error) {
			return svc.RuntimeProfile(r.Context(), role, in)
		})(w, r)
	})
	// A compact holds the ledger while it rebuilds the file.
	m.HandleFunc("POST /v1/ledger/compact", func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(compactWrite))
		call(func(r *http.Request, _ struct{}) (service.Compaction, error) {
			return svc.Compact(r.Context(), role)
		})(w, r)
	})
	m.HandleFunc("POST /v1/profiles", call(func(r *http.Request, in service.ProfileWrite) (service.ProfilesChange, error) {
		return svc.CreateProfile(r.Context(), role, in)
	}))
	m.HandleFunc("PATCH /v1/profiles/{name}", call(func(r *http.Request, in service.ProfileWrite) (service.ProfilesChange, error) {
		in.Name = r.PathValue("name")
		return svc.EditProfile(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/profiles/{name}/remove", call(func(r *http.Request, _ struct{}) (service.ProfilesChange, error) {
		return svc.RemoveProfile(r.Context(), role, r.PathValue("name"))
	}))
	m.HandleFunc("PATCH /v1/providers/{name}", call(func(r *http.Request, in service.ProviderWrite) (service.ProfilesChange, error) {
		in.Name = r.PathValue("name")
		return svc.SetProvider(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/providers/{name}/remove", call(func(r *http.Request, _ struct{}) (service.ProfilesChange, error) {
		return svc.RemoveProvider(r.Context(), role, r.PathValue("name"))
	}))
	// Schedules: one route set for the owner and for agents, which act for
	// their originator.
	m.HandleFunc("GET /v1/caller", get(func(r *http.Request) (service.Caller, error) {
		return svc.Caller(r.Context(), role, q(r, "session"))
	}))
	m.HandleFunc("POST /v1/schedules", call(func(r *http.Request, in service.ScheduleRequest) (service.ScheduleView, error) {
		return svc.CreateSchedule(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/schedules", get(func(r *http.Request) (service.ScheduleList, error) {
		all, err := boolQuery(r, "all")
		if err != nil {
			return service.ScheduleList{}, err
		}
		return svc.Schedules(r.Context(), role, service.ScheduleQuery{Originator: q(r, "originator"), All: all})
	}))
	m.HandleFunc("GET /v1/schedules/{ref}", get(func(r *http.Request) (service.ScheduleView, error) {
		return svc.ScheduleShow(r.Context(), role, r.PathValue("ref"), service.ScheduleRef{Originator: q(r, "originator")})
	}))
	m.HandleFunc("PATCH /v1/schedules/{ref}", call(func(r *http.Request, in service.ScheduleEditRequest) (service.ScheduleView, error) {
		return svc.EditSchedule(r.Context(), role, r.PathValue("ref"), in)
	}))
	for verb, op := range map[string]func(context.Context, service.Role, string, service.ScheduleRef) (service.ScheduleView, error){
		"pause": svc.PauseSchedule, "resume": svc.ResumeSchedule, "delete": svc.DeleteSchedule, "claim": svc.ClaimSchedule,
	} {
		m.HandleFunc("POST /v1/schedules/{ref}/"+verb, call(func(r *http.Request, in service.ScheduleRef) (service.ScheduleView, error) {
			return op(r.Context(), role, r.PathValue("ref"), in)
		}))
	}
	m.HandleFunc("POST /v1/schedules/{ref}/run", call(func(r *http.Request, in service.ScheduleRef) (service.ScheduleRun, error) {
		return svc.RunSchedule(r.Context(), role, r.PathValue("ref"), in)
	}))
	m.HandleFunc("GET /v1/settings", get(func(r *http.Request) (service.Settings, error) {
		return svc.Settings(r.Context(), role)
	}))
	m.HandleFunc("PATCH /v1/settings", call(func(r *http.Request, in service.SettingsPatch) (service.Settings, error) {
		return svc.UpdateSettings(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/grants", call(func(r *http.Request, in service.GrantRequest) (service.IssuedGrant, error) {
		return svc.CreateGrant(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/grants", get(func(r *http.Request) (service.GrantList, error) {
		return svc.Grants(r.Context(), role)
	}))
	m.HandleFunc("POST /v1/grants/{id}/revoke", call(func(r *http.Request, _ struct{}) (service.RemoteGrant, error) {
		return svc.RevokeGrant(r.Context(), role, r.PathValue("id"))
	}))
	m.HandleFunc("POST /v1/grants/{id}/scope", call(func(r *http.Request, in service.GrantScopeRequest) (service.RemoteGrant, error) {
		return svc.SetGrantScope(r.Context(), role, r.PathValue("id"), in)
	}))
	m.HandleFunc("GET /v1/connections", get(func(r *http.Request) (service.ConnectionList, error) {
		return svc.Connections(r.Context(), role)
	}))
	m.HandleFunc("POST /v1/connections/{code}/decide", call(func(r *http.Request, in service.ConnectionDecision) (service.Connection, error) {
		return svc.DecideConnection(r.Context(), role, r.PathValue("code"), in)
	}))
	m.HandleFunc("GET /v1/machines", get(func(r *http.Request) (service.MachineList, error) {
		return svc.Machines(r.Context(), role)
	}))
	m.HandleFunc("POST /v1/machines/invite", call(func(r *http.Request, in service.InviteRequest) (service.MachineInvitation, error) {
		return svc.InviteMachine(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/machines", call(func(r *http.Request, in service.AddMachineRequest) (service.PairedMachine, error) {
		return svc.AddMachine(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/machines/name", call(func(r *http.Request, in service.MachineNameRequest) (service.MachineName, error) {
		return svc.SetMachineName(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/machines/release", call(func(r *http.Request, _ struct{}) (service.MachineIdentity, error) {
		return svc.ReleaseRestore(r.Context(), role)
	}))
	m.HandleFunc("POST /v1/machines/{ref}/revoke", call(func(r *http.Request, _ struct{}) (service.MachineGrant, error) {
		return svc.RevokeMachine(r.Context(), role, r.PathValue("ref"))
	}))
	m.HandleFunc("POST /v1/machines/{ref}/remove", call(func(r *http.Request, _ struct{}) (service.PairedMachine, error) {
		return svc.RemoveMachine(r.Context(), role, r.PathValue("ref"))
	}))
	m.HandleFunc("POST /v1/machines/{ref}/address", call(func(r *http.Request, in service.MachineAddressRequest) (service.MachineAddresses, error) {
		return svc.MachineAddress(r.Context(), role, r.PathValue("ref"), in)
	}))
	m.HandleFunc("POST /v1/machines/owner-conflict", call(func(r *http.Request, in service.OwnerConflictRequest) (service.MachineList, error) {
		return svc.ResolveOwnerConflict(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/tables", get(func(r *http.Request) (table.List, error) {
		return svc.Tables(r.Context(), role)
	}))
	m.HandleFunc("POST /v1/tables", call(func(r *http.Request, in table.CreateRequest) (table.View, error) {
		return svc.CreateTable(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/tables/preview", call(func(r *http.Request, in service.TableCodeRequest) (table.View, error) {
		return svc.PreviewTable(r.Context(), role, in)
	}))
	m.HandleFunc("POST /v1/tables/join", call(func(r *http.Request, in table.JoinRequest) (table.View, error) {
		return svc.JoinTable(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/tables/{ref}", get(func(r *http.Request) (table.View, error) {
		return svc.ShowTable(r.Context(), role, r.PathValue("ref"))
	}))
	m.HandleFunc("POST /v1/tables/{ref}/invite", call(func(r *http.Request, in service.TableInviteRequest) (table.Invitation, error) {
		return svc.InviteTable(r.Context(), role, r.PathValue("ref"), in)
	}))
	m.HandleFunc("POST /v1/tables/{ref}/kick", call(func(r *http.Request, in service.TableKickRequest) (table.View, error) {
		return svc.KickTable(r.Context(), role, r.PathValue("ref"), in)
	}))
	m.HandleFunc("POST /v1/tables/{ref}/close", call(func(r *http.Request, _ struct{}) (table.View, error) {
		return svc.CloseTable(r.Context(), role, r.PathValue("ref"))
	}))
	m.HandleFunc("POST /v1/tables/{ref}/seats", call(func(r *http.Request, in service.TableSeatRequest) (table.View, error) {
		return svc.SeatTable(r.Context(), role, r.PathValue("ref"), in)
	}))
	m.HandleFunc("POST /v1/tables/{ref}/unseat", call(func(r *http.Request, in service.TableSeatRequest) (table.View, error) {
		return svc.UnseatTable(r.Context(), role, r.PathValue("ref"), in)
	}))
	m.HandleFunc("POST /v1/tables/{ref}/leave", call(func(r *http.Request, _ struct{}) (table.LeaveResult, error) {
		return svc.LeaveTable(r.Context(), role, r.PathValue("ref"))
	}))
	m.HandleFunc("POST /v1/devices", call(func(r *http.Request, in service.EnrollRequest) (service.Enrollment, error) {
		return svc.EnrollDevice(r.Context(), role, in)
	}))
	m.HandleFunc("GET /v1/devices", get(func(r *http.Request) (service.DeviceList, error) {
		return svc.Devices(r.Context(), role)
	}))
	m.HandleFunc("GET /v1/devices/connections", get(func(r *http.Request) (service.DeviceConnectionList, error) {
		return svc.PhoneConnections(r.Context(), role, r.URL.Query().Get("device"))
	}))
	m.HandleFunc("POST /v1/devices/{id}/revoke", call(func(r *http.Request, _ struct{}) (service.Device, error) {
		return svc.RevokeDevice(r.Context(), role, r.PathValue("id"))
	}))
	m.HandleFunc("GET /v1/relay-keys", get(func(r *http.Request) ([]service.RelayKeyRequest, error) {
		return svc.RelayKeyRequests(r.Context(), role)
	}))
	m.HandleFunc("POST /v1/relay-keys/{id}/confirm", call(func(r *http.Request, in struct {
		Key string `json:"key"`
	}) (service.RelayKeyRequest, error) {
		return svc.ConfirmRelayKey(r.Context(), role, service.ConfirmRelayKeyRequest{ID: r.PathValue("id"), Key: in.Key})
	}))
	m.HandleFunc("GET /v1/feedback", get(func(r *http.Request) (service.FeedbackList, error) {
		return svc.ToolFeedback(r.Context(), role, q(r, "since"))
	}))
	m.HandleFunc("GET /v1/events", get(func(r *http.Request) ([]service.Event, error) {
		after, err := cursor(r)
		if err != nil {
			return nil, err
		}
		return svc.Events(r.Context(), role, q(r, "task"), after)
	}))
	if role == service.Owner {
		return ownerWire{checkedEntry{svc: svc, mux: m}}
	}
	return checkedEntry{svc: svc, mux: m}
}

// ownerWire is the owner socket's version check. The agent socket has no such
// check: its clients (the Mod, MCP relays, hooks) outlive a deploy and keep
// their own contracts.
type ownerWire struct{ next http.Handler }

func (o ownerWire) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(wire.Header, wire.Text)
	if v := r.Header.Get(wire.Header); v != wire.Text {
		message := "This cuejack is older than the daemon (wire version " + cmp.Or(v, "none") + ", the daemon " + wire.Text +
			"): use the cuejack that is installed now, and restart the menu bar."
		if !wire.Older(v) {
			message = "The daemon is older than this cuejack (wire version " + wire.Text + ", this cuejack " + v +
				"): restart the daemon with cuejack service restart."
		}
		writeJSON(w, http.StatusUpgradeRequired, &service.Error{Code: service.Unavailable, Message: message})
		return
	}
	o.next.ServeHTTP(w, r)
}

// seqQuery is an ask's number: 0 when absent.
func seqQuery(r *http.Request) (int64, error) {
	v := r.URL.Query().Get("seq")
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > 1<<53 {
		return 0, invalid("seq must be a number from 0 to 2^53.")
	}
	return n, nil
}

// ownerLimits is the service as the reader of the limit cards: the
// owner's readings across machines (limitsview.Reader).
type ownerLimits struct{ svc *service.Service }

func (o ownerLimits) LimitReadings(ctx context.Context) ([]service.ReadingsPart, error) {
	return o.svc.LimitReadings(ctx, service.Owner)
}

func (o ownerLimits) UsageStaleAfter(provider string) time.Duration {
	return o.svc.UsageStaleAfter(provider)
}

func (o ownerLimits) ProviderName(provider string) string { return o.svc.ProviderName(provider) }

func (o ownerLimits) UsageLongestWindow(provider string) int {
	return o.svc.UsageLongestWindow(provider)
}

// ownerUsage is the service as the reader of the shaped usage view: the
// owner's usage read (usageview.Reader).
type ownerUsage struct{ svc *service.Service }

func (o ownerUsage) UsageZone(zone string) (string, *time.Location, error) {
	return o.svc.UsageZone(zone)
}

func (o ownerUsage) HarnessName(key string) string { return o.svc.HarnessName(key) }

func (o ownerUsage) Usage(ctx context.Context, q service.UsageQuery) (service.UsageAnswer, error) {
	return o.svc.Usage(ctx, service.Owner, q)
}
