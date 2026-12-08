package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/swigger/urio-client/internal/ipsel"
	"github.com/swigger/urio-client/internal/platform"
	"github.com/urnetwork/connect"
)

type discoveryFunc func(context.Context, string, *connect.FindProviders2Args) (*connect.FindProviders2Result, error)

func (f discoveryFunc) FindProviders2(c context.Context, t string, a *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	return f(c, t, a)
}
func candidate(n int) *connect.FindProvidersProvider {
	id, err := connect.ParseId(fmt.Sprintf("00000000-0000-0000-0000-%012d", n))
	if err != nil {
		panic(err)
	}
	return &connect.FindProvidersProvider{ClientId: id, Tier: n}
}
func rankingFixture(pool []*connect.FindProvidersProvider, categories ...uint32) (*rankedDiscovery, *[]int, *int) {
	probes := []int{}
	grades := 0
	d := &rankedDiscovery{maxCandidates: 256, timeout: time.Minute,
		base: discoveryFunc(func(context.Context, string, *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
			return &connect.FindProviders2Result{Providers: pool}, nil
		}),
		probe: func(_ context.Context, _ string, p *connect.FindProvidersProvider) (string, error) {
			probes = append(probes, p.Tier)
			return fmt.Sprintf("8.0.0.%d", p.Tier), nil
		},
		choose: func(ctx context.Context, ips []string) (ipsel.Choice, error) {
			if err := ctx.Err(); err != nil {
				return ipsel.Choice{}, err
			}
			grades++
			best := ipsel.Choice{}
			for i, ip := range ips {
				var n int
				fmt.Sscanf(ip, "8.0.0.%d", &n)
				r := ipsel.Result{Category: categories[n-1], IP: ip}
				if i == 0 || r.Category < best.Category {
					best = ipsel.Choice{Index: i, Result: r}
				}
				if r.Category <= 2 {
					break
				}
			}
			return best, nil
		},
	}
	return d, &probes, &grades
}

