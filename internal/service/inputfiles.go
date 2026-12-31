package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Files of an owner input (docs/modules/inputs-files.md): a paired device sends
// their bytes in parts over its channel, as a paired Mac does, then the input
// names them.

// What the Mac keeps for one device: its unfinished parts, and apart from them
// the whole files that no input names yet. Past a bound the oldest go, which
// costs the device those bytes again.
const (
	maxDeviceBytes = task.MaxDeviceFiles
	maxDeviceFiles = 2 * files.MaxFiles
)

// deviceKey is the prefix of a device's held objects: never a token
// (UploadPrefix) or another machine's object (receivedKey).
func deviceKey(deviceID string) string { return "device_" + deviceID + "_" }

// DeviceFilesHave says how much this Mac holds of each file of an input that
// device deviceID sends. A whole one is held for the input that names it.
func (s *Service) DeviceFilesHave(ctx context.Context, role Role, deviceID string, in federation.FilesHave) (federation.FilesHeld, error) {
	if err := require(role, Owner, "sending files"); err != nil {
		return federation.FilesHeld{}, err
	}
	out, err := s.filesHave(ctx, deviceID, in, func(f federation.FileRef, h *files.Hold) { s.keepForDevice(deviceID, f, h) })
	return out, deviceFilesErr(err)
}

// DeviceFilesPush takes one part of a file from device deviceID, at the length
// the Mac holds of it; the last one makes the file whole.
func (s *Service) DeviceFilesPush(ctx context.Context, role Role, deviceID string, f federation.FileRef, offset int64, part []byte) (federation.FileHeld, error) {
	if err := require(role, Owner, "sending files"); err != nil {
		return federation.FileHeld{}, err
	}
	if offset == 0 {
		fs, err := s.filesFolder()
		if err != nil {
			return federation.FileHeld{}, err
		}
		if err := fs.TrimParts(ctx, deviceID, f.SHA256, f.Size, maxDeviceFiles, maxDeviceBytes); err != nil {
			return federation.FileHeld{}, deviceFilesErr(err)
		}
	}
	out, err := s.filesPush(ctx, deviceID, f, offset, part, func(h *files.Hold) { s.keepForDevice(deviceID, f, h) })
	return out, deviceFilesErr(err)
}

func (s *Service) keepForDevice(deviceID string, f federation.FileRef, h *files.Hold) {
	s.held.keep(deviceKey(deviceID)+f.SHA256, task.File{Size: f.Size}, h)
	s.held.trim(deviceKey(deviceID), maxDeviceFiles, maxDeviceBytes)
}

// dropDeviceFiles ends the uploads of a device that ended: revoked, or its phone
// paired again. That is recorded already, so a busy file lock must not cost the call
// its answer: the wait is short, and the sweep takes what stays.
func (s *Service) dropDeviceFiles(ctx context.Context, deviceID string) {
	s.held.trim(deviceKey(deviceID), 0, 0)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if fs := s.store.Files(); fs != nil {
		if err := fs.TrimParts(ctx, deviceID, "", 0, 0, 0); err != nil {
			s.logf("files: the parts of a device that ended stay until the sweep: %v", err)
		}
	}
}

// deviceFilesErr is a files folder refusal in the owner's words: the phone shows
// it after "Not sent:", and the same upload can go on later.
func deviceFilesErr(err error) error {
	if errors.Is(err, files.ErrQuota) {
		return fail(Unavailable, "the Mac has no space for files")
	}
	return filesErr(err)
}

// inputFiles reports whether an owner input to agent a may carry files: its
// harness's plugin declares it, and this Mac keeps files.
func (s *Service) inputFiles(a task.Agent) bool {
	p, ok := s.plugins.Get(a.Harness)
	if !ok || s.store.Files() == nil {
		return false
	}
	_, ok = p.(harness.FileInputter)
	return ok
}

// namedFiles are a request's files as its identity has them.
func namedFiles(refs []federation.FileRef) []task.File {
	out := make([]task.File, len(refs))
	for i, f := range refs {
		out[i] = task.File{Name: f.Name, SHA256: f.SHA256, Size: f.Size}
	}
	return out
}

// inputFileLost is why an input is refused as a whole: its session gets all of a
// message or nothing.
const inputFileLost = "Not sent: a file of this message is gone from the computer. Send it again."

var (
	errInputFileLost = errors.New(inputFileLost)
	// errInputUnread leaves the input as it is: the next try reads again.
	errInputUnread = fail(Unavailable, "The Mac could not read a file of this message now. Nothing was sent. Try again.")
)

