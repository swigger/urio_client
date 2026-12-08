package tunnel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestExitIPProbeValidation(t *testing.T) {
	for _, test := range []struct {
		body   string
		status int
		valid  bool
	}{{"8.8.8.8\n", 200, true}, {"127.0.0.1", 200, false}, {"192.168.1.1", 200, false}, {"2001:4860:4860::8888", 200, false}, {"not an IP", 200, false}, {"8.8.8.8", 503, false}, {strings.Repeat("a", 100), 200, false}} {
		h := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Scheme != "https" {
				t.Fatal("plaintext IP echo")
			}
			return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body)), Header: make(http.Header)}, nil
		})}
		_, err := readExitIP(t.Context(), h)
		if (err == nil) != test.valid {
			t.Fatal(test, err)
		}
	}
}
func TestProbeNeverSwitchesProviders(t *testing.T) {
	p, other := candidate(1), candidate(2)
	result := &connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{other, p}}
	d := &pinnedDiscovery{provider: p, base: discoveryFunc(func(_ context.Context, _ string, req *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
		if len(req.Specs) != 1 || req.Specs[0].ClientId == nil || *req.Specs[0].ClientId != p.ClientId || !req.RequireModernProvider {
			t.Fatal("probe is not pinned", req)
		}
		return result, nil
	})}
	args := &connect.FindProviders2Args{RequireModernProvider: true}
	r, err := d.FindProviders2(t.Context(), "", args)
	if err != nil || len(r.Providers) != 1 || r.Providers[0] != p {
		t.Fatal(r, err)
	}
	result.Providers = []*connect.FindProvidersProvider{other}
	r, err = d.FindProviders2(t.Context(), "", args)
	if err != nil || len(r.Providers) != 0 {
		t.Fatal("probe silently switched", r, err)
	}
	result.Providers = []*connect.FindProvidersProvider{p}
	args.ExcludeClientIds = []connect.Id{p.ClientId}
	r, err = d.FindProviders2(t.Context(), "", args)
	if err != nil || len(r.Providers) != 0 {
		t.Fatal("ignored probe failure exclusion", r, err)
	}
}