func TestRankedDiscoveryCollectsBatchThenUsesOneChoice(t *testing.T) {
	for _, category := range []uint32{1, 2} {
		t.Run(fmt.Sprint(category), func(t *testing.T) {
			pool := []*connect.FindProvidersProvider{candidate(1), candidate(2), candidate(3), candidate(4)}
			d, probes, grades := rankingFixture(pool, 4, 3, category, 1)
			selector := &connect.FindProvidersSelect{Ip: connect.ProviderIpCapabilityIpv4, Protocol: connect.ProviderProtocolCapabilityDualproto, TargetCount: 1}
			strict := true
			result := &connect.FindProviders2Result{Providers: pool, Select: selector, WindowStrictHandover: &strict}
			args := &connect.FindProviders2Args{Count: 1, RankMode: "quality", Select: selector, Specs: []*connect.ProviderSpec{{BestAvailable: true}}}
			before, _ := json.Marshal(args)
			d.base = discoveryFunc(func(_ context.Context, token string, req *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
				if req.Count != rankedExitPoolSize || req.RankMode != "quality" || req.Select != selector || token != "token" {
					t.Fatalf("request changed: %+v", req)
				}
				return result, nil
			})
			choose := d.choose
			d.choose = func(ctx context.Context, ips []string) (ipsel.Choice, error) {
				if !reflect.DeepEqual(ips, []string{"8.0.0.1", "8.0.0.2", "8.0.0.3", "8.0.0.4"}) || len(*probes) != 4 {
					t.Fatalf("incomplete batch: %v probes=%v", ips, *probes)
				}
				return choose(ctx, ips)
			}
			r, err := d.FindProviders2(t.Context(), "token", args)
			if err != nil || len(r.Providers) != 1 || r.Providers[0] != pool[2] || r.Select != selector || r.WindowStrictHandover != &strict {
				t.Fatalf("bad winner: %+v %v", r, err)
			}
			if !reflect.DeepEqual(*probes, []int{1, 2, 3, 4}) || *grades != 1 {
				t.Fatalf("did not collect then select once: %v %d", *probes, *grades)
			}
			after, _ := json.Marshal(args)
			if string(before) != string(after) || !reflect.DeepEqual(result.Providers, pool) {
				t.Fatal("mutated upstream input/result")
			}
		})
	}
}
func TestRankedDiscoveryFallbackLimitsAndDeduplication(t *testing.T) {
	pool := []*connect.FindProvidersProvider{candidate(1), candidate(2), candidate(3), candidate(4)}
	d, probes, _ := rankingFixture(pool, 5, 4, 3, 2)
	d.maxCandidates = 3
	r, err := d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{})
	if err != nil || r.Providers[0] != pool[2] || len(*probes) != 3 {
		t.Fatal(r, err, *probes)
	}
	d, _, grades := rankingFixture(append(pool[:2], pool[0]), 3, 3)
	d.probe = func(context.Context, string, *connect.FindProvidersProvider) (string, error) { return "8.0.0.1", nil }
	choose := d.choose
	d.choose = func(ctx context.Context, ips []string) (ipsel.Choice, error) {
		if !reflect.DeepEqual(ips, []string{"8.0.0.1"}) {
			t.Fatalf("duplicate IPs submitted: %v", ips)
		}
		return choose(ctx, ips)
	}
	r, err = d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{})
	if err != nil || *grades != 1 || r.Providers[0] != pool[0] {
		t.Fatal("IP dedup or stable tie failed", r, err, *grades)
	}
}
func TestRankedDiscoveryPreservesNamedReconnect(t *testing.T) {
	id := candidate(1).ClientId
	args := &connect.FindProviders2Args{Count: 1, Specs: []*connect.ProviderSpec{{ClientId: &id}}}
	for _, pool := range [][]*connect.FindProvidersProvider{{candidate(1)}, nil} {
		result := &connect.FindProviders2Result{Providers: pool}
		d := rankedDiscovery{base: discoveryFunc(func(_ context.Context, _ string, a *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
			if a != args {
				t.Fatal("reconnect broadened")
			}
			return result, nil
		}), probe: func(context.Context, string, *connect.FindProvidersProvider) (string, error) {
			t.Fatal("reconnect regraded")
			return "", nil
		}}
		r, err := d.FindProviders2(t.Context(), "", args)
		if err != nil || r != result {
			t.Fatal(r, err)
		}
	}
}
func TestRankedDiscoveryFiltersBeforeProbing(t *testing.T) {
	const city = "00000000-0000-0000-0000-000000000099"
	cityID, _ := connect.ParseId(city)
	p1, p2, p3, p4, p5, p6 := candidate(1), candidate(2), candidate(3), candidate(4), candidate(5), candidate(6)
	p1.Match = "country"
	p2.Location = &connect.ProviderLocation{CityLocationId: &p1.ClientId}
	p6.IntermediaryIds = []connect.Id{p3.ClientId}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req connect.FindProviders2Args
		json.NewDecoder(r.Body).Decode(&req)
		if !req.Strict || req.ForceMinimum || req.Count != rankedExitPoolSize || len(req.ExcludeClientIds) != 1 || len(req.ExcludeDestinations) != 1 {
			t.Errorf("filters lost: %+v", req)
		}
		json.NewEncoder(w).Encode(&connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{nil, p1, p2, p3, p4, p5, p5, p6, {}}})
	}))
	defer s.Close()
	d, probes, _ := rankingFixture(nil, 4, 4, 4, 4, 1)
	d.base = &strictDiscovery{api: &platform.API{URL: s.URL, HTTP: s.Client()}, locationID: city}
	r, err := d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{Specs: []*connect.ProviderSpec{{LocationId: &cityID}}, ForceMinimum: true, ExcludeClientIds: []connect.Id{p3.ClientId}, ExcludeDestinations: [][]connect.Id{{p4.ClientId}}})
	if err != nil || len(r.Providers) != 1 || r.Providers[0].ClientId != p5.ClientId || !reflect.DeepEqual(*probes, []int{5}) {
		t.Fatal(r, err, *probes)
	}
}
func TestRankedDiscoveryProtocolPreference(t *testing.T) {
	a, b := candidate(1), candidate(2)
	a.Capabilities = &connect.ProviderCapabilities{Protocol: connect.ProviderProtocolCapabilityTcp}
	b.Capabilities = &connect.ProviderCapabilities{Protocol: connect.ProviderProtocolCapabilityDualproto}
	selector := &connect.FindProvidersSelect{Protocol: connect.ProviderProtocolCapabilityDualproto}
	result := &connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{a, b}, Select: selector}
	d, probes, _ := rankingFixture(nil, 1, 3)
	d.base = discoveryFunc(func(context.Context, string, *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
		return result, nil
	})
	r, err := d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{Select: selector})
	if err != nil || r.Providers[0] != b || !reflect.DeepEqual(*probes, []int{2}) {
		t.Fatal(r, err, *probes)
	}
	result.Providers = []*connect.FindProvidersProvider{a}
	r, err = d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{Select: selector})
	if err != nil || r.Providers[0] != a {
		t.Fatal("TCP overflow lost", r, err)
	}
}
func TestRankedDiscoveryFailuresAndCancellation(t *testing.T) {
	a, b := candidate(1), candidate(2)
	failure := errors.New("failed")
	d, _, _ := rankingFixture([]*connect.FindProvidersProvider{a, b}, 6, 3)
	r, err := d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{})
	if err != nil || r.Providers[0] != b {
		t.Fatal("invalid IP selected", r, err)
	}
	d.probe = func(context.Context, string, *connect.FindProvidersProvider) (string, error) { return "", failure }
	if _, err = d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{}); err == nil {
		t.Fatal("unreachable candidates selected")
	}
	d, _, _ = rankingFixture([]*connect.FindProvidersProvider{a}, 1)
	d.choose = func(context.Context, []string) (ipsel.Choice, error) { return ipsel.Choice{}, failure }
	if _, err = d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	d.base = discoveryFunc(func(context.Context, string, *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
		return nil, failure
	})
	if _, err = d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{}); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	d, _, _ = rankingFixture(nil)
	if r, err = d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{}); err != nil || len(r.Providers) != 0 {
		t.Fatal(r, err)
	}
	d, _, _ = rankingFixture([]*connect.FindProvidersProvider{a, b}, 3, 1)
	d.timeout = 20 * time.Millisecond
	d.probe = func(ctx context.Context, _ string, p *connect.FindProvidersProvider) (string, error) {
		if p == b {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "8.0.0.1", nil
	}
	if r, err = d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{}); err != nil || r.Providers[0] != a {
		t.Fatal("slow collection must leave time to grade collected IPs", r, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = d.FindProviders2(ctx, "", &connect.FindProviders2Args{}); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored", err)
	}
}