// userInput is an owner input as its session gets it, made just before a
// hand-over: it checks each file's bytes first (task.HandOver). errInputFileLost
// when one is gone, errInputUnread when one could not be read.
func (s *Service) userInput(ctx context.Context, in task.OwnerInput, recorded bool) (harness.UserInput, error) {
	by, err := s.store.Uses(ctx, task.OwnerInputUse, in.ID)
	if err != nil {
		return harness.UserInput{}, err
	}
	uses, err := s.store.HandOver(ctx, by[in.ID])
	if err != nil {
		s.logf("files: the end of a missing file of input %s was not recorded: %v", in.ID, err)
	}
	unread := false
	for i := range uses {
		if !uses[i].Live() {
			return harness.UserInput{}, errInputFileLost
		}
		unread = unread || uses[i].Unread
		uses[i].EndsAt = time.Now().Add(task.FileTTL)
	}
	if unread {
		return harness.UserInput{}, errInputUnread
	}
	first, err := s.store.FirstDeviceInput(ctx, in)
	if err != nil {
		return harness.UserInput{}, err
	}
	return harness.UserInput{Text: InputText(in, uses, recorded, first), Images: nativeImages(uses)}, nil
}

// nativeImages are the paths of the pictures among uses that a harness also
// takes as images, within the caps of a prompt's image blocks.
func nativeImages(uses []task.FileUse) []string {
	var out []string
	var total int64
	for _, u := range uses {
		if u.Live() && files.NativeImage(u.Media) && u.Size <= files.MaxImageBytes && total+u.Size <= files.MaxImagesBytes {
			total += u.Size
			out = append(out, u.Path)
		}
	}
	return out
}

// sentFiles are an owner input's files as the owner sees them, in its view and in
// its conversation item: its pictures as a conversation's images, the others by
// name and size.
type sentFiles struct {
	Images []ConversationImage `json:"images,omitempty"`
	Files  []File              `json:"files,omitempty"`
}

// inputImageRef starts the ref of a picture that an owner input carries: the
// core reads it from the files folder, never a plugin.
const inputImageRef = "input-file:"

// sentFiles reads the files of the inputs ids into out, by input; one without
// files has no entry.
func (s *Service) sentFiles(ctx context.Context, out map[string]sentFiles, ids ...string) error {
	by, err := s.store.Uses(ctx, task.OwnerInputUse, ids...)
	for id, uses := range by {
		var f sentFiles
		for _, u := range uses {
			if !files.NativeImage(u.Media) {
				f.Files = append(f.Files, wireFiles([]task.FileUse{u}, false)...)
				continue
			}
			im := ConversationImage{Ref: inputImageRef + u.ID, Mime: u.Media}
			if head, err := files.Head(u.Path, harness.ImageHead); u.Live() && err == nil {
				im.Width, im.Height = harness.ImageSize(head)
			}
			f.Images = append(f.Images, im)
		}
		out[id] = f
	}
	return err
}

// fullView is an input's view with its files.
func (s *Service) fullView(ctx context.Context, rec task.OwnerInput) (InputView, error) {
	rec, err := s.inputNow(ctx, rec)
	if err != nil {
		return InputView{}, translate(err, inputMessages)
	}
	v, by := inputView(rec), map[string]sentFiles{}
	err = s.sentFiles(ctx, by, rec.ID)
	v.sentFiles = by[rec.ID]
	return v, translate(err, inputMessages)
}

// inputImage reads a picture that an owner input to session a carries.
func (s *Service) inputImage(ctx context.Context, a task.Agent, ref string) (harness.ImageData, bool, error) {
	fs := s.store.Files()
	if fs == nil {
		return harness.ImageData{}, false, nil
	}
	u, err := s.store.InputFile(ctx, a.Originator, a.Handle, strings.TrimPrefix(ref, inputImageRef))
	if errors.Is(err, task.ErrNotFound) || (err == nil && !files.NativeImage(u.Media)) {
		return harness.ImageData{}, false, nil
	} else if err != nil {
		return harness.ImageData{}, false, translate(err, conversationMessages)
	}
	b, err := files.ReadWhole(u.Path, u.SHA256, files.MaxFileBytes)
	return harness.ImageData{Mime: u.Media, Data: b}, err == nil, nil
}

// trim releases the oldest files held under a prefix until they are at most
// count and limit bytes.
func (h *heldFiles) trim(prefix string, count int, limit int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var keys []string
	var total int64
	for k, v := range h.by {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
			total += v.file.Size
		}
	}
	slices.SortFunc(keys, func(a, b string) int { return h.by[a].at.Compare(h.by[b].at) })
	for i, k := range keys {
		if total <= limit && len(keys)-i <= count {
			return
		}
		total -= h.by[k].file.Size
		h.by[k].hold.Release()
		delete(h.by, k)
	}
}
