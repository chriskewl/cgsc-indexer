package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// home and org stand-ins: home's handler decides per request
func breakerSetup(t *testing.T, home http.HandlerFunc) (*MB, *int32) {
	h := httptest.NewServer(home)
	t.Cleanup(h.Close)
	var orgHits int32
	o := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&orgHits, 1)
		w.Write([]byte(`{"id":"org"}`))
	}))
	t.Cleanup(o.Close)
	old, oldD, oldP := mbBase, homeRetryDelays, probeEvery
	mbBase = o.URL
	homeRetryDelays = []time.Duration{2 * time.Millisecond, 2 * time.Millisecond, 2 * time.Millisecond}
	probeEvery = 50 * time.Millisecond
	m := newMB(filepath.Join(t.TempDir(), "c.json"))
	t.Cleanup(func() {
		m.SetServer("", "")        // ends any check of the server...
		time.Sleep(3 * probeEvery) // ...once it wakes
		mbBase, homeRetryDelays, probeEvery = old, oldD, oldP
	})
	m.gap = 1
	m.client.Timeout = 200 * time.Millisecond
	m.SetServer(h.URL, "k")
	return m, &orgHits
}

func TestSlowHomeIsRetried(t *testing.T) {
	var n int32
	m, org := breakerSetup(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) <= 2 {
			time.Sleep(400 * time.Millisecond) // past the timeout
		}
		w.Write([]byte(`{"id":"home"}`))
	})
	b, err := m.get("/artist/x", nil)
	if err != nil || string(b) != `{"id":"home"}` || atomic.LoadInt32(org) != 0 {
		t.Fatalf("%s %v org=%d", b, err, *org)
	}
}

func TestDownHomeFailsOverAfterThree(t *testing.T) {
	var up int32
	m, org := breakerSetup(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&up) == 0 {
			w.WriteHeader(502)
			return
		}
		w.Write([]byte(`{"id":"home"}`))
	})
	for i := 0; i < 2; i++ {
		if b, err := m.get("/artist/a"+string(rune('0'+i)), nil); err != nil || string(b) != `{"id":"org"}` {
			t.Fatalf("request %d: %s %v", i, b, err)
		}
		if !m.UsingOwn() {
			t.Fatal("failed over too soon")
		}
	}
	m.get("/artist/a2", nil)
	if m.UsingOwn() {
		t.Fatal("should fail over after 3 failures")
	}
	atomic.StoreInt32(&up, 1)
	time.Sleep(200 * time.Millisecond)
	if !m.UsingOwn() {
		t.Fatal("should switch back once home answers")
	}
	if b, _ := m.get("/artist/b", nil); string(b) != `{"id":"home"}` {
		t.Fatalf("got %s", b)
	}
	_ = org
}

func TestBadKeyNeverFallsBack(t *testing.T) {
	m, org := breakerSetup(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	_, err := m.get("/artist/x", nil)
	if !isKeyError(err) || atomic.LoadInt32(org) != 0 {
		t.Fatalf("%v org=%d", err, *org)
	}
	r := Row{"Q_TITLE": "Yesterday", "Q_ARTIST": "The Beatles", "MATCH": "pending"}
	if err := m.MatchRow(r, false); !isKeyError(err) || r["MATCH"] != "pending" {
		t.Fatalf("%v %v", err, r["MATCH"])
	}
}

func TestHomeAnswersNotSaved(t *testing.T) {
	m, _ := breakerSetup(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"id":"home"}`)) })
	m.get("/artist/x", nil)
	if len(m.cache) != 0 {
		t.Fatal("home answers shouldn't be saved")
	}
}

func TestErrorsNameTheServer(t *testing.T) {
	var notes []string
	m, _ := breakerSetup(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) })
	m.Notify = func(s string) { notes = append(notes, s) }
	m.get("/artist/x", nil)
	if len(notes) == 0 || !strings.HasPrefix(notes[0], "Your MusicBrainz server (127.0.0.1:") {
		t.Fatalf("%q", notes)
	}
	_, err := m.fetch(mbBase+"/nothing", "")
	_ = err
	if e := nameServer(mbBase+"/x", &unavailableError{msg: "busy (503)"}); e.Error() != "MusicBrainz.org: busy (503)" {
		t.Fatal(e)
	}
}

func TestWorkSearchOutIsSkipped(t *testing.T) {
	m, org := breakerSetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws/2/work" {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(`{"recordings":[{"id":"r","score":100,"title":"Yesterday","artist-credit":[{"name":"The Beatles"}]}]}`))
	})
	m.canaryAt = time.Now()
	for i := 0; i < 4; i++ {
		r := Row{"Q_TITLE": "Yesterday", "Q_ARTIST": "The Beatles"}
		if err := m.MatchRow(r, false); err != nil || r["MB_TYPE"] != "recording" {
			t.Fatalf("%v %v", err, r)
		}
	}
	if !m.UsingOwn() || atomic.LoadInt32(org) != 0 {
		t.Fatal("a missing work index shouldn't fail the server over")
	}
}
