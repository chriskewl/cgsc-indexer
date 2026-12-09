package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// An own server with an empty search index must not turn songs into "none":
// the search goes to MusicBrainz.org instead.
func TestEmptyOwnIndexFallsBack(t *testing.T) {
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"recordings":[]}`))
	}))
	defer own.Close()
	org := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"recordings":[{"id":"x","title":"Always","score":100}]}`))
	}))
	defer org.Close()
	old := mbBase
	mbBase = org.URL
	defer func() { mbBase = old }()
	m := newMB(filepath.Join(t.TempDir(), "c.json"))
	m.gap = 1
	m.Server = own.URL
	recs, err := m.Search("Always", "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("got %v %v, want the MusicBrainz.org answer", recs, err)
	}
	if s, _ := m.ownServer(); s != "" {
		t.Fatal("own server should be set aside until it answers again")
	}
}

func timeNowForTest() time.Time { return time.Now() }
