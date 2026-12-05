// Package profiles ingests sampled CPU profiles sent by SDKs with a transaction (envelope "profile"
// items, sample format version 1), stores them compressed, and turns them into flame graphs and
// per-function time.
package profiles

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/crypto"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/queue"
)

// JobKind stores a profile.
const JobKind = "profiles.store"

const (
	MaxSize        = 20 << 20 // one profile item, as sent
	maxFrames      = 20_000
	maxStacks      = 50_000
	maxSamples     = 100_000
	maxDepth       = 512
	maxDuration    = 10 * time.Minute
	maxSampleGapNs = int64(100 * time.Millisecond) // a sample counts for at most this long
	maxTreeNodes   = 20_000
	maxFunctions   = 200 // per profile, rolled up per day
)

// Frame is one function in a stack.
type Frame struct {
	Function string `json:"function,omitempty"`
	Module   string `json:"module,omitempty"`
	Filename string `json:"filename,omitempty"`
	AbsPath  string `json:"abs_path,omitempty"`
	Lineno   int    `json:"lineno,omitempty"`
	InApp    *bool  `json:"in_app,omitempty"`
}

// Sample is one stack seen at a time.
type Sample struct {
	StackID   int    `json:"stack_id"`
	ThreadID  string `json:"thread_id"`
	ElapsedNs int64  `json:"elapsed_since_start_ns"`
}

// Profile is a cleaned profile.
type Profile struct {
	ID              uuid.UUID `json:"id"`
	TransactionID   string    `json:"transaction_id"`
	TransactionName string    `json:"transaction_name"`
	TraceID         string    `json:"trace_id"`
	ActiveThread    string    `json:"active_thread_id"`
	Platform        string    `json:"platform"`
	Release         string    `json:"release"`
	Environment     string    `json:"environment"`
	Start           time.Time `json:"start"`
	DurationNs      int64     `json:"duration_ns"`
	Frames          []Frame   `json:"frames"`
	Stacks          [][]int   `json:"stacks"`
	Samples         []Sample  `json:"samples"`
}

func str(v any, n int) string {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case float64:
		s = strconv.FormatInt(int64(x), 10)
	}
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

