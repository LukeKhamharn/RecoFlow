package db

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var Schema string

type Profile struct {
	User        string
	Preferences []int32
	Affinities  map[string]float64
	Dismissed   []int64
	Revision    int64
}
type Item struct {
	ID         int64     `json:"id"`
	Category   int32     `json:"category"`
	Popularity float64   `json:"popularity"`
	Quality    float64   `json:"quality"`
	Published  time.Time `json:"published_at"`
}
type Event struct {
	ID     string `json:"event_id"`
	ItemID int64  `json:"item_id"`
	Kind   string `json:"kind"`
}

var ErrConflict = errors.New("event ID already used for a different payload")

func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	c, e := pgxpool.ParseConfig(url)
	if e != nil {
		return nil, e
	}
	c.MaxConns = 16
	c.MinConns = 1
	c.ConnConfig.ConnectTimeout = 3 * time.Second
	p, e := pgxpool.NewWithConfig(ctx, c)
	if e != nil {
		return nil, e
	}
	if e = p.Ping(ctx); e != nil {
		p.Close()
		return nil, e
	}
	return p, nil
}
func ProfileFor(ctx context.Context, p *pgxpool.Pool, user string) (Profile, error) {
	r := Profile{User: user}
	var raw []byte
	e := p.QueryRow(ctx, "SELECT preferences,affinities,dismissed,revision FROM profiles WHERE user_id=$1", user).Scan(&r.Preferences, &raw, &r.Dismissed, &r.Revision)
	if e == nil {
		e = json.Unmarshal(raw, &r.Affinities)
	}
	return r, e
}
func Candidates(ctx context.Context, p *pgxpool.Pool, kind string, categories []int32) ([]Item, error) {
	q := "SELECT id,category,popularity,quality,published_at FROM items ORDER BY popularity DESC,id LIMIT 80"
	var args []any
	switch kind {
	case "preferred":
		q = "SELECT id,category,popularity,quality,published_at FROM items WHERE category=ANY($1) ORDER BY popularity DESC,id LIMIT 140"
		args = []any{categories}
	case "recent":
		q = "SELECT id,category,popularity,quality,published_at FROM items ORDER BY published_at DESC,id LIMIT 80"
	}
	rows, e := p.Query(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var i Item
		if e = rows.Scan(&i.ID, &i.Category, &i.Popularity, &i.Quality, &i.Published); e != nil {
			return nil, e
		}
		out = append(out, i)
	}
	return out, rows.Err()
}
func PutPreferences(ctx context.Context, p *pgxpool.Pool, user string, categories []int32) (int64, error) {
	var revision int64
	e := p.QueryRow(ctx, "UPDATE profiles SET preferences=$2,revision=revision+1 WHERE user_id=$1 RETURNING revision", user, categories).Scan(&revision)
	return revision, e
}
func InsertEvent(ctx context.Context, p *pgxpool.Pool, user string, event Event) (bool, error) {
	tag, e := p.Exec(ctx, "INSERT INTO events(event_id,user_id,item_id,kind) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", event.ID, user, event.ItemID, event.Kind)
	if e != nil {
		return false, e
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	var oldUser, oldKind string
	var oldItem int64
	e = p.QueryRow(ctx, "SELECT user_id,item_id,kind FROM events WHERE event_id=$1", event.ID).Scan(&oldUser, &oldItem, &oldKind)
	if e != nil {
		return false, e
	}
	if oldUser != user || oldItem != event.ItemID || oldKind != event.Kind {
		return false, ErrConflict
	}
	return false, nil
}

// Feature mutation and event completion commit atomically. A killed worker's
// transaction rolls back, so another worker can safely process the event.
func ProcessOne(ctx context.Context, p *pgxpool.Pool) (bool, error) {
	tx, e := p.Begin(ctx)
	if e != nil {
		return false, e
	}
	defer tx.Rollback(context.Background())
	var id, user, kind string
	var item int64
	e = tx.QueryRow(ctx, "SELECT event_id,user_id,item_id,kind FROM events WHERE processed_at IS NULL ORDER BY created_at,event_id FOR UPDATE SKIP LOCKED LIMIT 1").Scan(&id, &user, &item, &kind)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	var raw []byte
	var dismissed []int64
	e = tx.QueryRow(ctx, "SELECT affinities,dismissed FROM profiles WHERE user_id=$1 FOR UPDATE", user).Scan(&raw, &dismissed)
	if e != nil {
		return false, e
	}
	var category int32
	if e = tx.QueryRow(ctx, "SELECT category FROM items WHERE id=$1", item).Scan(&category); e != nil {
		return false, e
	}
	affinities := map[string]float64{}
	if e = json.Unmarshal(raw, &affinities); e != nil {
		return false, e
	}
	weight := map[string]float64{"view": .1, "click": 1, "like": 3, "dismiss": -2}[kind]
	k := strconv.Itoa(int(category))
	affinities[k] += weight
	if affinities[k] > 100 {
		affinities[k] = 100
	}
	if affinities[k] < -100 {
		affinities[k] = -100
	}
	if kind == "dismiss" {
		exists := false
		for _, v := range dismissed {
			exists = exists || v == item
		}
		if !exists {
			dismissed = append(dismissed, item)
		}
		if len(dismissed) > 200 {
			dismissed = dismissed[len(dismissed)-200:]
		}
	}
	raw, e = json.Marshal(affinities)
	if e != nil {
		return false, e
	}
	if _, e = tx.Exec(ctx, "UPDATE profiles SET affinities=$2::jsonb,dismissed=$3,revision=revision+1 WHERE user_id=$1", user, string(raw), dismissed); e != nil {
		return false, e
	}
	if _, e = tx.Exec(ctx, "UPDATE items SET popularity=GREATEST(0,popularity+$2) WHERE id=$1", item, weight); e != nil {
		return false, e
	}
	if _, e = tx.Exec(ctx, "UPDATE events SET processed_at=clock_timestamp() WHERE event_id=$1", id); e != nil {
		return false, e
	}
	return true, tx.Commit(ctx)
}
func Seed(ctx context.Context, p *pgxpool.Pool, items, users int) error {
	if items < 100 || users < 1 {
		return fmt.Errorf("need at least 100 items and one user")
	}
	tx, e := p.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(context.Background())
	if _, e = tx.Exec(ctx, Schema); e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `INSERT INTO items SELECT n,1+(n%20),'Content '||n,((n*17)%100)::float8/100,((n*71)%1000)::float8, TIMESTAMPTZ '2026-01-01 00:00:00+00'-(n%365)*INTERVAL '1 day' FROM generate_series(1,$1::integer) n ON CONFLICT DO NOTHING`, items)
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `INSERT INTO profiles(user_id,preferences) SELECT 'u_'||lpad(n::text,6,'0'),ARRAY[1+(n%20),1+((n+7)%20)] FROM generate_series(1,$1::integer) n ON CONFLICT DO NOTHING`, users)
	if e != nil {
		return e
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	_, e = p.Exec(ctx, "ANALYZE items; ANALYZE profiles")
	return e
}
