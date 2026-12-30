//go:build devfake

package engine_test

import (
	"context"
	"testing"
	"time"

	"easbridge/internal/engine"
	"easbridge/internal/fakeupstream"
	"easbridge/internal/upstream"
)

// Issue #4 of the fork: a gateway that cut held Pings with HTTP 504 opened the breaker,
// and a submission that came during the pause failed.

func TestAGatewayCuttingPingWith504DoesNotPauseTheMailbox(t *testing.T) {
	e := newEnv(t, realBreaker, func(c *engine.Config, s *fakeupstream.Server) {
		c.PingHeartbeat = time.Second
		c.PingMinHeartbeat = 400 * time.Millisecond
		s.PingDropAfter = 300 * time.Millisecond
		s.PingDropErr = &upstream.ThrottleError{HTTP: 504}
	})
	a := e.login()
	e.mirrored(a, "Inbox", "INBOX")
	before := e.srv.Calls("Ping")
	consistently(t, "the mailbox is not paused", 2500*time.Millisecond, func() bool { return !e.acctStatus().Paused })
	if n := e.srv.Calls("Ping") - before; n < 4 {
		t.Fatalf("%d Pings in 2.5 s; the test needs several cut ones", n)
	}
	if err := a.SendMail(context.Background(), mailBytes("after-504@x", "s", e.clock.Now(), "")); err != nil {
		t.Errorf("a submission after the cut Pings: %v", err)
	}
}

func TestAPingThat504sAtOnceStillCounts(t *testing.T) {
	e := newEnv(t, realBreaker)
	a := e.login()
	e.mirrored(a, "Inbox", "INBOX")
	e.srv.FailNext("Ping", &upstream.ThrottleError{HTTP: 504}, -1)
	eventually(t, "the breaker opens", func() bool { return e.acctStatus().Paused })
}

func TestASubmissionWaitsOutAShortPause(t *testing.T) {
	e := newEnv(t, realBreaker)
	a := e.login()
	e.mirrored(a, "Inbox", "INBOX")
	e.srv.FailNext("Sync", &upstream.ThrottleError{HTTP: 503, Explicit: true}, 1)
	d := e.clock.Now()
	e.srv.AddMessage(testUser, e.srv.FolderID(testUser, "Inbox"), mailBytes("new@x", "s", d, ""), fakeupstream.AddOptions{Date: d})
	eventually(t, "the breaker opens", func() bool { return e.acctStatus().Paused })

	done := make(chan error, 1)
	go func() { done <- a.SendMail(context.Background(), mailBytes("during-pause@x", "s", e.clock.Now(), "")) }()
	select {
	case err := <-done:
		t.Fatalf("the submission did not wait for the 5 s pause: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	e.clock.Advance(6 * time.Second)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("after the pause: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the submission still waits after the pause ended")
	}
	if n := len(e.srv.Sent(testUser)); n != 1 {
		t.Errorf("%d messages sent", n)
	}
}

func TestASubmissionDoesNotWaitOutALongPause(t *testing.T) {
	e := newEnv(t, realBreaker)
	a := e.login()
	e.mirrored(a, "Inbox", "INBOX")
	e.srv.FailNext("Sync", &upstream.ThrottleError{HTTP: 429, RetryAfter: 10 * time.Minute, Explicit: true}, 1)
	d := e.clock.Now()
	e.srv.AddMessage(testUser, e.srv.FolderID(testUser, "Inbox"), mailBytes("new@x", "s", d, ""), fakeupstream.AddOptions{Date: d})
	eventually(t, "the breaker opens", func() bool { return e.acctStatus().Paused })
	start := time.Now()
	err := a.SendMail(context.Background(), mailBytes("long-pause@x", "s", e.clock.Now(), ""))
	if err == nil || !errorsIsUnavailable(err) {
		t.Errorf("a submission during a ten-minute pause: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("it waited %v", d)
	}
}