func num(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

// Parse reads and validates a "profile" item. Profiles without samples are rejected.
func Parse(payload []byte, now time.Time) (*Profile, error) {
	if len(payload) > MaxSize {
		return nil, errors.New("profile too large")
	}
	var raw struct {
		EventID      string           `json:"event_id"`
		Platform     string           `json:"platform"`
		Release      string           `json:"release"`
		Environment  string           `json:"environment"`
		Timestamp    any              `json:"timestamp"`
		Transaction  map[string]any   `json:"transaction"`
		Transactions []map[string]any `json:"transactions"`
		Profile      struct {
			Samples []struct {
				StackID   int `json:"stack_id"`
				ThreadID  any `json:"thread_id"`
				ElapsedNs any `json:"elapsed_since_start_ns"`
			} `json:"samples"`
			Stacks [][]int `json:"stacks"`
			Frames []Frame `json:"frames"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(payload, &raw); err != nil {
		return nil, errors.New("invalid profile JSON")
	}
	pr := raw.Profile
	if len(pr.Samples) < 2 || len(pr.Samples) > maxSamples || len(pr.Frames) == 0 || len(pr.Frames) > maxFrames || len(pr.Stacks) == 0 || len(pr.Stacks) > maxStacks {
		return nil, errors.New("profile without usable samples")
	}
	p := &Profile{ID: uuid.New(), Platform: str(raw.Platform, 32), Release: str(raw.Release, 250), Environment: str(raw.Environment, 64)}
	if id, err := uuid.Parse(raw.EventID); err == nil {
		p.ID = id
	}
	tx := raw.Transaction
	if tx == nil && len(raw.Transactions) > 0 {
		tx = raw.Transactions[0]
	}
	if tx != nil {
		p.TransactionID = strings.ReplaceAll(str(tx["id"], 36), "-", "")
		p.TransactionName = str(tx["name"], 200)
		p.TraceID = str(tx["trace_id"], 32)
		p.ActiveThread = str(tx["active_thread_id"], 64)
	}
	if p.Environment == "" {
		p.Environment = "production"
	}
	switch t := raw.Timestamp.(type) {
	case string:
		p.Start, _ = time.Parse(time.RFC3339Nano, t)
	case float64:
		p.Start = time.Unix(0, int64(t*1e9))
	}
	p.Start = p.Start.UTC()
	if p.Start.IsZero() || p.Start.After(now.Add(time.Hour)) || p.Start.Before(now.Add(-30*24*time.Hour)) {
		p.Start = now
	}
	for _, f := range pr.Frames {
		f.Function, f.Module, f.Filename, f.AbsPath = str(f.Function, 300), str(f.Module, 300), str(f.Filename, 500), str(f.AbsPath, 500)
		p.Frames = append(p.Frames, f)
	}
	for _, st := range pr.Stacks {
		if len(st) > maxDepth {
			st = st[:maxDepth]
		}
		clean := make([]int, 0, len(st))
		for _, fi := range st {
			if fi >= 0 && fi < len(p.Frames) {
				clean = append(clean, fi)
			}
		}
		p.Stacks = append(p.Stacks, clean)
	}
	for _, s := range pr.Samples {
		if s.StackID < 0 || s.StackID >= len(p.Stacks) {
			continue
		}
		el := num(s.ElapsedNs)
		if el < 0 || el > int64(maxDuration) {
			continue
		}
		p.Samples = append(p.Samples, Sample{StackID: s.StackID, ThreadID: str(s.ThreadID, 64), ElapsedNs: el})
	}
	sort.SliceStable(p.Samples, func(i, j int) bool { return p.Samples[i].ElapsedNs < p.Samples[j].ElapsedNs })
	if len(p.Samples) < 2 {
		return nil, errors.New("profile without usable samples")
	}
	p.DurationNs = p.Samples[len(p.Samples)-1].ElapsedNs - p.Samples[0].ElapsedNs
	return p, nil
}

// thread returns the samples of the transaction's thread (all samples when it isn't known), each with the
// time it stands for (until the next sample of that thread, capped).
func (p *Profile) thread() []weighted {
	thread := p.ActiveThread
	if thread == "" {
		counts := map[string]int{}
		for _, s := range p.Samples {
			counts[s.ThreadID]++
		}
		best := -1
		for t, c := range counts {
			if c > best || (c == best && t < thread) {
				thread, best = t, c
			}
		}
	}
	var ss []Sample
	for _, s := range p.Samples {
		if s.ThreadID == thread {
			ss = append(ss, s)
		}
	}
	if len(ss) == 0 {
		ss = p.Samples
	}
	// typical interval, for the last sample
	var gaps []int64
	for i := 1; i < len(ss) && i < 200; i++ {
		gaps = append(gaps, ss[i].ElapsedNs-ss[i-1].ElapsedNs)
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	typical := int64(10 * time.Millisecond)
	if len(gaps) > 0 && gaps[len(gaps)/2] > 0 {
		typical = gaps[len(gaps)/2]
	}
	out := make([]weighted, 0, len(ss))
	for i, s := range ss {
		w := typical
		if i+1 < len(ss) {
			w = ss[i+1].ElapsedNs - s.ElapsedNs
		}
		if w > maxSampleGapNs {
			w = maxSampleGapNs
		}
		if w < 0 {
			w = 0
		}
		out = append(out, weighted{stack: p.Stacks[s.StackID], ns: w})
	}
	return out
}

type weighted struct {
	stack []int // leaf first
	ns    int64
}

// Node is a flame graph node: a function called along one path, with its time.
type Node struct {
	Name     string  `json:"name"`
	Package  string  `json:"package,omitempty"`
	Line     int     `json:"line,omitempty"`
	InApp    bool    `json:"inApp,omitempty"`
	TotalMs  float64 `json:"totalMs"`
	SelfMs   float64 `json:"selfMs"`
	Children []*Node `json:"children,omitempty"`
	index    map[string]*Node
}

func (f Frame) name() string {
	if f.Function != "" {
		return f.Function
	}
	return "<unknown>"
}

func (f Frame) pkg() string {
	if f.Module != "" {
		return f.Module
	}
	if f.Filename != "" {
		return f.Filename
	}
	return f.AbsPath
}

func (f Frame) inApp() bool {
	if f.InApp != nil {
		return *f.InApp
	}
	p := f.AbsPath + f.Filename
	return p != "" && !strings.Contains(p, "site-packages") && !strings.Contains(p, "node_modules") && !strings.HasPrefix(p, "node:") &&
		!strings.Contains(p, "/lib/python")
}

// Tree builds the flame graph of the transaction's thread, root first.
func (p *Profile) Tree() *Node {
	root := &Node{Name: "root", index: map[string]*Node{}}
	nodes := 1
	for _, s := range p.thread() {
		ms := float64(s.ns) / 1e6
		root.TotalMs += ms
		cur := root
		for i := len(s.stack) - 1; i >= 0; i-- { // stacks are leaf first
			f := p.Frames[s.stack[i]]
			key := f.name() + "\x00" + f.pkg()
			child := cur.index[key]
			if child == nil {
				if nodes >= maxTreeNodes {
					break
				}
				nodes++
				child = &Node{Name: f.name(), Package: f.pkg(), Line: f.Lineno, InApp: f.inApp(), index: map[string]*Node{}}
				cur.index[key] = child
				cur.Children = append(cur.Children, child)
			}
			child.TotalMs += ms
			cur = child
		}
		cur.SelfMs += ms
	}
	var sortTree func(n *Node)
	sortTree = func(n *Node) {
		sort.Slice(n.Children, func(i, j int) bool { return n.Children[i].TotalMs > n.Children[j].TotalMs })
		for _, c := range n.Children {
			sortTree(c)
		}
	}
	sortTree(root)
	return root
}

// FunctionTime is one function's time in a profile.
type FunctionTime struct {
	Function, Package string
	InApp             bool
	SelfMs, TotalMs   float64
}

// Functions adds up each function's own time and total time (counted once per sample, even if recursive).
func (p *Profile) Functions() []FunctionTime {
	type key struct{ fn, pkg string }
	acc := map[key]*FunctionTime{}
	for _, s := range p.thread() {
		ms := float64(s.ns) / 1e6
		seen := map[key]bool{}
		for i, fi := range s.stack {
			f := p.Frames[fi]
			k := key{f.name(), f.pkg()}
			ft := acc[k]
			if ft == nil {
				ft = &FunctionTime{Function: k.fn, Package: k.pkg, InApp: f.inApp()}
				acc[k] = ft
			}
			if i == 0 {
				ft.SelfMs += ms
			}
			if !seen[k] {
				ft.TotalMs += ms
				seen[k] = true
			}
		}
	}
	out := make([]FunctionTime, 0, len(acc))
	for _, f := range acc {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SelfMs > out[j].SelfMs })
	if len(out) > maxFunctions {
		out = out[:maxFunctions]
	}
	return out
}

// Job is the queued profile.
type Job struct {
	OrgID     uuid.UUID `json:"org_id"`
	ProjectID uuid.UUID `json:"project_id"`
	Profile   *Profile  `json:"profile"`
}

// Enqueue queues a profile for storage.
func Enqueue(ctx context.Context, d *db.DB, org, project uuid.UUID, p *Profile) error {
	_, err := queue.Enqueue(ctx, d.Pool, JobKind, Job{OrgID: org, ProjectID: project, Profile: p}, time.Time{})
	return err
}

// Encode compresses a profile for storage.
func Encode(p *Profile) ([]byte, error) {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	if err := json.NewEncoder(z).Encode(p); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Decode reads a stored profile.
func Decode(data []byte) (*Profile, error) {
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(z, 200<<20))
	if err != nil {
		return nil, err
	}
	var p Profile
	return &p, json.Unmarshal(raw, &p)
}

// Store is the queue handler.
func Store(d *db.DB, keys *crypto.Keyring) queue.Handler {
	return func(ctx context.Context, j queue.Job) error {
		var job Job
		if err := json.Unmarshal(j.Payload, &job); err != nil {
			return err
		}
		p := job.Profile
		if p == nil || len(p.Samples) == 0 {
			return nil
		}
		data, err := Encode(p)
		if err != nil {
			return err
		}
		sealed := false
		if keys != nil {
			if data, err = keys.Seal(ctx, job.OrgID, data, p.ID[:]); err != nil {
				return err
			}
			sealed = true
		}
		var txID *uuid.UUID
		if id, err := uuid.Parse(p.TransactionID); err == nil {
			txID = &id
		}
		fns := p.Functions()
		durationMs := float64(p.DurationNs) / 1e6
		return d.InScope(ctx, db.Scope{OrgID: job.OrgID}, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `INSERT INTO profiles (id, org_id, project_id, transaction_id, transaction_name, trace_id, started_at,
				duration_ms, samples, platform, release, environment, sealed, data)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) ON CONFLICT DO NOTHING`,
				p.ID, job.OrgID, job.ProjectID, txID, p.TransactionName, p.TraceID, p.Start, durationMs, len(p.Samples),
				p.Platform, p.Release, p.Environment, sealed, data)
			if err != nil || tag.RowsAffected() == 0 || len(fns) == 0 {
				return err // a resent profile is not counted twice
			}
			names, pkgs := make([]string, len(fns)), make([]string, len(fns))
			inApp := make([]bool, len(fns))
			self, total := make([]float64, len(fns)), make([]float64, len(fns))
			for i, f := range fns {
				names[i], pkgs[i], inApp[i], self[i], total[i] = f.Function, f.Package, f.InApp, f.SelfMs, f.TotalMs
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO profile_functions_daily AS f (org_id, project_id, transaction, function, package, day, in_app, self_ms, total_ms,
					profiles, worst_profile, worst_ms)
				SELECT $1, $2, $3, u.fn, u.pkg, $4, u.app, u.self, u.total, 1, $5, u.self
				FROM unnest($6::text[], $7::text[], $8::bool[], $9::float8[], $10::float8[]) AS u(fn, pkg, app, self, total)
				ON CONFLICT (project_id, transaction, function, package, day) DO UPDATE SET
					self_ms = f.self_ms + EXCLUDED.self_ms, total_ms = f.total_ms + EXCLUDED.total_ms, profiles = f.profiles + 1,
					worst_profile = CASE WHEN EXCLUDED.worst_ms > f.worst_ms THEN EXCLUDED.worst_profile ELSE f.worst_profile END,
					worst_ms = GREATEST(f.worst_ms, EXCLUDED.worst_ms)`,
				job.OrgID, job.ProjectID, p.TransactionName, p.Start.UTC().Truncate(24*time.Hour), p.ID, names, pkgs, inApp, self, total)
			return err
		})
	}
}
