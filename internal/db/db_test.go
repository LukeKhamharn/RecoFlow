package db

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

// Uses a dedicated test database only. The caller supplies TEST_DATABASE_URL.
func TestEventTransactions(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to a dedicated PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, e := Open(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	if e = Seed(ctx, p, 500, 10); e != nil {
		t.Fatal(e)
	}
	user := fmt.Sprintf("u_test_%d", time.Now().UnixNano())
	if _, e = p.Exec(ctx, "INSERT INTO profiles(user_id) VALUES($1)", user); e != nil {
		t.Fatal(e)
	}
	defer p.Exec(context.Background(), "DELETE FROM events WHERE user_id=$1", user)
	for i := 0; i < 40; i++ {
		ev := Event{ID: fmt.Sprintf("%s_%d", user, i), ItemID: 1, Kind: "like"}
		if created, e := InsertEvent(ctx, p, user, ev); e != nil || !created {
			t.Fatalf("insert %v %v", created, e)
		}
		if created, e := InsertEvent(ctx, p, user, ev); e != nil || created {
			t.Fatalf("duplicate %v %v", created, e)
		}
		ev.Kind = "view"
		if _, e := InsertEvent(ctx, p, user, ev); e != ErrConflict {
			t.Fatalf("payload reuse not rejected: %v", e)
		}
	}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				ok, e := ProcessOne(ctx, p)
				if e != nil {
					t.Error(e)
					return
				}
				if !ok {
					return
				}
			}
		}()
	}
	wg.Wait()
	profile, e := ProfileFor(ctx, p, user)
	if e != nil {
		t.Fatal(e)
	}
	if profile.Revision != 40 {
		t.Fatalf("duplicate or missing processing: revision=%d", profile.Revision)
	}
	var pending int
	if e = p.QueryRow(ctx, "SELECT count(*) FROM events WHERE user_id=$1 AND processed_at IS NULL", user).Scan(&pending); e != nil || pending != 0 {
		t.Fatalf("pending=%d err=%v", pending, e)
	}
}
