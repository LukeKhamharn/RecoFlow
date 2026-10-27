package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
	"recoflow/api"
	"recoflow/internal/db"
)

const RankingVersion = "weighted-v1"

type Scored struct {
	ID    int64   `json:"id"`
	Score float64 `json:"score"`
}
type Result struct {
	Items           []Scored  `json:"items"`
	Source          string    `json:"source"`
	RankingVersion  string    `json:"ranking_version"`
	ProfileRevision int64     `json:"profile_revision"`
	Cached          bool      `json:"cached"`
	GeneratedAt     time.Time `json:"generated_at"`
}
type Server struct {
	DB           *pgxpool.Pool
	Cache        *redis.Client
	Ranker       api.RankerClient
	Secret       string
	Baseline     bool
	slots        chan struct{}
	computeSlots chan struct{}
	group        singleflight.Group
	Registry     *prometheus.Registry
	latency      *prometheus.HistogramVec
	outcomes     *prometheus.CounterVec
	cacheOps     *prometheus.CounterVec
	dependencies *prometheus.HistogramVec
	snapshotMu   sync.RWMutex
	popular      []db.Item
	snapshotTime time.Time
}

func New(p *pgxpool.Pool, cache *redis.Client, ranker api.RankerClient, secret string, baseline bool) *Server {
	s := &Server{DB: p, Cache: cache, Ranker: ranker, Secret: secret, Baseline: baseline, slots: make(chan struct{}, 64), computeSlots: make(chan struct{}, 64), Registry: prometheus.NewRegistry()}
	s.latency = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "reco_http_seconds", Help: "HTTP request duration", Buckets: []float64{.001, .005, .01, .025, .05, .1, .15, .3, 1}}, []string{"route", "status"})
	s.outcomes = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "reco_results_total", Help: "Recommendation source including fallback"}, []string{"source"})
	s.cacheOps = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "reco_cache_total", Help: "Cache lookups"}, []string{"result"})
	s.dependencies = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "reco_dependency_seconds", Help: "Dependency call latency", Buckets: prometheus.DefBuckets}, []string{"dependency"})
	s.Registry.MustRegister(s.latency, s.outcomes, s.cacheOps, s.dependencies, prometheus.NewGoCollector(), prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))
	return s
}
func Token(secret, user string, expires int64) string {
	body := user + "." + strconv.FormatInt(expires, 10)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return body + "." + hex.EncodeToString(m.Sum(nil))
}
func VerifyToken(secret, token string, now time.Time) (string, bool) {
	p := strings.Split(token, ".")
	if len(p) != 3 || !strings.HasPrefix(p[0], "u_") || len(p[0]) > 40 {
		return "", false
	}
	expiration, e := strconv.ParseInt(p[1], 10, 64)
	if e != nil || expiration <= now.Unix() {
		return "", false
	}
	expected := Token(secret, p[0], expiration)
	return p[0], hmac.Equal([]byte(expected), []byte(token))
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (w *recorder) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, msg string) {
	write(w, status, map[string]string{"error": msg})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		return e
	}
	var extra any
	if e := d.Decode(&extra); e != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { write(w, 200, map[string]string{"status": "alive"}) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if s.DB.Ping(ctx) != nil {
			fail(w, 503, "database unavailable")
			return
		}
		write(w, 200, map[string]string{"status": "ready"})
	})
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.Registry, promhttp.HandlerOpts{}))
	routes := map[string]func(http.ResponseWriter, *http.Request, string){"GET /v1/recommendations": s.recommendations, "POST /v1/events": s.events, "PUT /v1/preferences": s.preferences}
	for route, fn := range routes {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			begin := time.Now()
			rw := &recorder{ResponseWriter: w, status: 200}
			defer func() { s.latency.WithLabelValues(route, strconv.Itoa(rw.status)).Observe(time.Since(begin).Seconds()) }()
			header := r.Header.Get("Authorization")
			if !strings.HasPrefix(header, "Bearer ") {
				fail(rw, 401, "bearer token required")
				return
			}
			user, ok := VerifyToken(s.Secret, strings.TrimPrefix(header, "Bearer "), time.Now())
			if !ok {
				fail(rw, 401, "invalid or expired token")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 150*time.Millisecond)
			defer cancel()
			fn(rw, r.WithContext(ctx), user)
		})
	}
	return mux
}
func (s *Server) recommendations(w http.ResponseWriter, r *http.Request, user string) {
	limit := 20
	if value := r.URL.Query().Get("limit"); value != "" {
		n, e := strconv.Atoi(value)
		if e != nil || n < 1 || n > 50 {
			fail(w, 400, "limit must be 1..50")
			return
		}
		limit = n
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		fail(w, 503, "overloaded")
		return
	}
	begin := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Millisecond)
	profile, e := db.ProfileFor(ctx, s.DB, user)
	cancel()
	s.dependencies.WithLabelValues("profile_db").Observe(time.Since(begin).Seconds())
	if e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			fail(w, 404, "user not found")
			return
		}
		// A generic fallback cannot honor user-specific dismissals. Fail closed rather
		// than returning content we cannot verify against this user's current profile.
		log.Printf("profile lookup failed: %v", e)
		fail(w, 503, "profile unavailable")
		return
	}
	key := fmt.Sprintf("reco:%s:%d:%s:%d", user, profile.Revision, RankingVersion, limit)
	if !s.Baseline && s.Cache != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Millisecond)
		raw, e := s.Cache.Get(ctx, key).Bytes()
		cancel()
		if e == nil {
			var out Result
			if json.Unmarshal(raw, &out) == nil && out.RankingVersion == RankingVersion && out.ProfileRevision == profile.Revision {
				out.Cached = true
				s.cacheOps.WithLabelValues("hit").Inc()
				s.respond(w, out)
				return
			}
		}
		if e != nil && !errors.Is(e, redis.Nil) {
			s.cacheOps.WithLabelValues("error").Inc()
		} else {
			s.cacheOps.WithLabelValues("miss").Inc()
		}
	}
	if s.Baseline {
		out, e := s.compute(r.Context(), profile, limit)
		if e != nil {
			fail(w, 503, "recommendations unavailable")
			return
		}
		s.respond(w, out)
		return
	}
	// The shared fill has its own bounded lifetime. One disconnected waiter must
	// not cancel work needed by other waiters. The cache key includes revision.
	ch := s.group.DoChan(key, func() (any, error) {
		select {
		case s.computeSlots <- struct{}{}:
			defer func() { <-s.computeSlots }()
		default:
			return Result{}, errors.New("compute capacity exhausted")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		out, e := s.compute(ctx, profile, limit)
		if e == nil && out.Source == "personalized" && s.Cache != nil {
			raw, _ := json.Marshal(out)
			cc, done := context.WithTimeout(ctx, 8*time.Millisecond)
			hash := sha256.Sum256([]byte(key))
			ttl := time.Duration(12+int(hash[0])%7) * time.Second
			s.Cache.Set(cc, key, raw, ttl)
			done()
		}
		return out, e
	})
	select {
	case <-r.Context().Done():
		fail(w, 504, "recommendation deadline exceeded")
	case v := <-ch:
		if v.Err != nil {
			fail(w, 503, "recommendations unavailable")
			return
		}
		s.respond(w, v.Val.(Result))
	}
}
func (s *Server) respond(w http.ResponseWriter, out Result) {
	s.outcomes.WithLabelValues(out.Source).Inc()
	write(w, 200, out)
}
func preferred(p db.Profile) []int32 {
	out := append([]int32(nil), p.Preferences...)
	if len(out) > 0 {
		return out
	}
	type pair struct {
		cat   int32
		score float64
	}
	var pairs []pair
	for k, v := range p.Affinities {
		c, e := strconv.Atoi(k)
		if e == nil && c >= 1 && c <= 20 {
			pairs = append(pairs, pair{int32(c), v})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].score == pairs[j].score {
			return pairs[i].cat < pairs[j].cat
		}
		return pairs[i].score > pairs[j].score
	})
	for i := 0; i < len(pairs) && i < 3; i++ {
		if pairs[i].score > 0 {
			out = append(out, pairs[i].cat)
		}
	}
	return out
}
func affinity(p db.Profile, category int32) float64 {
	v := .5 + math.Tanh(p.Affinities[strconv.Itoa(int(category))]/10)/2
	for _, c := range p.Preferences {
		if c == category {
			v = math.Max(v, .9)
		}
	}
	return v
}
func (s *Server) compute(ctx context.Context, p db.Profile, limit int) (Result, error) {
	out := Result{Items: []Scored{}, Source: "personalized", RankingVersion: RankingVersion, ProfileRevision: p.Revision, GeneratedAt: time.Now().UTC()}
	var batches [3][]db.Item
	var e error
	categories := preferred(p)
	kinds := []string{"preferred", "popular", "recent"}
	start := time.Now()
	if s.Baseline {
		for i, k := range kinds {
			batches[i], e = db.Candidates(ctx, s.DB, k, categories)
			if e != nil {
				break
			}
		}
	} else {
		group, gctx := errgroup.WithContext(ctx)
		for i, k := range kinds {
			group.Go(func() error { var err error; batches[i], err = db.Candidates(gctx, s.DB, k, categories); return err })
		}
		e = group.Wait()
	}
	s.dependencies.WithLabelValues("candidate_db").Observe(time.Since(start).Seconds())
	if e != nil {
		s.snapshotMu.RLock()
		fresh := time.Since(s.snapshotTime) < 2*time.Minute
		cached := append([]db.Item(nil), s.popular...)
		s.snapshotMu.RUnlock()
		if !fresh || len(cached) == 0 {
			return out, e
		}
		batches = [3][]db.Item{cached, nil, nil}
		out.Source = "fallback_candidates"
	}
	denied := map[int64]bool{}
	for _, id := range p.Dismissed {
		denied[id] = true
	}
	seen := map[int64]bool{}
	var candidates []*api.Candidate
	for _, batch := range batches {
		for _, i := range batch {
			if !seen[i.ID] && !denied[i.ID] {
				seen[i.ID] = true
				candidates = append(candidates, &api.Candidate{Id: i.ID, Category: i.Category, Popularity: i.Popularity, Quality: i.Quality, PublishedUnix: i.Published.Unix(), Affinity: affinity(p, i.Category)})
			}
		}
	}
	if len(candidates) == 0 {
		return out, nil
	}
	start = time.Now()
	rankctx, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	ranked, rankerr := s.Ranker.Rank(rankctx, &api.RankRequest{Candidates: candidates, Limit: int32(limit), NowUnix: time.Now().Unix()})
	cancel()
	s.dependencies.WithLabelValues("ranker").Observe(time.Since(start).Seconds())
	valid := rankerr == nil && ranked.Version == RankingVersion && len(ranked.Items) <= limit
	if valid {
		ids := map[int64]bool{}
		for _, i := range ranked.Items {
			if !seen[i.Id] || ids[i.Id] || math.IsNaN(i.Score) || math.IsInf(i.Score, 0) {
				valid = false
				break
			}
			ids[i.Id] = true
		}
	}
	if valid {
		for _, i := range ranked.Items {
			out.Items = append(out.Items, Scored{i.Id, i.Score})
		}
		return out, nil
	}
	out.Source = "fallback_ranker"
	out.RankingVersion = "popularity-v1"
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Popularity == candidates[j].Popularity {
			return candidates[i].Id < candidates[j].Id
		}
		return candidates[i].Popularity > candidates[j].Popularity
	})
	for i, c := range candidates {
		if i >= limit {
			break
		}
		out.Items = append(out.Items, Scored{c.Id, c.Popularity})
	}
	return out, nil
}
func (s *Server) Warm(ctx context.Context) {
	refresh := func() {
		cc, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		items, e := db.Candidates(cc, s.DB, "popular", nil)
		if e == nil {
			s.snapshotMu.Lock()
			s.popular = items
			s.snapshotTime = time.Now()
			s.snapshotMu.Unlock()
		}
	}
	refresh()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}
