package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// fetch: blocks over HTTPS from a node's public feed (GET
// <url>/chain/blocks?from=&limit=, at most 64 blocks a request), each block
// verified before it is appended to -out: its height follows the last one, its
// prev_hash is the last block's hash, its hash is its contents' hash, and the
// producer schedule and signature check passes. Nothing that fails is written.
// The file holds one block per line, compact JSON as served, and always ends
// at a block boundary; a run that stops (any reason) resumes from its last
// block. Requests are paced (-per-minute) and back off on 429 (Retry-After)
// and on server or network errors. When the feed has no block after the last
// one, fetch confirms the last block against the feed once more (same hash,
// and the next block, if any, links to it) and writes -state.

type fetchOptions struct {
	cons      *scanConsensus
	out       string
	state     string
	from      uint64
	prevHash  string
	to        uint64 // 0: the feed's tip
	baseURL   string
	perMinute float64
	limit     int
	maxFails  int
	userAgent string
	client    *http.Client
	sleep     func(time.Duration)
	now       func() time.Time
	logw      io.Writer
}

// fetchState is the -state file: what was fetched and the feed's view at the end.
type fetchState struct {
	Format        string `json:"format"`
	URL           string `json:"url"`
	Out           string `json:"out"`
	From          uint64 `json:"from"`
	Last          uint64 `json:"last"`
	LastHash      string `json:"last_hash"`
	Resumed       bool   `json:"resumed"`
	ResumedAt     uint64 `json:"resumed_at,omitempty"`
	Blocks        uint64 `json:"blocks_this_run"`
	Requests      uint64 `json:"requests"`
	RateLimited   uint64 `json:"rate_limited_429"`
	Retries       uint64 `json:"retries"`
	FeedTip       uint64 `json:"feed_tip_at_end"`
	FeedHashAt    string `json:"feed_hash_of_last"`
	FeedNextLinks *bool  `json:"feed_next_block_links,omitempty"`
	Confirmed     bool   `json:"confirmed"`
	Started       string `json:"started"`
	Finished      string `json:"finished"`
	Seconds       int64  `json:"seconds"`
}

func runFetch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "the node's core.toml (consensus settings and producer schedule)")
	out := fs.String("out", "", "NDJSON file to append verified blocks to (resumed when it exists)")
	state := fs.String("state", "", "where to write the run's summary JSON (default <out>.state.json)")
	from := fs.Uint64("from", 0, "first height to fetch when -out is empty or missing")
	prevHash := fs.String("prev-hash", "", "hash of block from-1 (required when -from > 0 and -out is empty)")
	to := fs.Uint64("to", 0, "last height to fetch (0: up to the feed's tip)")
	base := fs.String("url", "https://api.qsdm.tech/api/v1", "the feed's API base URL")
	perMinute := fs.Float64("per-minute", 30, "at most this many requests a minute (every attempt counts)")
	limit := fs.Int("limit", 64, "blocks per request (the server caps it at 64)")
	maxFails := fs.Int("max-failures", 60, "give up (exit 3, resumable) after this many failed attempts in a row")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *out == "" || *perMinute <= 0 || *perMinute > 120 || *limit < 1 || *limit > 64 {
		fmt.Fprintln(stderr, "fetch: -out is required; -per-minute must be in (0, 120]; -limit in 1..64")
		return 2
	}
	if err := checkFeedURL(*base); err != nil {
		fmt.Fprintf(stderr, "fetch: %v\n", err)
		return 2
	}
	cons, err := loadConsensus(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "fetch: %v\n", err)
		return 2
	}
	st := *state
	if st == "" {
		st = *out + ".state.json"
	}
	o := fetchOptions{cons: cons, out: *out, state: st, from: *from, prevHash: strings.ToLower(*prevHash), to: *to,
		baseURL: strings.TrimRight(*base, "/"), perMinute: *perMinute, limit: *limit, maxFails: *maxFails,
		userAgent: "qsdm-rc1120-scan/1 (history check; at most " + strconv.FormatFloat(*perMinute, 'f', -1, 64) + " requests a minute)",
		client:    &http.Client{Timeout: 90 * time.Second}, sleep: time.Sleep, now: time.Now, logw: stderr}
	for _, l := range settingsLines(cons) {
		fmt.Fprintln(stderr, l)
	}
	return o.run(stdout)
}

// checkFeedURL accepts https, and plain http only on a loopback host (tests).
func checkFeedURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("-url: %v", err)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return fmt.Errorf("-url must be https (plain http only on loopback): %s", raw)
}

