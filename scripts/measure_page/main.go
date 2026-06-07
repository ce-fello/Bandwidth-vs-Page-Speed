package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type pageResult struct {
	Site           string   `json:"site"`
	URL            string   `json:"url"`
	Split          string   `json:"split"`
	Run            int      `json:"run"`
	StartedAtUTC   string   `json:"started_at_utc"`
	BytesEncoded   int64    `json:"bytes_encoded"`
	Seconds        float64  `json:"seconds"`
	Requests       int      `json:"requests"`
	Origins        []string `json:"origins"`
	OriginCount    int      `json:"origin_count"`
	FailedRequests int      `json:"failed_requests"`
	Error          string   `json:"error,omitempty"`
}

type siteDef struct {
	Site  string
	URL   string
	Split string
	Runs  int
}

var labSites = []siteDef{
	{Site: "dfki", URL: "https://www.dfki.de/", Split: "train"},
	{Site: "wikipedia", URL: "https://www.wikipedia.org/", Split: "train"},
	{Site: "python", URL: "https://www.python.org/", Split: "train"},
	{Site: "example", URL: "https://example.com/", Split: "train"},
	{Site: "rust", URL: "https://www.rust-lang.org/", Split: "test"},
	{Site: "kernel", URL: "https://www.kernel.org/", Split: "test"},
	{Site: "iana", URL: "https://www.iana.org/", Split: "test"},
}

func main() {
	targetURL := flag.String("url", "", "single URL to measure; if empty, use preset")
	runs := flag.Int("runs", 1, "runs for single URL")
	preset := flag.String("preset", "", "preset name: lab1")
	targetRuns := flag.Int("target-runs", 10, "runs for dfki.de in lab1 preset")
	modelRuns := flag.Int("model-runs", 5, "runs for other model sites")
	out := flag.String("out", "artifacts/raw/pages.jsonl", "JSONL output path")
	chrome := flag.String("chrome", defaultChromePath(), "Chrome executable")
	timeout := flag.Duration("timeout", 60*time.Second, "per-page timeout")
	idle := flag.Duration("idle", time.Second, "network idle duration after DOM/images complete")
	postLoadWait := flag.Duration("post-load-wait", 2*time.Second, "extra wait after Chrome load event and complete images")
	flag.Parse()

	sites := make([]siteDef, 0)
	if *targetURL != "" {
		sites = append(sites, siteDef{Site: hostLabel(*targetURL), URL: *targetURL, Split: "single", Runs: *runs})
	} else if *preset == "lab1" {
		for _, s := range labSites {
			if s.Site == "dfki" {
				s.Runs = *targetRuns
			} else {
				s.Runs = *modelRuns
			}
			sites = append(sites, s)
		}
	} else {
		fmt.Fprintln(os.Stderr, "provide -url or -preset lab1")
		os.Exit(2)
	}

	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create output dir: %v\n", err)
		os.Exit(1)
	}
	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create output file: %v\n", err)
		os.Exit(1)
	}
	defer f.Close()
	enc := json.NewEncoder(f)

	for _, site := range sites {
		for i := 1; i <= site.Runs; i++ {
			res := measurePage(*chrome, site, i, *timeout, *idle, *postLoadWait)
			if err := enc.Encode(res); err != nil {
				fmt.Fprintf(os.Stderr, "write result: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("page %s run %d/%d: %.3f s, %.2f MB, %d req, %d origins%s\n",
				site.Site, i, site.Runs, res.Seconds, float64(res.BytesEncoded)/1_000_000, res.Requests, res.OriginCount, errSuffix(res.Error))
			time.Sleep(2 * time.Second)
		}
	}
}

