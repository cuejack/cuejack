package rc

import (
	"context"
	"errors"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/service"
)

// Owner is all the native channel may call. It fixes the owner role as
// mcp.AgentService fixes the agent role; no other owner operation is
// reachable through it. deviceID names the device that writes.
type Owner interface {
	// Status is the machine's snapshot, a long poll with Since and Wait.
	Status(ctx context.Context, in service.StatusRequest) (service.Status, error)
	// Pair spends a one-time pairing code with the device's key and name;
	// service.ErrDeviceUnknown when it names no live enrollment.
	Pair(ctx context.Context, in service.PairRequest) (service.Device, error)
	// Task reads a task with its last activity lines.
	Task(ctx context.Context, id string) (service.TaskDetail, error)
	// TaskNow is a task's Now lines for its page.
	TaskNow(ctx context.Context, id string) ([]service.StatusLine, error)
	// Approval reads an approval with the executor's request.
	Approval(ctx context.Context, id string) (service.Approval, error)
	// Question reads a question with its form.
	Question(ctx context.Context, id string) (service.Question, error)
	// Decide picks a one-time option of an approval.
	Decide(ctx context.Context, deviceID, id, option string) (service.Approval, error)
	// Answer answers a form question with inputs or content, or declines it.
	Answer(ctx context.Context, deviceID, id string, in service.AnswerRequest) (service.Question, error)
	// Cancel cancels a task still at attemptID and generation.
	Cancel(ctx context.Context, deviceID, id, attemptID string, generation int64) (service.Task, error)
	Accept(ctx context.Context, id, attemptID string, generation int64) (service.Task, error)
	// Input sends text to the session with handle to as the user's input;
	// a repeat of key returns the original with its state now.
	Input(ctx context.Context, deviceID string, in service.InputRequest) (service.InputView, error)
	// FilesHave says how much the Mac holds of the files of an input that the
	// device sends; FilesPush takes one part of one.
	FilesHave(ctx context.Context, deviceID string, in federation.FilesHave) (federation.FilesHeld, error)
	FilesPush(ctx context.Context, deviceID string, f federation.FileRef, offset int64, part []byte) (federation.FileHeld, error)
	// Stop stops turn turnID of the session with handle to; a repeat of
	// key returns the original with its state now.
	Stop(ctx context.Context, deviceID, to, turnID, key string) (service.StopView, error)
	// AnswerPrompt answers an open prompt of a session the user started:
	// answered, or settled when another answer came first.
	AnswerPrompt(ctx context.Context, deviceID string, in service.PromptAnswerRequest) (service.PromptResult, error)
	// Conversation reads an agent's conversation: the tail, an older page or
	// a live read.
	Conversation(ctx context.Context, in service.ConversationRequest) (service.Conversation, error)
	// Inputs reads the custody state of a session's owner inputs: its
	// open inputs and what the ledger holds for request keys.
	// A lookup: it never records or gives an input.
	Inputs(ctx context.Context, in service.InputsRequest) (service.InputsView, error)
	// ConversationItem reads an opened tool item's input and output.
	ConversationItem(ctx context.Context, handle, id string) (service.ConversationDetail, error)
	// ConversationImage reads an item's image, scaled to fit.
	ConversationImage(ctx context.Context, in service.ConversationImageRequest) (service.ConversationImageData, error)
	Settings(ctx context.Context) (service.SettingsView, error)
	UpdateSettings(ctx context.Context, in service.SettingsPatch) (service.Settings, error)
	// RegisterRelayKey records the relay key that device deviceID asks
	// for, for the owner to confirm on the Mac.
	RegisterRelayKey(ctx context.Context, deviceID, key string) (service.RelayKeyRegistration, error)
	// RelayPeer is what a channel's device key may do;
	// service.ErrDeviceUnknown when it may do nothing.
	RelayPeer(ctx context.Context, key string) (service.RelayPeer, error)
	// PhoneRelay is where a device reaches this machine at the relay; nil
	// when the daemon hosts no room.
	PhoneRelay(ctx context.Context) (*service.PhoneRelay, error)
	// RegisterPush records the push token of device deviceID;
	// UnregisterPush deletes it; PushState reads the device's push state.
	RegisterPush(ctx context.Context, deviceID string, in service.PushRegistration) (service.PushState, error)
	UnregisterPush(ctx context.Context, deviceID string, in service.PushUnregistration) (service.PushState, error)
	PushState(ctx context.Context, deviceID string) (service.PushState, error)
	// KeepPhoneConnections records the connection records device deviceID
	// sends.
	KeepPhoneConnections(ctx context.Context, deviceID string, in service.PhoneConnections) error
	// RegisterActivity records the update token of the device's Live
	// Activity; EndActivity removes it.
	RegisterActivity(ctx context.Context, deviceID string, in service.PushActivityRegistration) (service.PushState, error)
	EndActivity(ctx context.Context, deviceID string, in service.PushActivityEnd) (service.PushState, error)
	// Tables are the owner's table operations.
	Tables
	// Connections are the owner's connected agent operations.
	Connections
	// Usage is the owner's usage read for the usage view.
	Usage
	// Limits is the owner's readings for the limit cards.
	Limits
}

