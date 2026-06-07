package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type speedResult struct {
	Run          int     `json:"run"`
	URL          string  `json:"url"`
	Bytes        int64   `json:"bytes"`
	Seconds      float64 `json:"seconds"`
	Mbps         float64 `json:"mbps"`
	StartedAtUTC string  `json:"started_at_utc"`
	Error        string  `json:"error,omitempty"`
}

type countingWriter struct {
	n int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

func measureOnce(ctx context.Context, client *http.Client, url string) speedResult {
	started := time.Now().UTC()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return speedResult{URL: url, StartedAtUTC: started.Format(time.RFC3339Nano), Error: err.Error()}
	}
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("User-Agent", "Bandwidth-vs-Page-Speed/1.0")

	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return speedResult{URL: url, StartedAtUTC: started.Format(time.RFC3339Nano), Error: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return speedResult{URL: url, StartedAtUTC: started.Format(time.RFC3339Nano), Error: resp.Status}
	}

	counter := &countingWriter{}
	if _, err := io.Copy(counter, resp.Body); err != nil {
		return speedResult{URL: url, StartedAtUTC: started.Format(time.RFC3339Nano), Bytes: counter.n, Error: err.Error()}
	}
	seconds := time.Since(start).Seconds()
	return speedResult{
		URL:          url,
		Bytes:        counter.n,
		Seconds:      seconds,
		Mbps:         float64(counter.n) * 8 / seconds / 1_000_000,
		StartedAtUTC: started.Format(time.RFC3339Nano),
	}
}

func main() {
	defaultURL := "https://speed.cloudflare.com/__down?bytes=50000000"
	url := flag.String("url", defaultURL, "download URL")
	runs := flag.Int("runs", 10, "number of measurements")
	pause := flag.Duration("pause", 2*time.Second, "pause between runs")
	timeout := flag.Duration("timeout", 90*time.Second, "per-run timeout")
	out := flag.String("out", "artifacts/raw/speed.jsonl", "JSONL output path")
	flag.Parse()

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
	client := &http.Client{}
	for i := 1; i <= *runs; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		res := measureOnce(ctx, client, *url)
		cancel()
		res.Run = i
		if err := enc.Encode(res); err != nil {
			fmt.Fprintf(os.Stderr, "write result: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("speed run %d/%d: %.2f Mbps, %.2f s, %d bytes%s\n", i, *runs, res.Mbps, res.Seconds, res.Bytes, errSuffix(res.Error))
		if i != *runs {
			time.Sleep(*pause)
		}
	}
}

func errSuffix(s string) string {
	if s == "" {
		return ""
	}
	return " error=" + s
}
