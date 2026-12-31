package task

import (
	"path/filepath"
	"testing"
)

// A ledger at step 127 with messages that carried settings, and a request
// that carried only settings: the table goes, the messages stay whole, and
// a repeat of a message still finds it.
func TestMessageSettingsStep(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db := atFloor(t, path)
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for at := floor; at < 127; at++ {
		if _, err := migrateTo(t.Context(), conn, at+1); err != nil {
			t.Fatal(err)
		}
	}
	conn.Close()
	at := now()
	_, err = db.Exec(`INSERT INTO contexts(id,originator,profile,cwd,created_at) VALUES('ctx_1','orig','fake','/work',?1);
INSERT INTO tasks(id,context_id,originator,request_key,request_digest,profile,cwd,brief,title,state,start,options,created_at,updated_at) VALUES('task_1','ctx_1','orig','k','d','fake','/work','b','b','working','now','{}',?1,?1);
INSERT INTO messages(id,task_id,originator,request_key,text,when_busy,state,created_at) VALUES('msg_1','task_1','orig','m1','go','steer','queued',?1),('msg_2','task_1','orig','m2','stop','followUp','queued',?1);
INSERT INTO message_settings(originator,request_key,task_id,message_id,settings,created_at) VALUES('orig','m1','task_1','msg_1','{"model":"small"}',?1),('orig','s1','task_1',NULL,'{"effort":"high"}',?1)`, at)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var tables int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name LIKE 'message_settings%'`).Scan(&tables); err != nil || tables != 0 {
		t.Fatal(tables, err)
	}
	ms, err := s.Messages(t.Context(), "task_1")
	if err != nil || len(ms) != 2 || ms[0].ID != "msg_1" || ms[0].Text != "go" || ms[0].State != "queued" || ms[1].Text != "stop" || ms[1].WhenBusy != FollowUp {
		t.Fatalf("messages = %+v %v", ms, err)
	}
	if m, _, err := s.Message(t.Context(), MessageIn{Originator: "orig", TaskID: "task_1", Key: "m1", Text: "go"}); err != nil || m.ID != "msg_1" {
		t.Fatalf("repeat = %+v %v", m, err)
	}
}
