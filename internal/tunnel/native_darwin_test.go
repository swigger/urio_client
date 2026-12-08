//go:build darwin

package tunnel

import (
	"bytes"
	"encoding/binary"
	"testing"

	tun "github.com/metacubex/sing-tun"
)

type darwinPacketDevice struct {
	tun.Tun
	read, written []byte
}

func (d *darwinPacketDevice) Read(p []byte) (int, error) { return copy(p, d.read), nil }
func (d *darwinPacketDevice) Write(p []byte) (int, error) {
	d.written = append([]byte(nil), p...)
	return len(p), nil
}
func TestMacOSUTUNPacketFraming(t *testing.T) {
	for _, test := range []struct {
		version byte
		family  uint32
	}{{4, 2}, {6, 30}} {
		packet := make([]byte, 40)
		packet[0] = test.version << 4
		frame := make([]byte, len(packet)+4)
		binary.BigEndian.PutUint32(frame, test.family)
		copy(frame[4:], packet)
		device := &darwinPacketDevice{read: frame}
		native := &Native{dev: device, Errors: make(chan error, 1)}
		buffer := make([]byte, 65535)
		n, err := native.ReadPacket(buffer)
		if err != nil || !bytes.Equal(buffer[:n], packet) {
			t.Fatal("utun header leaked into IP packet", n, err)
		}
		native.WritePacket(packet)
		if !bytes.Equal(device.written, frame) {
			t.Fatal("incorrect utun family/header")
		}
		device.read = []byte{0, 0, 0}
		if _, err := native.ReadPacket(buffer); err == nil {
			t.Fatal("accepted short utun header")
		}
		native.WritePacket(nil)
		select {
		case <-native.Errors:
		default:
			t.Fatal("empty packet not rejected")
		}
	}
}
