//go:build cgo && (darwin || linux || windows)

package ipsel

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func fixtureLibrary(t *testing.T) string {
	return fixtureLibraryVersion(t, false)
}

func fixtureLibraryVersion(t *testing.T, legacy bool) string {
	t.Helper()
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "gcc"
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "fixture.c")
	library := filepath.Join(dir, LibraryName())
	code := `#define IPSEL_STATIC
#include "ipsel.h"
#include <string.h>
#include <stdlib.h>
#ifdef _WIN32
#define EXPORT __declspec(dllexport)
#else
#define EXPORT
#endif
struct ipsel_handle { int alive; };
EXPORT const char *ipsel_last_error(void) { return "fixture error"; }
EXPORT int32_t ipsel_create(const char *config, ipsel_handle_t **out) { if (strstr(config,"reject")) return -1; *out=calloc(1,sizeof(ipsel_handle_t)); return *out ? 0 : -1; }
EXPORT void ipsel_destroy(ipsel_handle_t *h) { free(h); }
EXPORT int32_t ipsel_select(ipsel_handle_t *h, const char *ip, ipsel_result_v1 *out) {
 if (!strcmp(ip,"error")) return -1;
 memset(out,0,sizeof(*out)); out->category=!strcmp(ip,"bad-category")?99:2;out->flags=65;
 strncpy(out->ip,ip,15);strcpy(out->reason,"ABI roundtrip");return 0;
 }
#ifndef OMIT_BEST
EXPORT int32_t ipsel_select_best(ipsel_handle_t *h, const char *const *ips, size_t count, size_t *index, ipsel_result_v1 *out) {
 if (!count) return -1;
 int rc=ipsel_select(h,ips[count-1],out);
 if (rc) return rc;
 *index = !strcmp(ips[0],"bad-index") ? count : count-1;
 if (!strcmp(ips[0],"bad-ip")) strcpy(out->ip,"1.2.3.4");
 return 0;
}
#endif
`
	if err := os.WriteFile(source, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	include, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-shared", "-I", include, source, "-o", library}
	if runtime.GOOS == "darwin" {
		args[0] = "-dynamiclib"
		arch := "arm64"
		if runtime.GOARCH == "amd64" {
			arch = "x86_64"
		}
		args = append(args, "-arch", arch)
	} else if runtime.GOOS == "linux" {
		args = append([]string{"-fPIC"}, args...)
	}
	if legacy {
		args = append(args, "-DOMIT_BEST")
	}
	if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("compile C ABI fixture: %v: %s", err, out)
	}
	return library
}
func TestDynamicCABI(t *testing.T) {
	path := os.Getenv("URIO_TEST_FIXTURE_LIB")
	if path == "" {
		path = fixtureLibrary(t)
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		child := exec.Command(exe, "-test.run=^TestDynamicCABI$", "-test.v")
		child.Env = append(os.Environ(), "URIO_TEST_FIXTURE_LIB="+path)
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("C ABI subprocess: %v: %s", err, out)
		}
		return // child exit releases Windows' loaded-DLL file lock before TempDir cleanup
	}
	s, err := Open(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := s.Select(t.Context(), "8.8.8.8")
			if err != nil || r.Category != 2 || r.Flags != 65 || r.IP != "8.8.8.8" || r.Reason != "ABI roundtrip" {
				t.Errorf("ABI: %+v %v", r, err)
			}
			choice, err := s.SelectBest(t.Context(), []string{"1.1.1.1", "8.8.8.8"})
			if err != nil || choice.Index != 1 || choice.IP != "8.8.8.8" {
				t.Errorf("concurrent batch ABI: %+v %v", choice, err)
			}
		}()
	}
	wg.Wait()
	choice, err := s.SelectBest(t.Context(), []string{"1.1.1.1", "8.8.8.8"})
	if err != nil || choice.Index != 1 || choice.Category != 2 || choice.IP != "8.8.8.8" || choice.Flags != 65 {
		t.Fatal("batch ABI mapping", choice, err)
	}
	for _, ips := range [][]string{nil, {"error"}, {"bad-index"}, {"bad-ip"}, {"bad-category"}, {"8.8.8.8\x00suffix"}, make([]string, 100001)} {
		if _, err := s.SelectBest(t.Context(), ips); err == nil {
			t.Fatalf("accepted invalid batch of %d IPs", len(ips))
		}
	}
	for _, ip := range []string{"error", "bad-category", "8.8.8.8\x00suffix"} {
		if _, err := s.Select(t.Context(), ip); err == nil {
			t.Fatalf("accepted %q", ip)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Select(ctx, "8.8.8.8"); err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := s.SelectBest(ctx, []string{"8.8.8.8"}); err != context.Canceled {
		t.Fatal(err)
	}
	s.Close()
	s.Close()
	if _, err := s.SelectBest(t.Context(), []string{"8.8.8.8"}); err == nil {
		t.Fatal("batch select after close")
	}
	if _, err := s.Select(t.Context(), "8.8.8.8"); err == nil {
		t.Fatal("select after close")
	}
	config := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(config, []byte(`{"reject":true}`), 0600)
	if _, err := Open(path, config); err == nil || !strings.Contains(err.Error(), "fixture error") {
		t.Fatal("lost thread-local C error", err)
	}
	if _, err := Open(filepath.Join(t.TempDir(), LibraryName()), ""); err == nil {
		t.Fatal("missing library accepted")
	}
}
func TestRealIPSelABI(t *testing.T) {
	path := os.Getenv("URIO_TEST_IPSEL_LIBRARY")
	if path == "" {
		t.Skip("set URIO_TEST_IPSEL_LIBRARY for the Rust dynamic library")
	}
	config := filepath.Join(t.TempDir(), "config.json")
	// No keys/network/budget use; the real ABI still exercises sqlite and Rust.
	cache := filepath.ToSlash(t.TempDir())
	os.WriteFile(config, []byte(`{"offline_only":true,"cache_dir":"`+cache+`"}`), 0600)
	s, err := Open(path, config)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, err := s.Select(t.Context(), "127.0.0.1")
	if err != nil || r.Category != 6 || r.IP != "127.0.0.1" {
		t.Fatal(r, err)
	}
	choice, err := s.SelectBest(t.Context(), []string{"127.0.0.1", "8.8.8.8", "8.8.8.8"})
	if err != nil || choice.Index != 1 || choice.Category != 5 || choice.IP != "8.8.8.8" {
		t.Fatal("real batch ABI", choice, err)
	}
	r, err = s.Select(t.Context(), "8.8.8.8")
	if err != nil || r.Category != 5 {
		t.Fatal(r, err)
	}
}

func TestLegacyLibraryRequiresBatchUpgrade(t *testing.T) {
	path := fixtureLibraryVersion(t, true)
	if _, err := Open(path, ""); err == nil || !strings.Contains(err.Error(), "ipsel_select_best") {
		t.Fatal("missing batch ABI was not reported", err)
	}
}
