// Link type of the network path to the server, and what the edge does when
// that link is lost. Reported in HealthReport.link.

package agent

import (
	"context"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// linkLossHoldAfter is how long after a NATS disconnect the edge commands
// HOLD on a remotely controlled vehicle. Zero: the disconnect handler in
// Agent.Run calls failSafe immediately. The report below is built from this.
const linkLossHoldAfter = time.Duration(0)

const linkInfoTTL = 10 * time.Second

// netSource is everything classification reads from the host; tests inject it.
type netSource struct {
	routeIface func(natsURL string) (string, error) // interface carrying the route to the server
	isWireless func(iface string) bool
	driver     func(iface string) string // kernel driver name, "" if unknown
	ssid       func(iface string) string
}

type linkInfo struct {
	mu   sync.Mutex
	src  *netSource
	at   time.Time
	typ  string
	name string
	ifc  string
}

// lookup returns (type, interface, network name), refreshed at most every linkInfoTTL.
func (l *linkInfo) lookup(natsURL string, now time.Time) (string, string, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.typ != "" && now.Sub(l.at) < linkInfoTTL {
		return l.typ, l.ifc, l.name
	}
	if l.src == nil {
		l.src = hostNetSource()
	}
	l.at, l.typ, l.ifc, l.name = now, "unknown", "", ""
	if ifc, err := l.src.routeIface(natsURL); err == nil && ifc != "" {
		l.ifc = ifc
		l.typ = classifyIface(ifc, l.src)
		if l.typ == "wifi" {
			l.name = l.src.ssid(ifc)
		}
	}
	return l.typ, l.ifc, l.name
}

// classifyIface maps an interface to a link type. A phone's LTE hotspot
// joined over Wi-Fi is "wifi": the edge cannot see the carrier behind it.
func classifyIface(ifc string, s *netSource) string {
	drv := s.driver(ifc)
	switch {
	case strings.HasPrefix(ifc, "wlan"), strings.HasPrefix(ifc, "wl"), s.isWireless(ifc):
		return "wifi"
	case strings.HasPrefix(ifc, "wwan"), strings.HasPrefix(ifc, "ppp"):
		return "lte"
	case drv == "rndis_host" || drv == "ipheth": // USB tether to a phone
		return "lte_tether"
	case drv == "qmi_wwan" || drv == "cdc_mbim" || drv == "option" || drv == "huawei_cdc_ncm": // cellular modem
		return "lte"
	case strings.HasPrefix(ifc, "eth"), strings.HasPrefix(ifc, "en"):
		return "ethernet"
	}
	return "unknown"
}

func hostNetSource() *netSource {
	return &netSource{
		routeIface: routeIface,
		isWireless: func(i string) bool { _, err := os.Stat("/sys/class/net/" + i + "/wireless"); return err == nil },
		driver: func(i string) string {
			p, err := filepath.EvalSymlinks("/sys/class/net/" + i + "/device/driver")
			if err != nil {
				return ""
			}
			return filepath.Base(p)
		},
		ssid: ssidOf,
	}
}

// routeIface finds the interface that owns the local address the kernel
// would use to reach the server (a connected UDP socket sends nothing).
func routeIface(natsURL string) (string, error) {
	host, port := "8.8.8.8", "4222"
	if u, err := url.Parse(natsURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
		if u.Port() != "" {
			port = u.Port()
		}
	}
	c, err := net.DialTimeout("udp", net.JoinHostPort(host, port), time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	local := c.LocalAddr().(*net.UDPAddr).IP
	ifs, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, i := range ifs {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.Equal(local) {
				return i.Name, nil
			}
		}
	}
	return "", os.ErrNotExist
}

// ssidOf reads the joined SSID with iw, then nmcli; "" when neither is available.
func ssidOf(ifc string) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "iw", "dev", ifc, "link").Output(); err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(ln), "SSID: "); ok {
				return v
			}
		}
	}
	if out, err := exec.CommandContext(ctx, "nmcli", "-t", "-f", "active,ssid", "dev", "wifi").Output(); err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(ln, "yes:"); ok {
				return v
			}
		}
	}
	return ""
}

// fillLink sets the link type/interface/name and the edge's lost-link
// behaviour on h.Link, keeping what the adapter already put there (PX4
// failsafe parameters). A non-network label such as "mavlink" is replaced.
func (a *Agent) fillLink(h *urpv1.HealthReport, now time.Time) {
	typ, ifc, name := a.link.lookup(a.cfg.NATSURL, now)
	if typ != "unknown" || h.Link.LinkType == "" || h.Link.LinkType == "mavlink" {
		h.Link.LinkType = typ
	}
	h.Link.InterfaceName, h.Link.NetworkName = ifc, name
	if h.Link.LostLink == nil {
		h.Link.LostLink = &urpv1.LostLinkInfo{}
	}
	ll := h.Link.LostLink
	ll.EdgeAction = "hold"
	ll.EdgeTimeoutMs = uint32(linkLossHoldAfter.Milliseconds())
	ll.EdgeDescription = "On server link loss the edge stops remote (web) control and commands HOLD" +
		"; a lease also ends locally at its expiry."
}