type chainBlocksPage struct {
	Tip    uint64            `json:"tip"`
	From   uint64            `json:"from"`
	To     uint64            `json:"to"`
	Blocks []json.RawMessage `json:"blocks"`
}

// errFetchGaveUp: too many failed attempts in a row (exit 3; resumable).
var errFetchGaveUp = errors.New("fetch: too many failed attempts in a row")

// pacer spaces request starts at least interval apart.
type pacer struct {
	interval time.Duration
	last     time.Time
	sleep    func(time.Duration)
	now      func() time.Time
}

func (p *pacer) wait() {
	if !p.last.IsZero() {
		if d := p.interval - p.now().Sub(p.last); d > 0 {
			p.sleep(d)
		}
	}
	p.last = p.now()
}

func (o *fetchOptions) run(stdout io.Writer) int {
	start := o.now()
	st := fetchState{Format: "qsdm-rc1120-scan-fetch/v1", URL: o.baseURL, Out: o.out, Started: start.UTC().Format(time.RFC3339)}
	next, prev, resumed, err := resumePoint(o.out, o.from, o.prevHash)
	if err != nil {
		fmt.Fprintf(o.logw, "fetch: %v\n", err)
		return 2
	}
	if resumed {
		st.Resumed, st.ResumedAt = true, next
		fmt.Fprintf(o.logw, "fetch: resuming %s at height %d (after %s)\n", o.out, next, prev)
	} else if next > 0 && prev == "" {
		fmt.Fprintln(o.logw, "fetch: -prev-hash (the hash of block from-1) is required when -from > 0")
		return 2
	}
	st.From = o.from
	f, err := os.OpenFile(o.out, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(o.logw, "fetch: %v\n", err)
		return 2
	}
	defer f.Close()
	pc := &pacer{interval: time.Duration(float64(time.Minute) / o.perMinute), sleep: o.sleep, now: o.now}
	lastHeight, lastHash := uint64(0), prev
	if next > 0 {
		lastHeight = next - 1
	}
	var prevBlk *chain.Block
	if prev != "" {
		prevBlk = &chain.Block{Height: lastHeight, Hash: prev}
	}
	fails, backoff := 0, time.Duration(0)
	pages := 0
	for o.to == 0 || next <= o.to {
		limit := o.limit
		if o.to != 0 && next+uint64(limit)-1 > o.to {
			limit = int(o.to - next + 1)
		}
		page, status, retryAfter, err := o.get(pc, next, limit, &st)
		if err != nil || status != http.StatusOK {
			fails++
			if fails > o.maxFails {
				fmt.Fprintf(o.logw, "fetch: giving up at height %d after %d failed attempts (last: status %d, %v); run again to resume\n", next, fails-1, status, err)
				o.writeState(&st, lastHeight, lastHash, start)
				return 3
			}
			if status != 0 && status != http.StatusTooManyRequests && status < 500 {
				fmt.Fprintf(o.logw, "fetch: the feed refused the request (status %d); stopping\n", status)
				o.writeState(&st, lastHeight, lastHash, start)
				return 1
			}
			backoff = nextBackoff(backoff, status == http.StatusTooManyRequests)
			wait := backoff
			if retryAfter > wait {
				wait = retryAfter
			}
			if status == http.StatusTooManyRequests {
				st.RateLimited++
			}
			st.Retries++
			fmt.Fprintf(o.logw, "fetch: height %d: status %d %v; waiting %s (attempt %d)\n", next, status, err, wait, fails)
			o.sleep(wait)
			continue
		}
		if next > page.Tip {
			// Caught up. (The feed clamps a from above its tip to the tip, so
			// such a request returns the tip block again, not an empty page.)
			break
		}
		if len(page.Blocks) == 0 {
			fails++
			if fails > o.maxFails {
				fmt.Fprintf(o.logw, "fetch: giving up: the feed keeps returning no block at %d below its tip %d\n", next, page.Tip)
				o.writeState(&st, lastHeight, lastHash, start)
				return 3
			}
			st.Retries++
			fmt.Fprintf(o.logw, "fetch: the feed returned no block at %d below its tip %d; retrying\n", next, page.Tip)
			o.sleep(nextBackoff(0, false))
			continue
		}
		fails, backoff = 0, 0
		var buf bytes.Buffer
		var verr error
		var good uint64
		for _, raw := range page.Blocks {
			blk, err := decodeBlock(raw)
			if err != nil {
				verr = fmt.Errorf("block after %d does not decode: %w", lastHeight, err)
				break
			}
			if blk.Height != next {
				verr = fmt.Errorf("the feed sent height %d where %d was expected", blk.Height, next)
				break
			}
			if err := linkErr(prevBlk, blk); err != nil {
				verr = err
				break
			}
			if a := authenticate(o.cons.epochs, blk); !a.hashOK || a.authErr != nil {
				verr = fmt.Errorf("block %d: hash ok %v: %v", blk.Height, a.hashOK, a.authErr)
				break
			}
			var line bytes.Buffer
			if err := json.Compact(&line, raw); err != nil {
				verr = fmt.Errorf("block %d: %w", blk.Height, err)
				break
			}
			buf.Write(line.Bytes())
			buf.WriteByte('\n')
			prevBlk = &chain.Block{Height: blk.Height, Hash: blk.Hash}
			lastHeight, lastHash = blk.Height, blk.Hash
			next = blk.Height + 1
			good++
			if o.to != 0 && next > o.to {
				break
			}
		}
		if buf.Len() > 0 {
			if _, err := f.Write(buf.Bytes()); err == nil {
				err = f.Sync()
			}
			if err != nil {
				fmt.Fprintf(o.logw, "fetch: write %s: %v\n", o.out, err)
				return 2
			}
			st.Blocks += good
		}
		if verr != nil {
			fmt.Fprintf(o.logw, "fetch: VERIFY FAILED: %v (nothing after block %d was written)\n", verr, lastHeight)
			o.writeState(&st, lastHeight, lastHash, start)
			return 1
		}
		pages++
		if pages%50 == 0 {
			el := o.now().Sub(start)
			fmt.Fprintf(o.logw, "fetch: at %d (feed tip %d), %d blocks this run, %d requests, %d rate-limited, %s\n",
				lastHeight, page.Tip, st.Blocks, st.Requests, st.RateLimited, el.Round(time.Second))
		}
	}
	// Confirm the last block against the feed once more.
	if lastHash != "" {
		o.confirm(pc, lastHeight, lastHash, &st)
	}
	o.writeState(&st, lastHeight, lastHash, start)
	fmt.Fprintf(stdout, "fetched %d blocks this run; %s ends at %d %s; feed tip %d; confirmed %v\n",
		st.Blocks, o.out, lastHeight, lastHash, st.FeedTip, st.Confirmed)
	if !st.Confirmed {
		return 1
	}
	return 0
}

