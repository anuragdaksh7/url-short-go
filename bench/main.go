// Command bench load-tests every endpoint of the running service and reports
// throughput and latency per concurrency step.
//
//	go run ./bench -base http://localhost:8080
//	go run ./bench -scenarios health,redirect -concurrency 10,100,500 -duration 15s
//
// It is closed-loop: each of N workers sends its next request as soon as the
// previous one returns, so RPS at a step is what the server sustained at that
// concurrency. Latency percentiles cover only requests that returned the
// expected status; everything else is counted as an error.
//
// It writes to the target's database (a bench user plus one user per
// register request and a link per create-link request), so point it at a
// disposable environment. Short URLs are only url_A..url_Z, so create-link
// starts failing once those are taken; redirect seeds its codes from the
// links created at startup, or from -short-codes if that yields none.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"text/tabwriter"
	"time"
)

const benchPassword = "benchpass123"

type scenario struct {
	name   string
	expect int
	build  func() (*http.Request, error)
}

type stepResult struct {
	Scenario        string      `json:"scenario"`
	Concurrency     int         `json:"concurrency"`
	DurationSec     float64     `json:"duration_sec"`
	Requests        int         `json:"requests"`
	OK              int         `json:"ok"`
	TransportErrors int         `json:"transport_errors"`
	Statuses        map[int]int `json:"statuses"`
	RPS             float64     `json:"rps"`
	OKRPS           float64     `json:"ok_rps"`
	ErrorRate       float64     `json:"error_rate"`
	P50ms           float64     `json:"p50_ms"`
	P95ms           float64     `json:"p95_ms"`
	P99ms           float64     `json:"p99_ms"`
	MaxMs           float64     `json:"max_ms"`
}

