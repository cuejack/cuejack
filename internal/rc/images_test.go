package rc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/service"
)

// imageOwner answers conversation.image with an image of the most bytes
// the call allows, and records what it was asked.
type imageOwner struct {
	rc.Owner
	got []service.ConversationImageRequest
}

func (o *imageOwner) ConversationImage(_ context.Context, in service.ConversationImageRequest) (service.ConversationImageData, error) {
	o.got = append(o.got, in)
	if in.Ref == "gone" {
		return service.ConversationImageData{}, &service.Error{Code: service.NotFound, Message: "This image is not on the Mac now."}
	}
	return service.ConversationImageData{Ref: in.Ref, Mime: "image/jpeg", Width: in.Longest, Height: in.Longest, Data: make([]byte, in.MaxBytes)}, nil
}

func TestChannelReadsAnImage(t *testing.T) {
	t.Parallel()
	o := &imageOwner{}
	r := newRigWith(t, rigOptions{owner: func(base rc.Owner) rc.Owner { o.Owner = base; return o }})
	p, _ := r.device("phone")
	for _, size := range []string{"thumb", "large", "full"} {
		body := p.expect(size, "conversation.image", `{"handle":"claude-1","ref":"i0.1","size":"`+size+`"}`, 200)
		var d service.ConversationImageData
		if err := json.Unmarshal([]byte(body), &d); err != nil || d.Ref != "i0.1" || len(d.Data) == 0 {
			t.Fatalf("%s = %v %+v", size, err, d.Ref)
		}
	}
	if len(o.got) != 3 || o.got[0].Longest != 512 || o.got[1].Longest != 1024 || o.got[2].Longest != 2048 || o.got[2].Handle != "claude-1" {
		t.Fatalf("asked %+v", o.got)
	}
	p.expect("gone", "conversation.image", `{"handle":"claude-1","ref":"gone","size":"thumb"}`, 404)
	for _, bad := range []string{`{"handle":"h","ref":"r"}`, `{"handle":"h","ref":"r","size":"huge"}`, `{"handle":"h","ref":"r","size":"thumb","path":"/x"}`} {
		p.expect("bad "+bad, "conversation.image", bad, 400)
	}
	if len(o.got) != 4 {
		t.Fatalf("a bad call reached the owner: %d", len(o.got))
	}
}
