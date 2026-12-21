package agent

import (
	"errors"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func src(ifc string, wireless bool, drv, ssid string) *netSource {
	return &netSource{
		routeIface: func(string) (string, error) { return ifc, nil },
		isWireless: func(string) bool { return wireless },
		driver:     func(string) string { return drv },
		ssid:       func(string) string { return ssid },
	}
}

func TestClassifyIface(t *testing.T) {
	for _, c := range []struct {
		ifc, drv string
		wireless bool
		want     string
	}{
		{"wlan0", "", false, "wifi"}, {"wlp3s0", "", false, "wifi"}, {"foo0", "", true, "wifi"},
		{"eth0", "", false, "ethernet"}, {"enp2s0", "r8169", false, "ethernet"}, {"enx00e04c", "cdc_ether", false, "ethernet"},
		{"wwan0", "", false, "lte"}, {"ppp0", "", false, "lte"}, {"enx1", "qmi_wwan", false, "lte"},
		{"usb0", "rndis_host", false, "lte_tether"}, {"enx2", "ipheth", false, "lte_tether"},
		{"usb1", "", false, "unknown"}, {"tailscale0", "", false, "unknown"},
	} {
		if got := classifyIface(c.ifc, src(c.ifc, c.wireless, c.drv, "")); got != c.want {
			t.Errorf("%s/%s -> %s, want %s", c.ifc, c.drv, got, c.want)
		}
	}
}

func TestLookupWifiSSIDAndCache(t *testing.T) {
	var l linkInfo
	n := 0
	s := src("wlan0", true, "", "PhoneHotspot")
	s.routeIface = func(string) (string, error) { n++; return "wlan0", nil }
	l.src = s
	now := time.Now()
	typ, ifc, name := l.lookup("nats://x:4222", now)
	if typ != "wifi" || ifc != "wlan0" || name != "PhoneHotspot" {
		t.Fatalf("%s %s %s", typ, ifc, name)
	}
	l.lookup("nats://x:4222", now.Add(time.Second))
	if n != 1 {
		t.Fatalf("not cached: %d", n)
	}
	l.lookup("nats://x:4222", now.Add(linkInfoTTL+time.Second))
	if n != 2 {
		t.Fatalf("not refreshed: %d", n)
	}
}

func TestLookupNoRouteIsUnknownAndFillLink(t *testing.T) {
	s := src("", false, "", "")
	s.routeIface = func(string) (string, error) { return "", errors.New("no route") }
	a := &Agent{}
	a.link.src = s
	h := &urpv1.HealthReport{Link: &urpv1.LinkMetrics{LinkType: "mavlink", LostLink: &urpv1.LostLinkInfo{Px4Params: []*urpv1.FailsafeParam{{Name: "NAV_RCL_ACT"}}}}}
	a.fillLink(h, time.Now())
	ll := h.Link.LostLink
	if h.Link.LinkType != "unknown" || ll.EdgeAction != "hold" || ll.EdgeTimeoutMs != 0 || len(ll.Px4Params) != 1 {
		t.Fatalf("%v", h.Link)
	}
}
