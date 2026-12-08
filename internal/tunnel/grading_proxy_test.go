package tunnel

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestGradingProxyUsesUnderlayAndRestrictsDestinations(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("through underlay")) }))
	defer target.Close()
	config := filepath.Join(t.TempDir(), "ipsel.json")
	b, _ := json.Marshal(map[string]string{"ip_api_url": target.URL})
	os.WriteFile(config, b, 0600)
	var calls atomic.Int32
	endpoint, stop, err := startGradingProxy(t.Context(), config, func(ctx context.Context, network, address string) (net.Conn, error) {
		calls.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, address)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	u, _ := url.Parse(endpoint)
	tr := &http.Transport{Proxy: http.ProxyURL(u)}
	defer tr.CloseIdleConnections()
	h := &http.Client{Transport: tr}
	res, err := h.Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(body) != "through underlay" || calls.Load() != 1 {
		t.Fatal("underlay not used")
	}
	res, err = h.Get("http://blocked.invalid/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 502 || calls.Load() != 1 {
		t.Fatal("proxy allows arbitrary destinations")
	}
	stop()
	stop()
}