func main() {
	base := flag.String("base", "http://localhost:8080", "base URL of the service")
	names := flag.String("scenarios", "health,redirect,login,register,create-link", "comma-separated scenarios to run")
	concs := flag.String("concurrency", "1,10,50,100", "comma-separated concurrency steps")
	dur := flag.Duration("duration", 10*time.Second, "duration of each step")
	maxErr := flag.Float64("max-error-rate", 0.01, "highest error rate a step may have to count towards capacity")
	slo := flag.Duration("p99-slo", 500*time.Millisecond, "highest p99 a step may have to count towards capacity")
	codes := flag.String("short-codes", "", "comma-separated existing short URLs for the redirect scenario")
	jsonOut := flag.String("json", "", "also write all step results to this file as JSON")
	compare := flag.String("compare", "", "baseline JSON written by -json; print deltas and exit 1 on regression")
	tolerance := flag.Float64("tolerance", 0.15, "relative ok rps drop or p99 rise vs -compare that counts as a regression")
	flag.Parse()

	steps, err := parseInts(*concs)
	if err != nil {
		fatalf("bad -concurrency: %v", err)
	}
	maxConc := 0
	for _, c := range steps {
		maxConc = max(maxConc, c)
	}

	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns:        maxConc,
			MaxIdleConnsPerHost: maxConc,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	if err := ping(client, *base); err != nil {
		fatalf("service not reachable at %s: %v", *base, err)
	}

	runID := time.Now().UnixNano()
	email := fmt.Sprintf("bench_%d@example.com", runID)
	if _, err := postJSON(client, *base+"/user/create", "", map[string]string{"email": email, "name": "bench", "password": benchPassword}, http.StatusOK); err != nil {
		fatalf("setup: create user: %v", err)
	}
	loginBody, err := postJSON(client, *base+"/user/login", "", map[string]string{"email": email, "password": benchPassword}, http.StatusOK)
	if err != nil {
		fatalf("setup: login: %v", err)
	}
	var login struct{ Token string }
	if err := json.Unmarshal(loginBody, &login); err != nil || login.Token == "" {
		fatalf("setup: no token in login response: %s", loginBody)
	}

	shortCodes := splitNonEmpty(*codes)
	if len(shortCodes) == 0 {
		shortCodes = seedLinks(client, *base, login.Token, runID)
	}

	var seq atomic.Int64
	jsonReq := func(path, token string, body any) (*http.Request, error) {
		b, _ := json.Marshal(body)
		req, err := http.NewRequest(http.MethodPost, *base+path, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, nil
	}

	all := map[string]scenario{
		"health": {"health", http.StatusOK, func() (*http.Request, error) {
			return http.NewRequest(http.MethodGet, *base+"/", nil)
		}},
		"register": {"register", http.StatusOK, func() (*http.Request, error) {
			n := seq.Add(1)
			return jsonReq("/user/create", "", map[string]string{
				"email": fmt.Sprintf("bench_%d_%d@example.com", runID, n), "name": "bench", "password": benchPassword,
			})
		}},
		"login": {"login", http.StatusOK, func() (*http.Request, error) {
			return jsonReq("/user/login", "", map[string]string{"email": email, "password": benchPassword})
		}},
		"create-link": {"create-link", http.StatusCreated, func() (*http.Request, error) {
			n := seq.Add(1)
			return jsonReq("/link/create", login.Token, map[string]string{
				"original_url": fmt.Sprintf("https://example.com/bench/%d/%d", runID, n),
			})
		}},
		"redirect": {"redirect", http.StatusFound, func() (*http.Request, error) {
			n := seq.Add(1)
			return http.NewRequest(http.MethodGet, *base+"/r/"+shortCodes[int(n)%len(shortCodes)], nil)
		}},
	}

	var chosen []scenario
	for _, n := range splitNonEmpty(*names) {
		sc, ok := all[n]
		if !ok {
			fatalf("unknown scenario %q", n)
		}
		if n == "redirect" && len(shortCodes) == 0 {
			fmt.Fprintln(os.Stderr, "skipping redirect: no short URLs available (pass -short-codes)")
			continue
		}
		chosen = append(chosen, sc)
	}

	var results []stepResult
	for _, sc := range chosen {
		fmt.Printf("\n== %s (expect %d)\n", sc.name, sc.expect)
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "conc\treqs\trps\tok rps\terr %\tp50\tp95\tp99\tmax\tstatuses")
		for _, c := range steps {
			r := runStep(client, sc, c, *dur)
			results = append(results, r)
			lat := func(v float64) string {
				if r.OK == 0 {
					return "-"
				}
				return ms(v)
			}
			fmt.Fprintf(tw, "%d\t%d\t%.0f\t%.0f\t%.2f\t%s\t%s\t%s\t%s\t%s\n",
				r.Concurrency, r.Requests, r.RPS, r.OKRPS, r.ErrorRate*100,
				lat(r.P50ms), lat(r.P95ms), lat(r.P99ms), lat(r.MaxMs), statusSummary(r))
			tw.Flush()
		}
	}

	fmt.Printf("\n== capacity (error rate <= %.2f%%, p99 <= %s)\n", *maxErr*100, *slo)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "scenario\tbest ok rps\tat conc\tp99")
	for _, sc := range chosen {
		var best *stepResult
		for i := range results {
			r := &results[i]
			if r.Scenario != sc.name || r.OK == 0 || r.ErrorRate > *maxErr || r.P99ms > float64(slo.Milliseconds()) {
				continue
			}
			if best == nil || r.OKRPS > best.OKRPS {
				best = r
			}
		}
		if best == nil {
			fmt.Fprintf(tw, "%s\tno step met the limits\t-\t-\n", sc.name)
			continue
		}
		fmt.Fprintf(tw, "%s\t%.0f\t%d\t%s\n", sc.name, best.OKRPS, best.Concurrency, ms(best.P99ms))
	}
	tw.Flush()

	if *jsonOut != "" {
		b, _ := json.MarshalIndent(results, "", "  ")
		if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
			fatalf("write %s: %v", *jsonOut, err)
		}
	}

	if *compare != "" {
		if compareResults(*compare, results, *tolerance, *maxErr) {
			os.Exit(1)
		}
	}
}

// compareResults prints each step against the same scenario and concurrency
// in the baseline file and reports whether any step regressed.
func compareResults(path string, now []stepResult, tol, maxErr float64) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		fatalf("read baseline: %v", err)
	}
	var base []stepResult
	if err := json.Unmarshal(raw, &base); err != nil {
		fatalf("parse baseline %s: %v", path, err)
	}
	type key struct {
		scenario string
		conc     int
	}
	byKey := map[key]stepResult{}
	for _, b := range base {
		byKey[key{b.Scenario, b.Concurrency}] = b
	}

	delta := func(was, is float64) string {
		if was == 0 {
			return "n/a"
		}
		return fmt.Sprintf("%+.1f%%", (is-was)/was*100)
	}

	fmt.Printf("\n== vs baseline %s (regression: ok rps down or p99 up by more than %.0f%%, or error rate up by more than %.2f points)\n", path, tol*100, maxErr*100)
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "scenario\tconc\tok rps\tΔ\tp99\tΔ\terr %\t")
	regressed := false
	for _, n := range now {
		b, ok := byKey[key{n.Scenario, n.Concurrency}]
		if !ok {
			fmt.Fprintf(tw, "%s\t%d\t%.0f\t-\t%.1fms\t-\t%.2f\tnot in baseline\n", n.Scenario, n.Concurrency, n.OKRPS, n.P99ms, n.ErrorRate*100)
			continue
		}
		bad := n.OKRPS < b.OKRPS*(1-tol) || n.ErrorRate > b.ErrorRate+maxErr ||
			(b.OK > 0 && n.OK > 0 && n.P99ms > b.P99ms*(1+tol))
		verdict := ""
		if bad {
			verdict = "REGRESSION"
			regressed = true
		}
		fmt.Fprintf(tw, "%s\t%d\t%.0f→%.0f\t%s\t%.1f→%.1fms\t%s\t%.2f\t%s\n",
			n.Scenario, n.Concurrency, b.OKRPS, n.OKRPS, delta(b.OKRPS, n.OKRPS),
			b.P99ms, n.P99ms, delta(b.P99ms, n.P99ms), n.ErrorRate*100, verdict)
	}
	tw.Flush()
	return regressed
}