// confirm reads the last block again (and up to 63 after it) and checks that
// the feed still serves the same hash there and that the next block links to it.
func (o *fetchOptions) confirm(pc *pacer, last uint64, hash string, st *fetchState) {
	for attempt := 0; attempt < 5; attempt++ {
		page, status, retryAfter, err := o.get(pc, last, o.limit, st)
		if err != nil || status != http.StatusOK {
			wait := nextBackoff(0, status == http.StatusTooManyRequests)
			if retryAfter > wait {
				wait = retryAfter
			}
			o.sleep(wait)
			continue
		}
		st.FeedTip = page.Tip
		if len(page.Blocks) == 0 {
			return
		}
		b0, err := decodeBlock(page.Blocks[0])
		if err != nil || b0.Height != last {
			return
		}
		st.FeedHashAt = b0.Hash
		st.Confirmed = b0.Hash == hash
		if len(page.Blocks) > 1 {
			if b1, err := decodeBlock(page.Blocks[1]); err == nil {
				links := b1.Height == last+1 && b1.PrevHash == hash
				st.FeedNextLinks = &links
				st.Confirmed = st.Confirmed && links
			}
		}
		return
	}
}

// get makes one paced request. status 0 means a network or decode error.
func (o *fetchOptions) get(pc *pacer, from uint64, limit int, st *fetchState) (*chainBlocksPage, int, time.Duration, error) {
	pc.wait()
	st.Requests++
	u := fmt.Sprintf("%s/chain/blocks?from=%d&limit=%d", o.baseURL, from, limit)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	req.Header.Set("User-Agent", o.userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, 0, 0, err
	}
	defer resp.Body.Close()
	retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), o.now())
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, resp.StatusCode, retryAfter, nil
	}
	var page chainBlocksPage
	dec := json.NewDecoder(io.LimitReader(resp.Body, 512<<20))
	if err := dec.Decode(&page); err != nil {
		return nil, 0, 0, fmt.Errorf("decode page: %w", err)
	}
	return &page, http.StatusOK, retryAfter, nil
}

