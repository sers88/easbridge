package store

import (
	"bytes"
	"testing"
)

func TestRethreadRewritesChangedFoldersOnceAndRecordsTheMark(t *testing.T) {
	db, acct := openTemp(t)
	folders := applyStandard(t, acct)
	inbox, sent := folders["2"], folders["4"]
	if _, err := acct.Update(nil, func(tx *Tx) error {
		if _, err := tx.AddMessage(inbox.ID, NewMessage{ServerID: "2:1", MIME: rawMsg("a@x", "mark me", "X-Mark: yes\r\n")}); err != nil {
			return err
		}
		_, err := tx.AddMessage(sent.ID, NewMessage{ServerID: "4:1", MIME: rawMsg("b@x", "leave me", "")})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before := map[int64]uint32{}
	for _, id := range []int64{inbox.ID, sent.ID} {
		f, _ := acct.FolderByID(id)
		before[id] = f.UIDValidity
	}
	fn := func(b []byte) ([]byte, bool) {
		if !bytes.Contains(b, []byte("X-Mark: yes")) {
			return b, false
		}
		return bytes.Replace(b, []byte("X-Mark: yes"), []byte("X-Mark: done"), 1), true
	}
	if m, _ := db.RethreadMark(); m != "" {
		t.Fatalf("mark before any rebuild: %q", m)
	}
	res, err := db.Rethread("one", fn)
	if err != nil || res.Messages != 1 || res.Folders != 1 {
		t.Fatalf("rebuild: %+v %v", res, err)
	}
	if m, _ := db.RethreadMark(); m != "one" {
		t.Fatalf("mark: %q", m)
	}
	fi, _ := acct.FolderByID(inbox.ID)
	fs, _ := acct.FolderByID(sent.ID)
	if fi.UIDValidity == before[inbox.ID] || fs.UIDValidity != before[sent.ID] {
		t.Fatalf("UIDVALIDITY: inbox %d->%d, sent %d->%d", before[inbox.ID], fi.UIDValidity, before[sent.ID], fs.UIDValidity)
	}
	again, err := db.Rethread("two", fn)
	if err != nil || again.Messages != 0 || again.Folders != 0 {
		t.Fatalf("second rebuild: %+v %v", again, err)
	}
}
