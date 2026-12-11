package tunnel

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"time"

	"github.com/swigger/urio-client/internal/platform"
	"github.com/urnetwork/connect"
)

// One application run owns one device. Probe and transport identities are
// ancillary clients of that device, not additional top-level devices.
type sessionCredentials struct {
	api      *platform.API
	parent   connect.Id
	mu       sync.Mutex
	children map[connect.Id]bool
	closed   bool
}

func newSessionCredentials(ctx context.Context, api *platform.API) (*sessionCredentials, error) {
	var result connect.AuthNetworkClientResult
	if err := api.Call(ctx, "/network/auth-client", &connect.AuthNetworkClientArgs{Description: "urio-client", DeviceSpec: runtime.GOOS}, &result); err != nil {
		return nil, err
	}
	id, err := credentialID(&result)
	if err != nil {
		return nil, fmt.Errorf("register urio device: %w", err)
	}
	return &sessionCredentials{api: api, parent: id, children: map[connect.Id]bool{}}, nil
}

func credentialID(result *connect.AuthNetworkClientResult) (connect.Id, error) {
	if result == nil {
		return connect.Id{}, fmt.Errorf("client authentication returned no result")
	}
	if result.Error != nil {
		return connect.Id{}, fmt.Errorf("%s", result.Error.Message)
	}
	claims, err := connect.ParseByJwtUnverified(result.ByClientJwt)
	if err != nil || claims.ClientId == (connect.Id{}) {
		return connect.Id{}, fmt.Errorf("client authentication returned no valid client identity")
	}
	return claims.ClientId, nil
}

func (s *sessionCredentials) AuthNetworkClient(ctx context.Context, args *connect.AuthNetworkClientArgs) (*connect.AuthNetworkClientResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("urio device session closed")
	}
	request := *args
	request.SourceClientId = &s.parent
	var result connect.AuthNetworkClientResult
	if err := s.api.Call(ctx, "/network/auth-client", &request, &result); err != nil {
		return nil, err
	}
	id, err := credentialID(&result)
	if err != nil {
		return nil, err
	}
	s.children[id] = true
	return &result, nil
}

func (s *sessionCredentials) RemoveNetworkClient(ctx context.Context, args *connect.RemoveNetworkClientArgs) (*connect.RemoveNetworkClientResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.children[args.ClientId] {
		return &connect.RemoveNetworkClientResult{}, nil
	}
	// Probe teardown cancels its owner before retiring identities. Cleanup must
	// still reach the API, and a failed retirement stays tracked for Close.
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	result, err := s.remove(ctx, args.ClientId)
	if err == nil {
		delete(s.children, args.ClientId)
	}
	return result, err
}

func (s *sessionCredentials) remove(ctx context.Context, id connect.Id) (*connect.RemoveNetworkClientResult, error) {
	var result connect.RemoveNetworkClientResult
	if err := s.api.Call(ctx, "/network/remove-client", &connect.RemoveNetworkClientArgs{ClientId: id}, &result); err != nil {
		return nil, err
	}
	if result.Error != nil {
		return &result, fmt.Errorf("%s", result.Error.Message)
	}
	return &result, nil
}

func (s *sessionCredentials) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for id := range s.children {
		if _, err := s.remove(ctx, id); err != nil {
			slog.Warn("[EXIT] could not retire temporary client", "client", id, "error", err)
		} else {
			delete(s.children, id)
		}
	}
	if _, err := s.remove(ctx, s.parent); err != nil {
		slog.Warn("[EXIT] could not retire device session", "client", s.parent, "error", err)
	}
	s.api.HTTP.CloseIdleConnections()
}
