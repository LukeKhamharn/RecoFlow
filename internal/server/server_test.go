package server

import (
	"net/http/httptest"
	"recoflow/internal/db"
	"strings"
	"testing"
	"time"
)

func TestTokenAuthentication(t *testing.T) {
	secret := strings.Repeat("a", 32)
	now := time.Unix(1000, 0)
	token := Token(secret, "u_000001", 1001)
	if user, ok := VerifyToken(secret, token, now); !ok || user != "u_000001" {
		t.Fatal("valid token rejected")
	}
	for _, bad := range []string{strings.Replace(token, "u_000001", "u_000002", 1), token + "x", Token(secret, "u_000001", 999), Token("other", "u_000001", 1001), "garbage"} {
		if _, ok := VerifyToken(secret, bad, now); ok {
			t.Fatal("accepted invalid token")
		}
	}
}
func TestPreferenceOrderAndAffinities(t *testing.T) {
	p := db.Profile{Affinities: map[string]float64{"3": 10, "2": 10, "1": -10}}
	cats := preferred(p)
	if len(cats) != 2 || cats[0] != 2 || cats[1] != 3 {
		t.Fatalf("nondeterministic preference ordering: %v", cats)
	}
	p.Preferences = []int32{1}
	if affinity(p, 1) < .9 {
		t.Fatal("explicit preference not honored")
	}
}
func TestStrictJSON(t *testing.T) {
	for _, body := range []string{`{"a":1}{"a":2}`, `{"unknown":1}`, strings.Repeat("x", 20000)} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		w := httptest.NewRecorder()
		var dst struct {
			A int `json:"a"`
		}
		if decode(w, r, &dst) == nil {
			t.Fatal("accepted malformed payload")
		}
	}
}