func runStep(client *http.Client, sc scenario, conc int, dur time.Duration) stepResult {
	type workerOut struct {
		lats     []time.Duration
		statuses map[int]int
		transErr int
	}
	outs := make([]workerOut, conc)
	start := time.Now()
	end := start.Add(dur)

	var wg sync.WaitGroup
	for w := 0; w < conc; w++ {
		wg.Add(1)
		go func(out *workerOut) {
			defer wg.Done()
			out.statuses = map[int]int{}
			for time.Now().Before(end) {
				req, err := sc.build()
				if err != nil {
					out.transErr++
					continue
				}
				t0 := time.Now()
				resp, err := client.Do(req)
				if err != nil {
					out.transErr++
					continue
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				lat := time.Since(t0)
				out.statuses[resp.StatusCode]++
				if resp.StatusCode == sc.expect {
					out.lats = append(out.lats, lat)
				}
			}
		}(&outs[w])
	}
	wg.Wait()
	elapsed := time.Since(start)

	r := stepResult{Scenario: sc.name, Concurrency: conc, DurationSec: elapsed.Seconds(), Statuses: map[int]int{}}
	var lats []time.Duration
	for _, o := range outs {
		lats = append(lats, o.lats...)
		r.TransportErrors += o.transErr
		r.Requests += o.transErr
		for code, n := range o.statuses {
			r.Statuses[code] += n
			r.Requests += n
		}
	}
	r.OK = len(lats)
	r.RPS = float64(r.Requests) / elapsed.Seconds()
	r.OKRPS = float64(r.OK) / elapsed.Seconds()
	if r.Requests > 0 {
		r.ErrorRate = float64(r.Requests-r.OK) / float64(r.Requests)
	}
	sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
	if len(lats) > 0 {
		r.P50ms = pct(lats, 0.50)
		r.P95ms = pct(lats, 0.95)
		r.P99ms = pct(lats, 0.99)
		r.MaxMs = float64(lats[len(lats)-1].Microseconds()) / 1000
	}
	return r
}

func seedLinks(client *http.Client, base, token string, runID int64) []string {
	seen := map[string]bool{}
	var codes []string
	for i := 0; i < 40; i++ {
		body, err := postJSON(client, base+"/link/create", token,
			map[string]string{"original_url": fmt.Sprintf("https://example.com/seed/%d/%d", runID, i)}, http.StatusCreated)
		if err != nil {
			continue
		}
		var res struct {
			ShortURL string `json:"short_url"`
		}
		if json.Unmarshal(body, &res) == nil && res.ShortURL != "" && !seen[res.ShortURL] {
			seen[res.ShortURL] = true
			codes = append(codes, res.ShortURL)
		}
	}
	return codes
}

func postJSON(client *http.Client, url, token string, body any, want int) ([]byte, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, bytes.TrimSpace(out))
	}
	return out, nil
}

func ping(client *http.Client, base string) error {
	resp, err := client.Get(base + "/")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET / returned %d", resp.StatusCode)
	}
	return nil
}

func pct(sorted []time.Duration, p float64) float64 {
	i := int(float64(len(sorted)-1) * p)
	return float64(sorted[i].Microseconds()) / 1000
}

func ms(v float64) string { return fmt.Sprintf("%.1fms", v) }

func statusSummary(r stepResult) string {
	codes := make([]int, 0, len(r.Statuses))
	for c := range r.Statuses {
		codes = append(codes, c)
	}
	sort.Ints(codes)
	parts := make([]string, 0, len(codes)+1)
	for _, c := range codes {
		parts = append(parts, fmt.Sprintf("%d:%d", c, r.Statuses[c]))
	}
	if r.TransportErrors > 0 {
		parts = append(parts, fmt.Sprintf("err:%d", r.TransportErrors))
	}
	return strings.Join(parts, " ")
}

func parseInts(s string) ([]int, error) {
	var out []int
	for _, p := range splitNonEmpty(s) {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%q", p)
		}
		out = append(out, n)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty")
	}
	return out, nil
}

func splitNonEmpty(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func fatalf(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(1)
}