// Reasons recorded with a device's writes: fixed, so a repeat of a write
// whose reply was lost is the same write.
const (
	decideReason = "Decided on a paired device."
	answerReason = "Answered on a paired device."
	cancelReason = "Canceled on a paired device."
)

// OwnerService is the daemon's service behind Owner with the owner role
// fixed. Errors are a service error as it is, ErrDeviceUnknown as it is,
// a cancelled call as unavailable, and any other as internal without its
// text.
func OwnerService(s *service.Service) Owner { return ownerService{s} }

type ownerService struct{ s *service.Service }

func (o ownerService) Status(ctx context.Context, in service.StatusRequest) (service.Status, error) {
	return asOwner(o.s.Status(ctx, service.Owner, in))
}

func (o ownerService) Pair(ctx context.Context, in service.PairRequest) (service.Device, error) {
	return asOwner(o.s.PairDevice(ctx, service.Owner, in))
}

func (o ownerService) Task(ctx context.Context, id string) (service.TaskDetail, error) {
	return asOwner(o.s.Task(ctx, service.Owner, id, service.TaskQuery{}))
}

func (o ownerService) TaskNow(ctx context.Context, id string) ([]service.StatusLine, error) {
	return asOwner(o.s.TaskNow(ctx, service.Owner, id))
}

func (o ownerService) Approval(ctx context.Context, id string) (service.Approval, error) {
	return asOwner(o.s.Approval(ctx, service.Owner, "", id))
}

func (o ownerService) Question(ctx context.Context, id string) (service.Question, error) {
	return asOwner(o.s.Question(ctx, service.Owner, "", id))
}

func (o ownerService) Decide(ctx context.Context, deviceID, id, option string) (service.Approval, error) {
	return asOwner(o.s.Decide(ctx, service.Owner, id, service.DecideRequest{Option: option, Reason: decideReason, DeviceID: deviceID}))
}

func (o ownerService) Answer(ctx context.Context, deviceID, id string, in service.AnswerRequest) (service.Question, error) {
	in.Reason, in.DeviceID = answerReason, deviceID
	return asOwner(o.s.Answer(ctx, service.Owner, id, in))
}

func (o ownerService) Cancel(ctx context.Context, deviceID, id, attemptID string, generation int64) (service.Task, error) {
	return asOwner(o.s.Cancel(ctx, service.Owner, id, service.CancelRequest{Reason: cancelReason, AttemptID: attemptID, Generation: &generation,
		DeviceID: deviceID}))
}

func (o ownerService) Accept(ctx context.Context, id, attemptID string, generation int64) (service.Task, error) {
	return asOwner(o.s.AcceptAt(ctx, service.Owner, id, attemptID, generation))
}

func (o ownerService) Input(ctx context.Context, deviceID string, in service.InputRequest) (service.InputView, error) {
	return asOwner(o.s.SendInput(ctx, service.Owner, deviceID, in))
}

func (o ownerService) FilesHave(ctx context.Context, deviceID string, in federation.FilesHave) (federation.FilesHeld, error) {
	return asOwner(o.s.DeviceFilesHave(ctx, service.Owner, deviceID, in))
}

