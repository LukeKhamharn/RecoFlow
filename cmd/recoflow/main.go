package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"recoflow/api"
	"recoflow/internal/db"
	"recoflow/internal/server"
	"strings"
	"syscall"
	"time"
)

func env(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}
func main() {
	if e := run(); e != nil {
		log.Fatal(e)
	}
}
func run() error {
	if len(os.Args) < 2 {
		return fmt.Errorf("usage: recoflow api | worker | seed | token")
	}
	mode := os.Args[1]
	flags := flag.NewFlagSet(mode, flag.ExitOnError)
	user := flags.String("user", "u_000001", "token user")
	items := flags.Int("items", 100000, "seed items")
	users := flags.Int("users", 10000, "seed users")
	flags.Parse(os.Args[2:])
	secret := os.Getenv("AUTH_SECRET")
	if mode == "token" {
		if len(secret) < 32 {
			return fmt.Errorf("AUTH_SECRET must be at least 32 characters")
		}
		fmt.Println(server.Token(secret, *user, time.Now().Add(24*time.Hour).Unix()))
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		if host := os.Getenv("DB_HOST"); host != "" {
			u := &url.URL{Scheme: "postgres", Host: host + ":5432", Path: "/reco", User: url.UserPassword(env("DB_USER", "reco"), os.Getenv("DB_PASSWORD"))}
			query := url.Values{"sslmode": []string{"verify-full"}}
			if root := os.Getenv("DB_SSLROOTCERT"); root != "" {
				query.Set("sslrootcert", root)
			}
			u.RawQuery = query.Encode()
			databaseURL = u.String()
		} else {
			databaseURL = "postgres://reco:reco_local@127.0.0.1:5432/reco?sslmode=disable"
		}
	}
	p, e := db.Open(ctx, databaseURL)
	if e != nil {
		return e
	}
	defer p.Close()
	if mode == "seed" {
		if e = db.Seed(ctx, p, *items, *users); e != nil {
			return e
		}
		log.Printf("seeded %d items and %d synthetic users", *items, *users)
		return nil
	}
	if mode == "worker" {
		for ctx.Err() == nil {
			cc, cancel := context.WithTimeout(ctx, 2*time.Second)
			ok, e := db.ProcessOne(cc, p)
			cancel()
			if e != nil {
				log.Printf("worker transaction: %v", e)
			}
			if !ok || e != nil {
				select {
				case <-ctx.Done():
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
		return nil
	}
	if mode != "api" {
		return fmt.Errorf("unknown mode %s", mode)
	}
	if len(secret) < 32 {
		return fmt.Errorf("AUTH_SECRET must be at least 32 characters")
	}
	redisOptions := &redis.Options{Addr: env("REDIS_ADDR", "127.0.0.1:6379"), Password: os.Getenv("REDIS_PASSWORD"), DialTimeout: 100 * time.Millisecond, ReadTimeout: 20 * time.Millisecond, WriteTimeout: 20 * time.Millisecond, MaxRetries: -1, PoolSize: 16, ContextTimeoutEnabled: true}
	if os.Getenv("REDIS_TLS") == "true" {
		redisOptions.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	rc := redis.NewClient(redisOptions)
	defer rc.Close()
	// Private-network gRPC in the demo. Public access must go through HTTPS API.
	conn, e := grpc.NewClient(env("RANKER_ADDR", "127.0.0.1:50051"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if e != nil {
		return e
	}
	defer conn.Close()
	s := server.New(p, rc, api.NewRankerClient(conn), secret, strings.EqualFold(os.Getenv("BASELINE"), "true"))
	go s.Warm(ctx)
	h := &http.Server{Addr: env("HTTP_ADDR", "127.0.0.1:8080"), Handler: s.Handler(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 3 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	errch := make(chan error, 1)
	go func() { log.Printf("API listening on %s baseline=%v", h.Addr, s.Baseline); errch <- h.ListenAndServe() }()
	select {
	case e := <-errch:
		if e != http.ErrServerClosed {
			return e
		}
	case <-ctx.Done():
		cc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return h.Shutdown(cc)
	}
	return nil
}
