package tunnel

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/swigger/urio-client/internal/auth"
	"github.com/swigger/urio-client/internal/config"
	"github.com/swigger/urio-client/internal/jump"
	"github.com/swigger/urio-client/internal/platform"
	"github.com/urnetwork/connect"
)

// Opt-in: current account, real discovery and independent proxy-only clients.
// No native TUN, routes, user processes, credentials, or config are modified.
func TestLiveRankedExitSelection(t *testing.T) {
	if os.Getenv("URIO_TEST_LIVE_RANKED") != "1" {
		t.Skip("set URIO_TEST_LIVE_RANKED=1 to use configured account")
	}
	path := os.Getenv("URIO_TEST_CONFIG")
	if path == "" {
		path = "../../config.yaml"
	}
	c, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	dial, err := Underlay(c.TUN.Interface)
	if err != nil {
		t.Fatal(err)
	}
	if c.Jump.Address != "" {
		key, err := config.Secret(c.Jump.PSK, c.Jump.PSKFile)
		if err != nil {
			t.Fatal(err)
		}
		jd := &jump.Dialer{Address: c.Jump.Address, PSK: key, Dial: dial}
		dial = jd.DialContext
	}
	transport := &http.Transport{Proxy: nil, DialContext: dial, TLSHandshakeTimeout: 15 * time.Second}
	defer transport.CloseIdleConnections()
	a := &platform.API{URL: c.APIURL, HTTP: &http.Client{Transport: transport, Timeout: 30 * time.Second}}
	token, err := auth.Login(ctx, c.Account.Email, c.Account.Password, false, auth.Keyring{Service: "urio-client:" + c.APIURL}, a.Login, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.Token = token
	location, err := ResolveCity(ctx, a, c.Exit)
	if err != nil {
		t.Fatal(err)
	}

	runCtx, stop := context.WithTimeout(ctx, 4*time.Minute)
	defer stop()
	client, err := New(runCtx, c, token, location, dial, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	tr := &http.Transport{Proxy: nil, DialContext: client.DialContext, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	h := &http.Client{Transport: tr, Timeout: 3 * time.Minute}
	var lastID connect.Id
	for n := 0; n < 2; n++ {
		req, _ := http.NewRequestWithContext(runCtx, http.MethodGet, "https://api.ipify.org", nil)
		res, err := h.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 256))
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || net.ParseIP(strings.TrimSpace(string(body))) == nil {
			t.Fatalf("IP check failed: status %d, error %v", res.StatusCode, err)
		}
		var provider connect.Id
		for _, e := range client.multi.Monitor().ProviderEvents() {
			if e.State == connect.ProviderStateAdded {
				provider = e.EgressClientId
			}
		}
		if provider == (connect.Id{}) {
			t.Fatal("no admitted provider")
		}
		if n > 0 && provider != lastID {
			t.Fatal("healthy provider changed between requests")
		}
		lastID = provider
		t.Logf("request %d: provider=%s exit=%s", n+1, provider, strings.TrimSpace(string(body)))
	}
}
