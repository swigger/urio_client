package tunnel

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/swigger/urio-client/internal/ipsel"
	"github.com/urnetwork/connect"
)

// Fetch a pool while retaining platform quality order for ties.
const rankedExitPoolSize = 256

type pendingExit struct {
	answer *connect.FindProviders2Result
	id     connect.Id
	since  time.Time
}

type rankedDiscovery struct {
	pending       atomic.Pointer[pendingExit]
	isActive      func() bool
	base          connect.NetworkProviderDiscovery
	probe         func(context.Context, string, *connect.FindProvidersProvider) (string, error)
	choose        func(context.Context, []string) (ipsel.Choice, error)
	maxCandidates int
	timeout       time.Duration
	mu            sync.Mutex
}

func (d *rankedDiscovery) FindProviders2(ctx context.Context, token string, args *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	// Sticky reconnect names its original provider. Keep that path intact,
	// including an empty answer which makes the SDK discover a replacement.
	named := len(args.Specs) > 0
	for _, spec := range args.Specs {
		if spec == nil || spec.ClientId == nil {
			named = false
			break
		}
	}
	if named {
		return d.base.FindProviders2(ctx, token, args)
	}

	// Serialize complete scans, including callers queued before admission.
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The SDK may prefetch while a fixed window already has its exit. Do not
	// spend probe/API budget on a replacement until the current exit is gone.
	empty := func() *connect.FindProviders2Result { return &connect.FindProviders2Result{Select: args.Select} }
	if d.isActive != nil && d.isActive() {
		return empty(), nil
	}
	// The SDK lists destinations and acquires client arguments separately.
	// Reuse the graded winner in both calls while admission is pending.
	if pending := d.pending.Load(); pending != nil && time.Since(pending.since) < 75*time.Second {
		p := pending.answer.Providers[0]
		if excludedProvider(p, args) {
			return empty(), nil
		}
		answer := *pending.answer
		answer.Providers = []*connect.FindProvidersProvider{p}
		return &answer, nil
	}
	request := *args
	request.Count = rankedExitPoolSize
	result, err := d.base.FindProviders2(ctx, token, &request)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, fmt.Errorf("provider discovery returned no result")
	}
	// Do not probe a duplicate provider twice. Enforce the
	// caller's failure exclusions even if an older server ignores them.
	excluded := map[connect.Id]bool{}
	for _, id := range args.ExcludeClientIds {
		excluded[id] = true
	}
	seen := map[connect.Id]bool{}
	pool := make([]*connect.FindProvidersProvider, 0, len(result.Providers))
	for _, p := range result.Providers {
		if p == nil || seen[p.ClientId] || excluded[p.ClientId] || p.ClientId == (connect.Id{}) {
			continue
		}
		blocked := false
		for _, hop := range p.IntermediaryIds {
			if excluded[hop] {
				blocked = true
				break
			}
		}
		for _, path := range args.ExcludeDestinations {
			// The client uses a single exit, so exclude its provider even if
			// discovery offers a different intermediary route to the same exit.
			if len(path) > 0 && path[len(path)-1] == p.ClientId {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		seen[p.ClientId] = true
		pool = append(pool, p)
	}
	// Preserve the requested protocol's preference: a TCP-only overflow
	// candidate must not displace an available TCP/UDP provider during grading.
	if args.Select != nil && result.Select != nil && args.Select.Protocol == connect.ProviderProtocolCapabilityDualproto {
		dual := make([]*connect.FindProvidersProvider, 0, len(pool))
		for _, p := range pool {
			if p.Capabilities != nil && p.Capabilities.Protocol == connect.ProviderProtocolCapabilityDualproto {
				dual = append(dual, p)
			}
		}
		if len(dual) > 0 {
			pool = dual
		}
	}
	answer := *result
	answer.Providers = nil
	if len(pool) == 0 {
		return &answer, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scanCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	// Collect first, reserving half the scan budget for the batched grader.
	// A slow final probe must not discard the IPs already collected.
	probeCtx, stopProbes := context.WithTimeout(scanCtx, d.timeout/2)
	defer stopProbes()
	checked := 0
	ips := []string{}
	providers := []*connect.FindProvidersProvider{}
	seenIPs := map[string]bool{}
	for _, p := range diverseCandidates(pool) {
		if d.isActive != nil && d.isActive() {
			return empty(), nil
		}
		if checked >= d.maxCandidates || probeCtx.Err() != nil {
			break
		}
		checked++
		ip, err := d.probe(probeCtx, token, p)
		if err != nil {
			if probeCtx.Err() == nil {
				slog.Debug("[EXIT] candidate probe failed", "provider", p.ClientId, "error", err)
			}
			continue
		}
		if !seenIPs[ip] {
			seenIPs[ip] = true
			ips = append(ips, ip)
			providers = append(providers, p)
		}
	}
	stopProbes()
	if err := scanCtx.Err(); err != nil {
		return nil, err
	}
	if d.isActive != nil && d.isActive() {
		return empty(), nil
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no reachable exit IP after probing %d candidates", checked)
	}
	slog.Info("[EXIT] collected candidate IP batch", "probed", checked, "unique_ips", len(ips))
	choice, err := d.choose(scanCtx, ips)
	if err != nil {
		return nil, fmt.Errorf("select exit IP batch: %w", err)
	}
	if choice.Index < 0 || choice.Index >= len(ips) || choice.IP != ips[choice.Index] || choice.Category < 1 || choice.Category > 6 {
		return nil, fmt.Errorf("invalid IP batch selection")
	}
	if choice.Category == 6 {
		return nil, fmt.Errorf("no usable graded exit in %d collected IPs", len(ips))
	}
	best, bestResult := providers[choice.Index], choice.Result
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if d.isActive != nil && d.isActive() {
		return empty(), nil
	}
	answer.Providers = []*connect.FindProvidersProvider{best}
	if d.isActive != nil {
		d.pending.Store(&pendingExit{id: best.ClientId, since: time.Now(), answer: &answer})
	}
	slog.Info("[EXIT] selected graded candidate", "provider", best.ClientId, "ip", bestResult.IP, "category", bestResult.Category, "probed", checked, "batch_ips", len(ips), "candidates", len(pool))
	if bestResult.Category > 2 {
		slog.Warn("[EXIT] no category 1/2 found within selection budget; using best candidate in collected batch", "category", bestResult.Category)
	}
	return &answer, nil
}

// Interleave platform tiers/cities so a cluster of fast datacenter providers
// cannot consume the entire probe budget. Only ipsel determines the winner.
func diverseCandidates(pool []*connect.FindProvidersProvider) []*connect.FindProvidersProvider {
	groups := [][]*connect.FindProvidersProvider{}
	indices := map[string]int{}
	for _, p := range pool {
		key := fmt.Sprint(p.Tier)
		if p.Location != nil {
			key += ":" + p.Location.CountryCode + ":" + p.Location.City
		}
		i, ok := indices[key]
		if !ok {
			i = len(groups)
			indices[key] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], p)
	}
	out := make([]*connect.FindProvidersProvider, 0, len(pool))
	for n := 0; len(out) < len(pool); n++ {
		for _, g := range groups {
			if n < len(g) {
				out = append(out, g[n])
			}
		}
	}
	return out
}

func (d *rankedDiscovery) observe(_ *connect.WindowExpandEvent, events map[connect.Id]*connect.ProviderEvent, _ bool) {
	pending := d.pending.Load()
	if pending == nil {
		return
	}
	for _, e := range events {
		if e.EgressClientId != pending.id || e.EventTime.Before(pending.since) {
			continue
		}
		if e.State == connect.ProviderStateAdded || e.State == connect.ProviderStateEvaluationFailed || e.State == connect.ProviderStateRemoved {
			d.pending.CompareAndSwap(pending, nil)
			return
		}
	}
}
