package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"

	"github.com/swigger/urio-client/internal/proxy"
)

// The Rust HTTP client cannot use Go's DialContext. An explicit loopback proxy
// carries grading traffic through the same bound uplink / encrypted jump as the
// control plane, even when system routes already point at our TUN.
func startGradingProxy(ctx context.Context, configFile string, dial func(context.Context, string, string) (net.Conn, error)) (string, func(), error) {
	endpoints := map[string]string{"ip_api_url": "http://ip-api.com/batch", "ipapi_url": "https://api.ipapi.is/", "proxycheck_url": "https://proxycheck.io/v3/"}
	if configFile != "" {
		data, err := os.ReadFile(configFile)
		if err != nil {
			return "", nil, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return "", nil, fmt.Errorf("ipsel config must be a JSON object")
		}
		for key := range endpoints {
			if raw, ok := fields[key]; ok {
				var value string
				if err := json.Unmarshal(raw, &value); err != nil {
					return "", nil, fmt.Errorf("ipsel %s must be a URL string", key)
				}
				endpoints[key] = value
			}
		}
	}
	allowed := map[string]bool{}
	for _, endpoint := range endpoints {
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return "", nil, fmt.Errorf("invalid ipsel provider endpoint")
		}
		port := u.Port()
		if port == "" {
			if u.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		allowed[strings.ToLower(net.JoinHostPort(u.Hostname(), port))] = true
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("grading proxy: %w", err)
	}
	proxyCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		proxy.Serve(proxyCtx, listener, func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || !allowed[strings.ToLower(address)] {
				return nil, fmt.Errorf("destination is not an IP grading service")
			}
			return dial(ctx, network, address)
		})
	}()
	var once sync.Once
	stop := func() { once.Do(func() { cancel(); listener.Close(); <-done }) }
	return "http://" + listener.Addr().String(), stop, nil
}
