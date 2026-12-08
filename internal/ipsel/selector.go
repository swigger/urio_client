// Package ipsel loads the standard ipsel C ABI at runtime. No Rust library is
// needed to compile urio; the matching dynamic library is needed when it runs.
package ipsel

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type Result struct {
	Category uint32
	Flags    uint32
	IP       string
	Reason   string
}

type Choice struct {
	Index int // zero-based index in the supplied batch
	Result
}

type backend interface {
	selectIP(string) (Result, error)
	selectBest([]string) (Choice, error)
	close()
}

type Selector struct {
	mu  sync.Mutex
	lib backend
}

func LibraryName() string {
	switch runtime.GOOS {
	case "darwin":
		return "libipsel.dylib"
	case "windows":
		return "ipsel.dll"
	default:
		return "libipsel.so"
	}
}

// An explicit path wins; otherwise use the library beside the executable.
// Avoid searching the working directory or the system's DLL search path.
func Open(path, configFile string) (*Selector, error) {
	return OpenWithProxy(path, configFile, "")
}

// proxyURL is injected by the host to preserve its physical uplink/jump path.
func OpenWithProxy(path, configFile, proxyURL string) (*Selector, error) {
	if path == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(filepath.Dir(exe), LibraryName())
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	config := "{}"
	if configFile != "" {
		b, err := os.ReadFile(configFile)
		if err != nil {
			return nil, fmt.Errorf("read ip_selection.config_file: %w", err)
		}
		if !json.Valid(b) {
			return nil, fmt.Errorf("ip_selection.config_file must contain valid JSON")
		}
		config = string(b)
	}
	if strings.ContainsRune(path, 0) || strings.ContainsRune(config, 0) {
		return nil, fmt.Errorf("ipsel path/config contains NUL")
	}
	if proxyURL != "" {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(config), &fields); err != nil || fields == nil {
			return nil, fmt.Errorf("ipsel config must be a JSON object")
		}
		fields["http_proxy"], _ = json.Marshal(proxyURL)
		b, _ := json.Marshal(fields)
		config = string(b)
	}
	lib, err := openBackend(path, config)
	if err != nil {
		return nil, err
	}
	return &Selector{lib: lib}, nil
}

// The ABI is synchronous. Cancellation is checked before and after the call;
// an in-flight call must finish before Close can release the handle.
func (s *Selector) Select(ctx context.Context, ip string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if s.lib == nil {
		return Result{}, fmt.Errorf("ipsel is closed")
	}
	if strings.ContainsRune(ip, 0) {
		return Result{}, fmt.Errorf("IP contains NUL")
	}
	r, err := s.lib.selectIP(ip)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if r.Category < 1 || r.Category > 6 {
		return Result{}, fmt.Errorf("ipsel returned invalid category %d", r.Category)
	}
	return r, nil
}

// SelectBest batches ip-api prefiltering and stops inside the library once a
// candidate completes grading as category 1/2. It returns exactly one choice.
func (s *Selector) SelectBest(ctx context.Context, ips []string) (Choice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Choice{}, err
	}
	if s.lib == nil {
		return Choice{}, fmt.Errorf("ipsel is closed")
	}
	if len(ips) == 0 || len(ips) > 100000 {
		return Choice{}, fmt.Errorf("ipsel selection requires 1..100000 IPs")
	}
	for _, ip := range ips {
		if strings.ContainsRune(ip, 0) {
			return Choice{}, fmt.Errorf("IP contains NUL")
		}
	}
	r, err := s.lib.selectBest(ips)
	if err != nil {
		return Choice{}, err
	}
	if err := ctx.Err(); err != nil {
		return Choice{}, err
	}
	if r.Index < 0 || r.Index >= len(ips) || r.IP != ips[r.Index] || r.Category < 1 || r.Category > 6 {
		return Choice{}, fmt.Errorf("ipsel returned invalid batch selection")
	}
	return r, nil
}

func (s *Selector) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lib != nil {
		s.lib.close()
		s.lib = nil
	}
}
