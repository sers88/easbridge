//go:build devfake

package engine_test

import (
	"strings"
	"testing"

	"easbridge/internal/engine"
	"easbridge/internal/fakeupstream"
	"easbridge/internal/store"
)

// A 22-byte Thread-Index header block plus one child block, base64.
const testThreadIndex = "AdkTAbCdEfGhIjKlMnOpQrStUvWxYZ=="

func TestThreadIndexPutsTheConversationRootFirstInReferences(t *testing.T) {
	for _, on := range []bool{true, false} {
		e := newEnv(t, func(c *engine.Config, _ *fakeupstream.Server) { c.ThreadIndex = on })
		a := e.login()
		f := e.mirrored(a, "Inbox", "INBOX")
		rec, _ := e.watch(a, f)
		inbox := e.srv.FolderID(testUser, "Inbox")
		e.srv.AddMessage(testUser, inbox, mailBytes("re1@x", "RE: plan", e.clock.Now(),
			"Thread-Topic: plan\r\nThread-Index: "+testThreadIndex+"\r\n"), fakeupstream.AddOptions{})
		eventually(t, "the reply arrives", func() bool { return rec.count(store.EvAdd) == 1 })
		mime, err := a.Store().MIME(f.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		has := strings.Contains(string(mime), "References: <conv-")
		if has != on {
			t.Fatalf("thread index %v: References with the root = %v\n%s", on, has, mime)
		}
	}
}
