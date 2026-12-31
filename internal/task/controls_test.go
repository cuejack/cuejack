package task

import (
	"context"
	"strings"
	"testing"
)

func TestReceiptOfAnotherEpoch(t *testing.T) {
	t.Parallel()
	s, err := Open(freshPath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	id, err := s.Identity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := "2026-10-14T00:00:00Z"
	digest := strings.Repeat("d", 64)
	for _, q := range []string{
		`INSERT INTO grants(id,name,token_hash,created_at,kind,machine_id,pairing_id,scopes) VALUES('grant_m1','mini','` + strings.Repeat("f", 64) + `','` + at +
			`','machine','mch_` + strings.Repeat("a", 32) + `','pai_old','{"projects":["/w"],"view":true}')`,
		`INSERT INTO contexts(id,originator,profile,cwd,created_at) VALUES('ctx_1','link:grant_m1','fake','/w','` + at + `')`,
		`INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,state,created_at,updated_at)
VALUES('tsk_1','ctx_1','link:grant_m1','fwd_1','d','fake','/w','one','working','` + at + `','` + at + `')`,
		`INSERT INTO receipts(grant_id,request_key,kind,digest,outcome,task_id,epoch,created_at) VALUES('grant_m1','fwd_1','delegate','` + digest +
			`','committed','tsk_1','hep_` + strings.Repeat("0", 32) + `','` + at + `')`,
	} {
		if _, err := s.write(q); err != nil {
			t.Fatal(q, err)
		}
	}
	if _, _, err := s.CheckReceipt(ctx, ReceiptIn{Grant: "grant_m1", Key: "fwd_1", Digest: digest, Epoch: id.Epoch}); err != ErrEpoch {
		t.Fatalf("receipt of another epoch: %v", err)
	}
}
