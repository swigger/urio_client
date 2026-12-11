package tunnel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/swigger/urio-client/internal/platform"
	"github.com/urnetwork/connect"
)

func TestSessionCredentialsShareDeviceAndCleanCanceledProbes(t *testing.T) {
	var mu sync.Mutex
	parent := connect.NewId()
	topLevel, children := 0, 0
	removed := []connect.Id{}
	var retryID connect.Id
	failedOnce := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer account" {
			t.Error("missing account authority")
		}
		switch r.URL.Path {
		case "/network/auth-client":
			var args connect.AuthNetworkClientArgs
			if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
				t.Error(err)
				return
			}
			id := parent
			if args.SourceClientId == nil {
				topLevel++
			} else {
				if *args.SourceClientId != parent {
					t.Error("probe did not use the shared device")
				}
				children++
				id = connect.NewId()
			}
			value, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"client_id": id.String()}).SignedString([]byte("test-credential-key"))
			if err != nil {
				t.Error(err)
				return
			}
			json.NewEncoder(w).Encode(connect.AuthNetworkClientResult{ByClientJwt: value})
		case "/network/remove-client":
			var args connect.RemoveNetworkClientArgs
			if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
				t.Error(err)
				return
			}
			if args.ClientId == retryID && !failedOnce {
				failedOnce = true
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			removed = append(removed, args.ClientId)
			w.Write([]byte(`{}`))
		default:
			t.Error("unexpected route", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s, err := newSessionCredentials(t.Context(), &platform.API{URL: server.URL, Token: "account", HTTP: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ids := []connect.Id{}
	type authResult struct {
		id  connect.Id
		err error
	}
	results := make(chan authResult, 2)
	for range 2 {
		go func() {
			result, err := s.AuthNetworkClient(t.Context(), &connect.AuthNetworkClientArgs{Description: "probe"})
			if err != nil {
				results <- authResult{err: err}
				return
			}
			id, err := credentialID(result)
			results <- authResult{id: id, err: err}
		}()
	}
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		ids = append(ids, result.id)
	}
	mu.Lock()
	retryID = ids[1]
	mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.RemoveNetworkClient(ctx, &connect.RemoveNetworkClientArgs{ClientId: ids[0]}); err != nil {
		t.Fatal("canceled probe leaked identity", err)
	}
	if _, err := s.RemoveNetworkClient(ctx, &connect.RemoveNetworkClientArgs{ClientId: ids[1]}); err == nil {
		t.Fatal("expected transient removal failure")
	}
	s.Close()
	s.Close()
	if _, err := s.AuthNetworkClient(t.Context(), &connect.AuthNetworkClientArgs{}); err == nil {
		t.Fatal("minted after close")
	}
	mu.Lock()
	defer mu.Unlock()
	if topLevel != 1 || children != 2 || len(removed) != 3 || removed[0] != ids[0] || removed[1] != ids[1] || removed[2] != parent {
		t.Fatalf("incorrect identity lifecycle: roots=%d children=%d removed=%v", topLevel, children, removed)
	}
}

func TestSessionCredentialsSurfaceAccountLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"error":{"client_limit_exceeded":true,"message":"Client limit exceeded."}}`))
	}))
	defer server.Close()
	_, err := newSessionCredentials(t.Context(), &platform.API{URL: server.URL, HTTP: server.Client()})
	if err == nil || !strings.Contains(err.Error(), "Client limit exceeded") {
		t.Fatal("account failure was hidden", err)
	}
}
