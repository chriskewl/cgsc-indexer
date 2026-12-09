package main

// The web search window beside the Reconcile screen: one Edge window of its
// own, opened once and then pointed at each new search, so Follow Along
// doesn't stack up windows. Search sites won't show inside another page, and
// a window a page opens itself loses its name when Google takes it over, so
// CGSC Indexer drives this window through Edge's debugging connection (bound
// to 127.0.0.1, with a profile of its own).

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// browserExe finds Microsoft Edge (or, for testing elsewhere, Chrome).
func browserExe() string {
	var cands []string
	switch runtime.GOOS {
	case "windows":
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"} {
			if d := os.Getenv(env); d != "" {
				cands = append(cands, filepath.Join(d, "Microsoft", "Edge", "Application", "msedge.exe"))
			}
		}
	default:
		cands = []string{"/usr/bin/microsoft-edge", "/usr/bin/google-chrome"}
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

type webWindow struct {
	mu   sync.Mutex
	port int
	cmd  *exec.Cmd
	dir  string
}

// show points the search window at url, opening it (at x, y, w x h) if it
// isn't open. false if there's no Edge to do it with.
func (ww *webWindow) show(u string, x, y, w, h int) bool {
	ww.mu.Lock()
	defer ww.mu.Unlock()
	if ww.cmd != nil && ww.navigate(u) == nil {
		return true
	}
	ww.stopLocked()
	exe := browserExe()
	if exe == "" {
		return false
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return false
	}
	ww.port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	args := []string{"--app=" + u, "--remote-debugging-port=" + fmt.Sprint(ww.port), "--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + ww.dir, "--no-first-run", "--no-default-browser-check"}
	if os.Getenv("CGSC_WEB_HEADLESS") != "" { // tests, on a machine with no screen
		args = append(args, "--headless=new")
	}
	if w > 0 && h > 0 {
		args = append(args, fmt.Sprintf("--window-position=%d,%d", x, y), fmt.Sprintf("--window-size=%d,%d", w, h))
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		return false
	}
	ww.cmd = cmd
	go func(c *exec.Cmd) {
		c.Wait()
		ww.mu.Lock()
		if ww.cmd == c {
			ww.cmd = nil // closed by hand: the next search opens it again
		}
		ww.mu.Unlock()
	}(cmd)
	// wait (briefly) for its debugging connection, for the next search
	for i := 0; i < 30; i++ {
		if r, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", ww.port)); err == nil {
			r.Body.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return true
}

// close shuts the search window.
func (ww *webWindow) close() {
	ww.mu.Lock()
	defer ww.mu.Unlock()
	ww.stopLocked()
}

func (ww *webWindow) stopLocked() {
	if ww.cmd != nil && ww.cmd.Process != nil {
		if ws := ww.pageSocket(); ws != "" {
			cdpSend(ws, "Browser.close", nil) // the polite way: Edge saves nothing half-written
		}
		time.Sleep(200 * time.Millisecond)
		ww.cmd.Process.Kill()
	}
	ww.cmd = nil
}

// pageSocket is the debugging address of the window's page.
func (ww *webWindow) pageSocket() string {
	c := http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", ww.port))
	if err != nil {
		return ""
	}
	defer r.Body.Close()
	var targets []struct {
		Type string `json:"type"`
		WS   string `json:"webSocketDebuggerUrl"`
	}
	json.NewDecoder(r.Body).Decode(&targets)
	for _, t := range targets {
		if t.Type == "page" && t.WS != "" {
			return t.WS
		}
	}
	return ""
}

func (ww *webWindow) navigate(u string) error {
	ws := ww.pageSocket()
	if ws == "" {
		return fmt.Errorf("the search window isn't answering")
	}
	return cdpSend(ws, "Page.navigate", map[string]any{"url": u})
}

// cdpSend sends one command over a debugging websocket (a minimal client:
// one masked text frame out, one frame back).
func cdpSend(wsURL, method string, params any) error {
	pu, err := url.Parse(wsURL)
	if err != nil || !strings.HasPrefix(pu.Host, "127.0.0.1:") {
		return fmt.Errorf("bad debugging address")
	}
	conn, err := net.DialTimeout("tcp", pu.Host, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	key := make([]byte, 16)
	rand.Read(key)
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		pu.RequestURI(), pu.Host, base64.StdEncoding.EncodeToString(key))
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		return fmt.Errorf("the search window refused the connection")
	}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		if l == "\r\n" {
			break
		}
	}
	msg := map[string]any{"id": 1, "method": method}
	if params != nil {
		msg["params"] = params
	}
	payload, _ := json.Marshal(msg)
	frame := []byte{0x81}
	switch n := len(payload); {
	case n < 126:
		frame = append(frame, byte(0x80|n))
	case n < 65536:
		frame = append(frame, 0x80|126, byte(n>>8), byte(n))
	default:
		frame = append(frame, 0x80|127)
		frame = binary.BigEndian.AppendUint64(frame, uint64(n))
	}
	mask := make([]byte, 4)
	rand.Read(mask)
	frame = append(frame, mask...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%4])
	}
	if _, err := conn.Write(frame); err != nil {
		return err
	}
	br.ReadByte() // wait for the answer, so the command is done before we hang up
	return nil
}
