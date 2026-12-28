// Command loadtest drives the HTTP API at a target requests per second and
// reports achieved throughput and latency percentiles.
//
// It creates (or reuses) two users, verifies the sender's KYC, tops up the
// sender, then runs P2P transfers for the configured duration.
// Run the server with a high USER_RATE_LIMIT_* (or 0 to disable) for this test.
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
	"sync"
	"time"
)

type client struct {
	base string
	http *http.Client
}

func (c *client) do(method, path, token string, headers map[string]string, body any) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, out, nil
}

func ensureUser(c *client, handle, email, phone, password string) (string, error) {
	code, body, err := c.do(http.MethodPost, "/v1/auth/register", "", nil, map[string]any{
		"handle": handle, "email": email, "phone": phone, "password": password,
	})
	if err == nil && code == http.StatusCreated {
		var r struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(body, &r)
		return r.Token, nil
	}
	code, body, err = c.do(http.MethodPost, "/v1/auth/login", "", nil, map[string]any{
		"identifier": email, "password": password,
	})
	if err != nil {
		return "", err
	}
	if code != http.StatusOK {
		return "", fmt.Errorf("login %s: %d %s", email, code, body)
	}
	var r struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body, &r)
	return r.Token, nil
}

func pct(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	return sorted[idx]
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

func run() error {
	base := flag.String("base", "http://localhost:8080", "API base URL")
	target := flag.Int("tps", 500, "target requests per second")
	duration := flag.Duration("duration", 10*time.Second, "test duration")
	amount := flag.Int64("amount", 1, "kobo per transfer")
	workers := flag.Int("workers", 100, "concurrent workers")
	senders := flag.Int("senders", 50, "number of sender wallets (spreads the hot-account lock)")
	idem := flag.Bool("idempotency", true, "send a unique Idempotency-Key per request")
	password := flag.String("password", "password123", "password for the load-test users")
	flag.Parse()

	tr := &http.Transport{
		MaxIdleConns:        400,
		MaxIdleConnsPerHost: 400,
		DisableCompression:  true,
	}
	c := &client{base: *base, http: &http.Client{Timeout: 15 * time.Second, Transport: tr}}

	if _, err := ensureUser(c, "loadrecv", "loadrecv@example.com", "+2348090000002", *password); err != nil {
		return fmt.Errorf("recipient: %w", err)
	}

	// Prepare many sender wallets in parallel: register (or log in), verify KYC
	// (BVN + NIN -> tier 2), and top up so each has funds and a daily limit that
	// covers the run. One wallet would serialise every transfer on its row lock.
	nSenders := *senders
	if nSenders < 1 {
		nSenders = 1
	}
	senderToks := make([]string, nSenders)
	var (
		prepWG   sync.WaitGroup
		prepOnce sync.Once
		prepErr  error
		sem      = make(chan struct{}, 10)
	)
	setPrepErr := func(err error) { prepOnce.Do(func() { prepErr = err }) }
	for i := 0; i < nSenders; i++ {
		prepWG.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer prepWG.Done()
			defer func() { <-sem }()
			handle := fmt.Sprintf("loadsender%d", i)
			email := handle + "@example.com"
			phone := fmt.Sprintf("+234809%06d", i+1)
			tok, err := ensureUser(c, handle, email, phone, *password)
			if err != nil {
				setPrepErr(fmt.Errorf("sender %d: %w", i, err))
				return
			}
			code, body, err := c.do(http.MethodPost, "/v1/kyc", tok, nil, map[string]any{
				"bvn": "12345678901", "nin": "10987654321",
			})
			if err != nil || code/100 != 2 {
				setPrepErr(fmt.Errorf("kyc %d: %d %s %v", i, code, body, err))
				return
			}
			code, body, err = c.do(http.MethodPost, "/v1/topups", tok,
				map[string]string{"Idempotency-Key": fmt.Sprintf("load-topup-%d-%d", time.Now().UnixNano(), i)},
				map[string]any{"amount": 100000, "channel": "card"})
			if err != nil || code/100 != 2 {
				setPrepErr(fmt.Errorf("top-up %d: %d %s %v", i, code, body, err))
				return
			}
			senderToks[i] = tok
		}(i)
	}
	prepWG.Wait()
	if prepErr != nil {
		return prepErr
	}

	// Schedule requests at the target rate into a job channel.
	type result struct {
		d    time.Duration
		code int
		err  error
	}
	jobs := make(chan int, *workers*2)
	results := make(chan result, *workers*2)

	var wg sync.WaitGroup
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range jobs {
				hdr := map[string]string{}
				if *idem {
					hdr["Idempotency-Key"] = fmt.Sprintf("load-%d-%d", time.Now().Unix(), n)
				}
				senderTok := senderToks[n%len(senderToks)]
				start := time.Now()
				code, _, err := c.do(http.MethodPost, "/v1/transfers", senderTok, hdr, map[string]any{
					"recipient_handle": "@loadrecv", "amount": *amount,
				})
				results <- result{d: time.Since(start), code: code, err: err}
			}
		}()
	}

	var (
		mu        sync.Mutex
		latencies []time.Duration
		statuses  = map[string]int{}
		success   int
	)
	done := make(chan struct{})
	go func() {
		for r := range results {
			mu.Lock()
			latencies = append(latencies, r.d)
			switch {
			case r.err != nil:
				statuses["network_error"]++
			default:
				statuses[fmt.Sprintf("%d", r.code)]++
				if r.code/100 == 2 {
					success++
				}
			}
			mu.Unlock()
		}
		close(done)
	}()

	interval := time.Second / time.Duration(*target)
	if interval <= 0 {
		interval = time.Nanosecond
	}
	start := time.Now()
	deadline := time.NewTimer(*duration)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		n := 0
		for {
			select {
			case <-deadline.C:
				close(jobs)
				return
			case <-ticker.C:
				select {
				case jobs <- n:
					n++
				default:
					// workers are saturated; the next tick will try again
				}
			}
		}
	}()
	wg.Wait()
	close(results)
	<-done
	elapsed := time.Since(start)

	mu.Lock()
	total := len(latencies)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	fmt.Printf("\nloadtest: target=%d/s duration=%s workers=%d\n", *target, *duration, *workers)
	fmt.Printf("requests=%d success=%d achieved=%.1f req/s elapsed=%s\n",
		total, success, float64(total)/elapsed.Seconds(), elapsed.Round(time.Millisecond))
	fmt.Printf("latency: p50=%s p95=%s p99=%s max=%s\n",
		pct(latencies, 0.50).Round(time.Microsecond),
		pct(latencies, 0.95).Round(time.Microsecond),
		pct(latencies, 0.99).Round(time.Microsecond),
		pct(latencies, 1.0).Round(time.Microsecond))
	fmt.Printf("statuses: %v\n", statuses)
	mu.Unlock()
	if success == 0 && total > 0 {
		return fmt.Errorf("no successful requests")
	}
	return nil
}
