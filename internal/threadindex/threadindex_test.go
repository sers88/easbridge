package threadindex

import (
	"encoding/base64"
	"strings"
	"testing"
)

// index is a Thread-Index: a 22-byte conversation part and one 5-byte block per reply.
func index(conv byte, replies int) string {
	raw := make([]byte, 22+5*replies)
	for i := range raw[:22] {
		raw[i] = conv + byte(i)
	}
	for i := 22; i < len(raw); i++ {
		raw[i] = byte(i * 7)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func msg(headers ...string) []byte {
	return []byte(strings.Join(headers, "\r\n") + "\r\n\r\nbody line\r\n")
}

func refsOf(t *testing.T, m []byte) string {
	t.Helper()
	s := string(m)
	i := strings.Index(s, "\r\nReferences: ")
	if i < 0 {
		return ""
	}
	v := s[i+len("\r\nReferences: "):]
	end := 0
	for {
		nl := strings.Index(v[end:], "\r\n")
		end += nl
		if end+2 >= len(v) || (v[end+2] != ' ' && v[end+2] != '\t') {
			break
		}
		end += 2
	}
	return strings.Join(strings.Fields(v[:end]), " ")
}

func TestTheRootIsTheConversationPart(t *testing.T) {
	a, b := RootID(index(1, 0)), RootID(index(1, 3))
	if a == "" || a != b {
		t.Fatalf("a conversation and its reply: %q, %q", a, b)
	}
	if c := RootID(index(2, 1)); c == a {
		t.Error("two conversations share a root")
	}
	if !strings.HasSuffix(a, "@"+Domain) {
		t.Errorf("root %q", a)
	}
	for _, bad := range []string{"", "not base64!", base64.StdEncoding.EncodeToString(make([]byte, 21)), base64.StdEncoding.EncodeToString(make([]byte, 24))} {
		if RootID(bad) != "" {
			t.Errorf("%q gave a root", bad)
		}
	}
}

func TestTheRootGoesFirstInReferences(t *testing.T) {
	root := "<" + RootID(index(1, 2)) + ">"
	in := msg("From: a@example.test", "Subject: RE: plan", "Thread-Index: "+index(1, 2),
		"In-Reply-To: <p2@example.test>", "References: <p1@example.test>\r\n <p2@example.test>", "Thread-Topic: plan")
	out, ok := Root(in)
	if !ok {
		t.Fatal("unchanged")
	}
	if got := refsOf(t, out); got != root+" <p1@example.test> <p2@example.test>" {
		t.Errorf("References: %q", got)
	}
	if !strings.HasSuffix(string(out), "\r\n\r\nbody line\r\n") || !strings.Contains(string(out), "\r\nThread-Topic: plan\r\n") {
		t.Errorf("the rest of the message changed:\n%s", out)
	}
	if strings.Count(string(out), "References:") != 1 {
		t.Error("two References fields")
	}
	// Applying it again changes nothing.
	if again, ok := Root(out); ok || string(again) != string(out) {
		t.Error("not idempotent")
	}
}

func TestAReplyWithoutReferencesKeepsItsParent(t *testing.T) {
	root := "<" + RootID(index(3, 1)) + ">"
	out, ok := Root(msg("Subject: RE: x", "In-Reply-To: <p@example.test>", "Thread-Index: "+index(3, 1)))
	if !ok || refsOf(t, out) != root+" <p@example.test>" || !strings.Contains(string(out), "In-Reply-To: <p@example.test>") {
		t.Errorf("%s", out)
	}
}

func TestTheFirstMessageGetsTheRootAlone(t *testing.T) {
	root := "<" + RootID(index(4, 0)) + ">"
	out, ok := Root(msg("Subject: plan", "Thread-Index: "+index(4, 0)))
	if !ok || refsOf(t, out) != root {
		t.Errorf("%s", out)
	}
}

func TestMessagesThatAreLeftAlone(t *testing.T) {
	for name, m := range map[string][]byte{
		"no thread-index":  msg("Subject: x", "References: <p@example.test>"),
		"bad thread-index": msg("Subject: x", "Thread-Index: AQ=="),
		"dkim":             msg("DKIM-Signature: v=1; a=rsa-sha256; h=from:references", "Thread-Index: "+index(5, 1)),
		"no blank line":    []byte("Subject: x\r\nThread-Index: " + index(5, 1) + "\r\n"),
	} {
		if out, ok := Root(m); ok || string(out) != string(m) {
			t.Errorf("%s: changed", name)
		}
	}
}

func TestBareLineFeedsStayBare(t *testing.T) {
	in := []byte("Subject: x\nThread-Index: " + index(6, 0) + "\n\nbody\n")
	out, ok := Root(in)
	if !ok || strings.Contains(string(out), "\r") || !strings.Contains(string(out), "\nReferences: <conv-") {
		t.Errorf("%q", out)
	}
}
