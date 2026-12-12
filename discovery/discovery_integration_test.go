package discovery_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/douglascamata/busylib-go/busybar"
	"github.com/douglascamata/busylib-go/discovery"
	"github.com/enbility/zeroconf/v3"
	"github.com/enbility/zeroconf/v3/api"
)

// On macOS, selecting an interface per packet can still use the default
// multicast route. Bind the publisher's outgoing traffic to loopback.
type loopbackFactory struct{ api.ConnectionFactory }

func (f loopbackFactory) CreateIPv4Conn(ifaces []net.Interface) (api.PacketConn, error) {
	conn, err := f.ConnectionFactory.CreateIPv4Conn(ifaces)
	if err != nil {
		return nil, err
	}
	if err := conn.SetMulticastInterface(&ifaces[0]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// Keep real mDNS traffic on this machine, independent of Wi-Fi and VPN routes.
func TestDiscoverLocalAdvertisement(t *testing.T) {
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var loopback []net.Interface
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 && iface.Flags&net.FlagUp != 0 {
			loopback = []net.Interface{iface}
			break
		}
	}
	if len(loopback) == 0 {
		t.Fatal("no active loopback interface")
	}

	id := fmt.Sprintf("busylib-go-test-%d", time.Now().UnixNano())
	server, err := zeroconf.RegisterProxy("busybar-"+id, "_http._tcp", "local.", 80,
		id+".local.", []string{"192.0.2.10", "10.0.4.20", "2001:db8::1"},
		[]string{"name=Discovery Test Bar"}, loopback, zeroconf.TTL(5),
		zeroconf.WithServerConnFactory(loopbackFactory{zeroconf.NewConnectionFactory()}))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Shutdown()

	devices, err := discovery.Discover(context.Background(), discovery.Options{Timeout: 3 * time.Second, Interfaces: loopback})
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range devices {
		if device.ID != id {
			continue
		}
		if device.Name != "Discovery Test Bar" || len(device.Addresses) != 2 {
			t.Fatalf("device = %+v", device)
		}
		usb, ok := device.Address(discovery.Any)
		if !ok || usb != netip.MustParseAddr("10.0.4.20") {
			t.Fatalf("preferred address = %v, %v", usb, ok)
		}
		wifi, ok := device.Address(discovery.WiFi)
		if !ok || wifi != netip.MustParseAddr("192.0.2.10") {
			t.Fatalf("Wi-Fi address = %v, %v", wifi, ok)
		}
		bar, err := busybar.New(busybar.Config{Addr: wifi.String()})
		if err != nil {
			t.Fatal(err)
		}
		if bar.Addr() != "http://192.0.2.10" {
			t.Fatalf("client address = %q", bar.Addr())
		}
		return
	}
	t.Fatalf("local advertisement %q was not discovered; got %+v", id, devices)
}

func TestDiscoverCallerDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := discovery.Discover(ctx, discovery.Options{Timeout: time.Minute})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}
}