func TestRankedDiscoveryDoesNotGradeHealthyExitPrefetch(t *testing.T) {
	d, _, _ := rankingFixture([]*connect.FindProvidersProvider{candidate(1)}, 1)
	d.isActive = func() bool { return true }
	d.base = discoveryFunc(func(context.Context, string, *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
		t.Fatal("healthy exit triggered discovery")
		return nil, nil
	})
	r, err := d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{})
	if err != nil || len(r.Providers) != 0 {
		t.Fatal(r, err)
	}
}
func TestCandidateDiversityPreservesEveryCandidate(t *testing.T) {
	a, b, c, d := candidate(1), candidate(2), candidate(3), candidate(4)
	a.Tier = 1
	b.Tier = 1
	c.Tier = 2
	d.Tier = 2
	got := diverseCandidates([]*connect.FindProvidersProvider{a, b, c, d})
	if !reflect.DeepEqual(got, []*connect.FindProvidersProvider{a, c, b, d}) {
		t.Fatal(got)
	}
}

func TestRankedDiscoveryWaitsForAdmissionWithoutSpendingQuota(t *testing.T) {
	p := candidate(1)
	d, _, grades := rankingFixture([]*connect.FindProvidersProvider{p}, 1)
	d.isActive = func() bool { return false }
	args := &connect.FindProviders2Args{}
	if _, err := d.FindProviders2(t.Context(), "", args); err != nil {
		t.Fatal(err)
	}
	r, err := d.FindProviders2(t.Context(), "", args)
	if err != nil || len(r.Providers) != 1 || r.Providers[0] != p || *grades != 1 {
		t.Fatal("acquisition must reuse the listed winner without grading again", r, err, *grades)
	}
	excluded := &connect.FindProviders2Args{ExcludeClientIds: []connect.Id{p.ClientId}}
	r, err = d.FindProviders2(t.Context(), "", excluded)
	if err != nil || len(r.Providers) != 0 || *grades != 1 {
		t.Fatal("prefetch ignored pending exclusion", r, err, *grades)
	}
	d.observe(nil, map[connect.Id]*connect.ProviderEvent{p.ClientId: {EgressClientId: p.ClientId, State: connect.ProviderStateEvaluationFailed, EventTime: time.Now()}}, false)
	r, err = d.FindProviders2(t.Context(), "", args)
	if err != nil || len(r.Providers) != 1 || *grades != 2 {
		t.Fatal("failed admission prevented reselection", r, err, *grades)
	}
}

func TestRankedDiscoveryRejectsInvalidBatchChoices(t *testing.T) {
	for _, choice := range []ipsel.Choice{
		{Index: -1, Result: ipsel.Result{Category: 1, IP: "8.0.0.1"}},
		{Index: 1, Result: ipsel.Result{Category: 1, IP: "8.0.0.1"}},
		{Index: 0, Result: ipsel.Result{Category: 1, IP: "8.0.0.2"}},
		{Index: 0, Result: ipsel.Result{Category: 0, IP: "8.0.0.1"}},
		{Index: 0, Result: ipsel.Result{Category: 6, IP: "8.0.0.1"}},
	} {
		d, _, _ := rankingFixture([]*connect.FindProvidersProvider{candidate(1)}, 1)
		d.choose = func(context.Context, []string) (ipsel.Choice, error) { return choice, nil }
		if _, err := d.FindProviders2(t.Context(), "", &connect.FindProviders2Args{}); err == nil {
			t.Fatalf("accepted invalid choice: %+v", choice)
		}
	}
}

func TestRankedDiscoveryDoesNotSubmitBatchAfterCancellationOrAdmission(t *testing.T) {
	for _, admit := range []bool{false, true} {
		d, _, grades := rankingFixture([]*connect.FindProvidersProvider{candidate(1)}, 1)
		ctx, cancel := context.WithCancel(t.Context())
		active := false
		d.isActive = func() bool { return active }
		d.probe = func(context.Context, string, *connect.FindProvidersProvider) (string, error) {
			if admit {
				active = true
			} else {
				cancel()
			}
			return "8.0.0.1", nil
		}
		r, err := d.FindProviders2(ctx, "", &connect.FindProviders2Args{})
		cancel()
		if *grades != 0 {
			t.Fatal("submitted batch after cancellation/admission")
		}
		if admit && (err != nil || len(r.Providers) != 0) {
			t.Fatal(r, err)
		}
		if !admit && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}