func (s *Server) events(w http.ResponseWriter, r *http.Request, user string) {
	var event db.Event
	if e := decode(w, r, &event); e != nil {
		fail(w, 400, "invalid event JSON")
		return
	}
	if len(event.ID) < 1 || len(event.ID) > 128 || event.ItemID < 1 {
		fail(w, 400, "event_id (1..128 characters) and item_id required")
		return
	}
	switch event.Kind {
	case "view", "click", "like", "dismiss":
	default:
		fail(w, 400, "invalid event kind")
		return
	}
	created, e := db.InsertEvent(r.Context(), s.DB, user, event)
	if errors.Is(e, db.ErrConflict) {
		fail(w, 409, e.Error())
		return
	}
	var pgerr *pgconn.PgError
	if errors.As(e, &pgerr) && pgerr.Code == "23503" {
		fail(w, 400, "unknown user or item")
		return
	}
	if e != nil {
		log.Printf("event insert: %v", e)
		fail(w, 503, "outcome unknown; retry with the same event_id")
		return
	}
	write(w, 202, map[string]any{"accepted": true, "duplicate": !created, "event_id": event.ID})
}
func (s *Server) preferences(w http.ResponseWriter, r *http.Request, user string) {
	var body struct {
		Categories []int32 `json:"categories"`
	}
	if e := decode(w, r, &body); e != nil {
		fail(w, 400, "invalid preference JSON")
		return
	}
	if len(body.Categories) > 5 {
		fail(w, 400, "at most 5 categories")
		return
	}
	seen := map[int32]bool{}
	for _, c := range body.Categories {
		if c < 1 || c > 20 || seen[c] {
			fail(w, 400, "categories must be unique integers 1..20")
			return
		}
		seen[c] = true
	}
	if body.Categories == nil {
		body.Categories = []int32{}
	}
	revision, e := db.PutPreferences(r.Context(), s.DB, user, body.Categories)
	if errors.Is(e, pgx.ErrNoRows) {
		fail(w, 404, "unknown user")
		return
	}
	if e != nil {
		fail(w, 503, "preference update unavailable")
		return
	}
	write(w, 200, map[string]int64{"revision": revision})
}
