// Parsing of MAVLink endpoint strings (serial, udp, tcp) into gomavlib endpoints.

package mavlink

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/bluenviron/gomavlib/v3"
)

// ParseEndpoint turns an endpoint URL into a gomavlib endpoint.
//
//	serial:///dev/ttyACM0            Pixhawk USB (baud ignored by USB CDC; default 57600)
//	serial:///dev/ttyUSB0:57600      telemetry radio (SiK)
//	udp://:14550                     listen; PX4 / mavlink-router sends to us
//	udp-client://192.168.1.20:14555  we send first (only once control is enabled)
//	tcp://127.0.0.1:5760             TCP client (e.g. mavlink-router TCP server)
func ParseEndpoint(s string) (gomavlib.EndpointConf, error) {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok || rest == "" {
		return nil, fmt.Errorf("mavlink endpoint %q: want scheme://address", s)
	}
	switch scheme {
	case "serial":
		dev, baud := rest, 57600
		if i := strings.LastIndex(rest, ":"); i > 0 {
			if b, err := strconv.Atoi(rest[i+1:]); err == nil {
				if b <= 0 {
					return nil, fmt.Errorf("mavlink endpoint %q: bad baud rate", s)
				}
				dev, baud = rest[:i], b
			} // else: the colon is part of the device path (e.g. /dev/serial/by-path/...:1.0)
		}
		if !strings.HasPrefix(dev, "/") {
			return nil, fmt.Errorf("mavlink endpoint %q: serial device must be an absolute path", s)
		}
		return gomavlib.EndpointSerial{Device: dev, Baud: baud}, nil
	case "udp", "udp-server":
		return gomavlib.EndpointUDPServer{Address: rest}, nil
	case "udp-client":
		return gomavlib.EndpointUDPClient{Address: rest}, nil
	case "tcp", "tcp-client":
		return gomavlib.EndpointTCPClient{Address: rest}, nil
	default:
		return nil, fmt.Errorf("mavlink endpoint %q: unknown scheme %q (serial, udp, udp-client, tcp)", s, scheme)
	}
}