func (o ownerService) FilesPush(ctx context.Context, deviceID string, f federation.FileRef, offset int64, part []byte) (federation.FileHeld, error) {
	return asOwner(o.s.DeviceFilesPush(ctx, service.Owner, deviceID, f, offset, part))
}

func (o ownerService) Stop(ctx context.Context, deviceID, to, turnID, key string) (service.StopView, error) {
	return asOwner(o.s.SendStop(ctx, service.Owner, deviceID, service.StopRequest{To: to, TurnID: turnID, Key: key}))
}

func (o ownerService) AnswerPrompt(ctx context.Context, deviceID string, in service.PromptAnswerRequest) (service.PromptResult, error) {
	in.DeviceID = deviceID
	return asOwner(o.s.AnswerPrompt(ctx, service.Owner, in))
}

func (o ownerService) Conversation(ctx context.Context, in service.ConversationRequest) (service.Conversation, error) {
	return asOwner(o.s.Conversation(ctx, service.Owner, in))
}

func (o ownerService) Inputs(ctx context.Context, in service.InputsRequest) (service.InputsView, error) {
	return asOwner(o.s.Inputs(ctx, service.Owner, in))
}

func (o ownerService) ConversationItem(ctx context.Context, handle, id string) (service.ConversationDetail, error) {
	return asOwner(o.s.ConversationItem(ctx, service.Owner, handle, id))
}

func (o ownerService) ConversationImage(ctx context.Context, in service.ConversationImageRequest) (service.ConversationImageData, error) {
	return asOwner(o.s.ConversationImage(ctx, service.Owner, in))
}

func (o ownerService) RegisterRelayKey(ctx context.Context, deviceID, key string) (service.RelayKeyRegistration, error) {
	return asOwner(o.s.RegisterRelayKey(ctx, service.Owner, deviceID, key))
}

func (o ownerService) PhoneRelay(ctx context.Context) (*service.PhoneRelay, error) {
	return asOwner(o.s.PhoneRelay(ctx))
}

func (o ownerService) RelayPeer(ctx context.Context, key string) (service.RelayPeer, error) {
	return asOwner(o.s.RelayPeer(ctx, service.Owner, key))
}

func asOwner[T any](out T, err error) (T, error) {
	var e *service.Error
	switch {
	case err == nil, errors.As(err, &e), errors.Is(err, service.ErrDeviceUnknown):
		return out, err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return out, service.ErrCancelled
	}
	return out, &service.Error{Code: service.Internal, Message: "internal service error"}
}

func (o ownerService) Settings(ctx context.Context) (service.SettingsView, error) {
	return asOwner(o.s.OwnerSettings(ctx, service.Owner))
}
func (o ownerService) UpdateSettings(ctx context.Context, in service.SettingsPatch) (service.Settings, error) {
	return asOwner(o.s.UpdateSettings(ctx, service.Owner, in))
}

func (o ownerService) RegisterPush(ctx context.Context, deviceID string, in service.PushRegistration) (service.PushState, error) {
	return asOwner(o.s.RegisterPush(ctx, service.Owner, deviceID, in))
}

func (o ownerService) RegisterActivity(ctx context.Context, deviceID string, in service.PushActivityRegistration) (service.PushState, error) {
	return asOwner(o.s.RegisterActivity(ctx, service.Owner, deviceID, in))
}

func (o ownerService) EndActivity(ctx context.Context, deviceID string, in service.PushActivityEnd) (service.PushState, error) {
	return asOwner(o.s.EndActivity(ctx, service.Owner, deviceID, in))
}

func (o ownerService) UnregisterPush(ctx context.Context, deviceID string, in service.PushUnregistration) (service.PushState, error) {
	return asOwner(o.s.UnregisterPush(ctx, service.Owner, deviceID, in))
}

func (o ownerService) PushState(ctx context.Context, deviceID string) (service.PushState, error) {
	return asOwner(o.s.PushState(ctx, service.Owner, deviceID))
}

func (o ownerService) KeepPhoneConnections(ctx context.Context, deviceID string, in service.PhoneConnections) error {
	_, err := asOwner(struct{}{}, o.s.KeepPhoneConnections(ctx, service.Owner, deviceID, in))
	return err
}
