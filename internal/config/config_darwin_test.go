//go:build darwin

package config

import (
	"path/filepath"
	"testing"
)

func TestMacOSExampleAndTUNNames(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	c.TUN.Enabled = true
	if c.TUN.Name != "utun" {
		t.Fatal("example overrides platform default", c.TUN.Name)
	}
	for _, name := range []string{"utun", "utun0", "utun123"} {
		c.TUN.Name = name
		if err := c.Validate("run"); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, name := range []string{"urio", "en0", "utun-1", "utun65535", "utunx"} {
		c.TUN.Name = name
		if c.Validate("run") == nil {
			t.Fatal("bad macOS device name accepted", name)
		}
	}
}
