package tunnel

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/swigger/urio-client/internal/config"
	"github.com/urnetwork/connect"
)

// Discovery publishes provider IDs, not their egress IPs. Measure IPv4 through
// an isolated user-space tunnel before grading; never grade an intermediary.
func probeProvider(ctx context.Context, c config.Config, token, locationID string, dial func(context.Context, string, string) (net.Conn, error), p *connect.FindProvidersProvider, credentials *sessionCredentials) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.IPSelection.ProbeTimeoutSeconds)*time.Second)
	defer cancel()
	client, err := newClient(ctx, c, token, locationID, dial, nil, func(base connect.NetworkProviderDiscovery) connect.NetworkProviderDiscovery {
		return &pinnedDiscovery{base: base, provider: p}
	}, true, credentials)
	if err != nil {
		return "", err
	}
	defer client.Close()
	tr := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
		return client.Stack.DialContext(ctx, "tcp4", address)
	}}
	defer tr.CloseIdleConnections()
	h := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return readExitIP(ctx, h)
}

func readExitIP(ctx context.Context, h *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.ipify.org", nil)
	if err != nil {
		return "", err
	}
	res, err := h.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("exit IP probe returned HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 64))
	if err != nil {
		return "", err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return "", fmt.Errorf("exit IP probe did not return a public IPv4")
	}
	return ip.String(), nil
}

type pinnedDiscovery struct {
	base     connect.NetworkProviderDiscovery
	provider *connect.FindProvidersProvider
}

func (d *pinnedDiscovery) FindProviders2(ctx context.Context, token string, args *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	// Ask the platform to reconfirm availability, modern encryption and the
	// SDK's exclusions. Never broaden a failed probe to another provider.
	req := *args
	id := d.provider.ClientId
	req.Specs = []*connect.ProviderSpec{{ClientId: &id}}
	req.Count = 1
	r, err := d.base.FindProviders2(ctx, token, &req)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, fmt.Errorf("probe discovery returned no result")
	}
	out := *r
	out.Providers = nil
	for _, p := range r.Providers {
		if p != nil && p.ClientId == id && !excludedProvider(p, args) {
			// Retain the exact path being evaluated, including intermediary hops.
			out.Providers = []*connect.FindProvidersProvider{d.provider}
			break
		}
	}
	if excludedProvider(d.provider, args) {
		out.Providers = nil
	}
	return &out, nil
}

func excludedProvider(p *connect.FindProvidersProvider, args *connect.FindProviders2Args) bool {
	for _, id := range args.ExcludeClientIds {
		if id == p.ClientId {
			return true
		}
		for _, hop := range p.IntermediaryIds {
			if hop == id {
				return true
			}
		}
	}
	for _, path := range args.ExcludeDestinations {
		if len(path) > 0 && path[len(path)-1] == p.ClientId {
			return true
		}
	}
	return false
}
