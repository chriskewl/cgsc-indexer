package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"
)

// One window: the second search goes to the same window.
func TestWebWindowReused(t *testing.T) {
	if browserExe() == "" || os.Getenv("CGSC_WEB_HEADLESS") == "" {
		t.Skip("needs a browser (CGSC_WEB_HEADLESS=1)")
	}
	dir, _ := os.MkdirTemp("", "webwin")
	defer os.RemoveAll(dir)
	ww := &webWindow{dir: dir}
	defer ww.close()
	if !ww.show("data:text/html,one", 0, 0, 800, 600) {
		t.Fatal("didn't open")
	}
	time.Sleep(500 * time.Millisecond)
	// as on Windows, where Edge can hand the window to another process and
	// the one we started ends: the window is still the one to use
	ww.mu.Lock()
	first := ww.cmd
	ww.cmd = nil
	ww.mu.Unlock()
	defer func() { first.Process.Kill(); first.Wait(); time.Sleep(300 * time.Millisecond) }()
	port := ww.port
	ww.show("data:text/html,two", 0, 0, 800, 600)
	if ww.port != port {
		t.Fatal("opened a second window")
	}
	time.Sleep(500 * time.Millisecond)
	r, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", ww.port))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var ts []struct{ Type, URL string }
	json.NewDecoder(r.Body).Decode(&ts)
	pages := 0
	for _, x := range ts {
		if x.Type == "page" {
			pages++
			if x.URL != "data:text/html,two" {
				t.Errorf("page shows %s", x.URL)
			}
		}
	}
	if pages != 1 {
		t.Fatalf("%d pages: %v", pages, ts)
	}
}