// nextBackoff doubles the wait: from 60 s on a 429, from 10 s otherwise, at
// most 15 minutes.
func nextBackoff(cur time.Duration, rateLimited bool) time.Duration {
	if cur <= 0 {
		if rateLimited {
			return time.Minute
		}
		return 10 * time.Second
	}
	cur *= 2
	if cur > 15*time.Minute {
		cur = 15 * time.Minute
	}
	return cur
}

// parseRetryAfter reads a Retry-After header (seconds or an HTTP date), at
// most 30 minutes.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		d = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
	}
	if d < 0 {
		d = 0
	}
	if d > 30*time.Minute {
		d = 30 * time.Minute
	}
	return d
}

func (o *fetchOptions) writeState(st *fetchState, last uint64, hash string, start time.Time) {
	st.Last, st.LastHash = last, hash
	end := o.now()
	st.Finished, st.Seconds = end.UTC().Format(time.RFC3339), int64(end.Sub(start)/time.Second)
	data, _ := json.MarshalIndent(st, "", "  ")
	if err := os.WriteFile(o.state, append(data, '\n'), 0o644); err != nil {
		fmt.Fprintf(o.logw, "fetch: write state %s: %v\n", o.state, err)
	}
}

// resumePoint returns the next height to fetch and the hash it must link to.
// An existing non-empty file is cut back to its last complete line (a run
// stopped mid-write) and resumed after its last block, which must decode and
// hash correctly; its first block must be at from.
func resumePoint(path string, from uint64, prevHash string) (next uint64, prev string, resumed bool, err error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && fi.Size() == 0) {
		return from, prevHash, false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, "", false, err
	}
	defer f.Close()
	size := fi.Size()
	// The last newline, reading back in chunks.
	end := int64(-1)
	const chunk = 1 << 20
	for off := size; off > 0 && end < 0; {
		n := int64(chunk)
		if off < n {
			n = off
		}
		off -= n
		buf := make([]byte, n)
		if _, err := f.ReadAt(buf, off); err != nil {
			return 0, "", false, err
		}
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			end = off + int64(i) + 1
		}
	}
	if end < 0 {
		end = 0
	}
	if end != size {
		if err := f.Truncate(end); err != nil {
			return 0, "", false, err
		}
		if err := f.Sync(); err != nil {
			return 0, "", false, err
		}
	}
	if end == 0 {
		return from, prevHash, false, nil
	}
	first, err := readLineAt(f, 0, end)
	if err != nil {
		return 0, "", false, err
	}
	fb, err := decodeBlock(first)
	if err != nil {
		return 0, "", false, fmt.Errorf("%s: first line does not decode: %w", path, err)
	}
	if fb.Height != from {
		return 0, "", false, fmt.Errorf("%s starts at height %d, not -from %d", path, fb.Height, from)
	}
	// The last line: back from end-1 to the previous newline.
	start := end - 1
	for start > 0 {
		n := int64(chunk)
		if start < n {
			n = start
		}
		buf := make([]byte, n)
		if _, err := f.ReadAt(buf, start-n); err != nil {
			return 0, "", false, err
		}
		if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
			start = start - n + int64(i) + 1
			break
		}
		start -= n
	}
	last, err := readLineAt(f, start, end)
	if err != nil {
		return 0, "", false, err
	}
	lb, err := decodeBlock(last)
	if err != nil {
		return 0, "", false, fmt.Errorf("%s: last line does not decode: %w", path, err)
	}
	if chain.ComputeBlockHash(lb) != lb.Hash {
		return 0, "", false, fmt.Errorf("%s: last block %d does not hash to its hash", path, lb.Height)
	}
	return lb.Height + 1, lb.Hash, true, nil
}

// readLineAt returns the line that starts at off (without its newline), within [off, end).
func readLineAt(f *os.File, off, end int64) ([]byte, error) {
	var out []byte
	buf := make([]byte, 1<<20)
	for p := off; p < end; {
		n := int64(len(buf))
		if end-p < n {
			n = end - p
		}
		if _, err := f.ReadAt(buf[:n], p); err != nil {
			return nil, err
		}
		if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
			return append(out, buf[:i]...), nil
		}
		out = append(out, buf[:n]...)
		p += n
	}
	return out, nil
}
