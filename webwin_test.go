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
	ww := &webWindow{dir: t.TempDir()}
	defer ww.close()
	if !ww.show("data:text/html,one", 0, 0, 800, 600) {
		t.Fatal("didn't open")
	}
	time.Sleep(500 * time.Millisecond)
	ww.show("data:text/html,two", 0, 0, 800, 600)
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