func measurePage(chromePath string, site siteDef, run int, timeout, idle, postLoadWait time.Duration) pageResult {
	started := time.Now().UTC()
	res := pageResult{Site: site.Site, URL: site.URL, Split: site.Split, Run: run, StartedAtUTC: started.Format(time.RFC3339Nano)}

	userDir, err := os.MkdirTemp("", "bwp-chrome-*")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer os.RemoveAll(userDir)

	ctx, cancel := context.WithTimeout(context.Background(), timeout+15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chromePath,
		"--headless=new",
		"--remote-debugging-port=0",
		"--user-data-dir="+userDir,
		"--disable-background-networking",
		"--disable-default-apps",
		"--disable-extensions",
		"--disable-sync",
		"--disable-translate",
		"--metrics-recording-only",
		"--no-first-run",
		"--no-default-browser-check",
		"about:blank",
	)
	if err := cmd.Start(); err != nil {
		res.Error = err.Error()
		return res
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	port, err := waitDevtoolsPort(userDir, 10*time.Second)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	wsURL, err := newTab(port)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	client, err := dialCDP(wsURL)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer client.Close()

	stats := &pageStats{active: map[string]bool{}, origins: map[string]bool{}}
	go func() {
		for ev := range client.Events() {
			stats.handle(ev)
		}
	}()

	if _, err := client.Call("Network.enable", map[string]any{}); err != nil {
		res.Error = err.Error()
		return res
	}
	_, _ = client.Call("Network.setCacheDisabled", map[string]any{"cacheDisabled": true})
	if _, err := client.Call("Page.enable", map[string]any{}); err != nil {
		res.Error = err.Error()
		return res
	}
	if _, err := client.Call("Runtime.enable", map[string]any{}); err != nil {
		res.Error = err.Error()
		return res
	}

	start := time.Now()
	if _, err := client.Call("Page.navigate", map[string]any{"url": site.URL}); err != nil {
		res.Error = err.Error()
		return res
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		complete, _ := pageComplete(client)
		stats.mu.Lock()
		lastEvent := stats.lastEvent
		loadFiredAt := stats.loadFiredAt
		stats.mu.Unlock()
		if complete && !loadFiredAt.IsZero() && time.Since(loadFiredAt) >= postLoadWait {
			break
		}
		if complete && !lastEvent.IsZero() && time.Since(lastEvent) >= idle {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	res.Seconds = time.Since(start).Seconds()
	stats.mu.Lock()
	res.BytesEncoded = stats.bytes
	res.Requests = stats.requests
	res.FailedRequests = stats.failed
	for origin := range stats.origins {
		res.Origins = append(res.Origins, origin)
	}
	stats.mu.Unlock()
	res.OriginCount = len(res.Origins)
	if time.Now().After(deadline) {
		res.Error = "page measurement timeout"
	}
	return res
}

type pageStats struct {
	mu          sync.Mutex
	active      map[string]bool
	origins     map[string]bool
	lastEvent   time.Time
	loadFiredAt time.Time
	bytes       int64
	requests    int
	failed      int
}

func (s *pageStats) handle(ev cdpEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastEvent = time.Now()
	switch ev.Method {
	case "Page.loadEventFired":
		s.loadFiredAt = time.Now()
	case "Network.requestWillBeSent":
		id := strParam(ev.Params, "requestId")
		if id != "" {
			s.active[id] = true
		}
		s.requests++
		if req, ok := ev.Params["request"].(map[string]any); ok {
			if rawURL, _ := req["url"].(string); rawURL != "" {
				if u, err := url.Parse(rawURL); err == nil && u.Scheme != "data" && u.Host != "" {
					s.origins[u.Scheme+"://"+u.Host] = true
				}
			}
		}
	case "Network.loadingFinished":
		id := strParam(ev.Params, "requestId")
		delete(s.active, id)
		if v, ok := ev.Params["encodedDataLength"].(float64); ok {
			s.bytes += int64(math.Round(v))
		}
	case "Network.loadingFailed":
		id := strParam(ev.Params, "requestId")
		delete(s.active, id)
		s.failed++
	}
}

func pageComplete(c *cdpClient) (bool, error) {
	expr := `document.readyState === "complete" && Array.from(document.images || []).every(function(i) { return i.complete; })`
	resp, err := c.Call("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true})
	if err != nil {
		return false, err
	}
	result, _ := resp["result"].(map[string]any)
	value, _ := result["value"].(bool)
	return value, nil
}

func waitDevtoolsPort(userDir string, timeout time.Duration) (string, error) {
	path := filepath.Join(userDir, "DevToolsActivePort")
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) > 0 && lines[0] != "" {
				return lines[0], nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return "", errors.New("Chrome DevToolsActivePort was not created")
}

func newTab(port string) (string, error) {
	endpoint := "http://127.0.0.1:" + port + "/json/new?about:blank"
	req, _ := http.NewRequest(http.MethodPut, endpoint, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode >= 400 {
		if resp != nil {
			resp.Body.Close()
		}
		resp, err = http.Get(endpoint)
	}
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var data struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return "", err
	}
	if data.WebSocketDebuggerURL == "" {
		return "", errors.New("missing webSocketDebuggerUrl")
	}
	return data.WebSocketDebuggerURL, nil
}

type cdpEvent struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

type cdpClient struct {
	conn    *websocket.Conn
	mu      sync.Mutex
	nextID  int
	pending map[int]chan map[string]any
	events  chan cdpEvent
}

func dialCDP(wsURL string) (*cdpClient, error) {
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		return nil, err
	}
	c := &cdpClient{conn: conn, pending: map[int]chan map[string]any{}, events: make(chan cdpEvent, 256)}
	go c.readLoop()
	return c, nil
}

func (c *cdpClient) Events() <-chan cdpEvent { return c.events }

func (c *cdpClient) Close() error {
	return c.conn.Close()
}

func (c *cdpClient) Call(method string, params map[string]any) (map[string]any, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan map[string]any, 1)
	c.pending[id] = ch
	msg := map[string]any{"id": id, "method": method, "params": params}
	err := c.conn.WriteJSON(msg)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}

	select {
	case resp := <-ch:
		if errObj, ok := resp["error"]; ok {
			return resp, fmt.Errorf("cdp %s: %v", method, errObj)
		}
		if result, ok := resp["result"].(map[string]any); ok {
			return result, nil
		}
		return map[string]any{}, nil
	case <-time.After(10 * time.Second):
		return nil, fmt.Errorf("cdp %s timeout", method)
	}
}

func (c *cdpClient) readLoop() {
	defer close(c.events)
	for {
		var msg map[string]any
		if err := c.conn.ReadJSON(&msg); err != nil {
			return
		}
		if idFloat, ok := msg["id"].(float64); ok {
			id := int(idFloat)
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
			continue
		}
		if method, ok := msg["method"].(string); ok {
			params, _ := msg["params"].(map[string]any)
			select {
			case c.events <- cdpEvent{Method: method, Params: params}:
			default:
			}
		}
	}
}

func strParam(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func defaultChromePath() string {
	if p := os.Getenv("CHROME"); p != "" {
		return p
	}
	if _, err := os.Stat("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"); err == nil {
		return "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	}
	return "google-chrome"
}

func hostLabel(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "site"
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

func errSuffix(s string) string {
	if s == "" {
		return ""
	}
	return " error=" + s
}
