package mavlink

import (
	"context"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
	"math"
	"testing"
	"time"

	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/mavlink/fakepx4"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
)

func TestGPSQualificationAndContinuity(t *testing.T) {
	a, _ := newTestAdapter()
	a.cfg.NavAuto, a.cfg.ExternalVisionSend = true, true
	start := time.Unix(1800000000, 0)
	now := start
	a.now = func() time.Time { return now }
	a.v.sysID = 1
	good := common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_3D_FIX, SatellitesVisible: 8, HAcc: 2000}
	for _, bad := range []common.MessageGpsRawInt{
		{FixType: common.GPS_FIX_TYPE_2D_FIX, SatellitesVisible: 8, HAcc: 1000},
		{FixType: common.GPS_FIX_TYPE_3D_FIX, SatellitesVisible: 7, HAcc: 1000},
		{FixType: common.GPS_FIX_TYPE_3D_FIX, SatellitesVisible: 255, HAcc: 1000},
		{FixType: common.GPS_FIX_TYPE_3D_FIX, SatellitesVisible: 8, HAcc: 2001},
		{FixType: common.GPS_FIX_TYPE_3D_FIX, SatellitesVisible: 8, Eph: 201},
	} {
		if goodGPS(&bad) {
			t.Fatalf("bad GPS qualified: %+v", bad)
		}
	}
	if !goodGPS(&good) {
		t.Fatal("2m should qualify")
	}
	fallback := good
	fallback.HAcc = 0
	fallback.Eph = 200
	if !goodGPS(&fallback) {
		t.Fatal("eph fallback should qualify")
	}
	a.Handle(1, 1, &good)
	now = start.Add(2 * time.Second)
	if a.NavigationState().GPSGoodSince != start {
		t.Fatal("2s freshness boundary")
	}
	now = now.Add(time.Nanosecond)
	if !a.NavigationState().GPSGoodSince.IsZero() {
		t.Fatal("stale GPS qualified")
	}
	a.Handle(1, 1, &good)
	if a.NavigationState().GPSGoodSince != now {
		t.Fatal("gap failed to reset dwell")
	}
	good.HAcc = 2001
	a.Handle(1, 1, &good)
	if !a.NavigationState().GPSGoodSince.IsZero() {
		t.Fatal("bad sample failed to reset dwell")
	}
}

func TestGPSBadSinceTracksReceivedBadSamples(t *testing.T) {
	a, _ := newTestAdapter()
	a.cfg.NavAuto, a.cfg.ExternalVisionSend = true, true
	now := time.Unix(1800000000, 0)
	a.now = func() time.Time { return now }
	a.v.sysID = 1
	if s := a.NavigationState(); s.GPSSeen || !s.GPSBadSince.IsZero() {
		t.Fatal("no GPS received yet must not look bad")
	}
	bad := common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_NO_FIX}
	a.Handle(1, 1, &bad)
	first := now
	now = now.Add(5 * time.Second)
	a.Handle(1, 1, &bad)
	if s := a.NavigationState(); !s.GPSSeen || s.GPSBadSince != first {
		t.Fatalf("bad run start %v", s.GPSBadSince)
	}
	a.Handle(1, 1, &common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_3D_FIX, SatellitesVisible: 8, HAcc: 1000})
	if !a.NavigationState().GPSBadSince.IsZero() {
		t.Fatal("good sample must end the bad run")
	}
}

func TestResetNavigationClearsGPSBadSince(t *testing.T) {
	a, _ := newTestAdapter()
	a.v.gpsBadSince = time.Unix(1800000000, 0)
	a.mu.Lock()
	a.resetNavigation()
	a.mu.Unlock()
	if !a.v.gpsBadSince.IsZero() {
		t.Fatal("reset kept bad run")
	}
}

func navFakeOptions() fakepx4.Options {
	p, _ := navigationProfile("gps")
	o := fakepx4.Options{Params: map[string]float32{}, ParamTypes: map[string]common.MAV_PARAM_TYPE{}}
	for _, v := range p {
		o.Params[v.name] = v.value
		o.ParamTypes[v.name] = v.kind
	}
	return o
}

func TestNavigationProfilesAgainstPX4(t *testing.T) {
	for _, profile := range []string{"slam", "gps"} {
		t.Run(profile, func(t *testing.T) {
			r := newRig(t, Config{NavAuto: true, ExternalVisionSend: true}, navFakeOptions())
			waitFor(t, 3*time.Second, "initial GPS profile", func() bool { return r.a.NavigationState().Profile == "gps" })
			if err := r.a.ApplyNavigationProfile(context.Background(), profile, "test"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, time.Second, "reboot request", func() bool { _, _, commands := r.px4.NavigationTraffic(); return len(commands) == 1 })
			sets, reads, reboots := r.px4.NavigationTraffic()
			if len(sets) != 8 || len(reboots) != 1 || reboots[0].Param1 != 1 {
				t.Fatalf("writes=%d reboots=%v", len(sets), reboots)
			}
			expected, _ := navigationProfile(profile)
			for index, want := range expected {
				got := sets[index]
				if got.ParamId != want.name || got.ParamType != want.kind || r.px4.Param(want.name) != want.value || reads[want.name] < 1 {
					t.Fatalf("parameter %s: wire=%+v value=%g reads=%d", want.name, got, r.px4.Param(want.name), reads[want.name])
				}
			}
			waitFor(t, 3*time.Second, "profile rediscovery after reboot", func() bool { return r.a.NavigationState().Profile == profile && r.a.NavigationState().Ready })
		})
	}
}

func TestNavigationFailureDoesNotReboot(t *testing.T) {
	o := navFakeOptions()
	o.IgnoreParamSet = "EKF2_HGT_REF"
	r := newRig(t, Config{NavAuto: true, ExternalVisionSend: true}, o)
	waitFor(t, 3*time.Second, "initial profile", func() bool { return r.a.NavigationState().Profile == "gps" })
	if err := r.a.ApplyNavigationProfile(context.Background(), "slam", "test"); err == nil {
		t.Fatal("failed readback accepted")
	}
	_, _, reboots := r.px4.NavigationTraffic()
	if len(reboots) != 0 {
		t.Fatal("reboot after failed profile")
	}
	r.a.mu.Lock()
	h := r.a.navigationHealth()
	r.a.mu.Unlock()
	if h.Healthy || len(h.Message) < 8 || h.Message[:8] != "failed: " {
		t.Fatalf("health=%v", h)
	}
}

func TestNavigationArmedBlocksWrites(t *testing.T) {
	r := newRig(t, Config{NavAuto: true, ExternalVisionSend: true}, navFakeOptions())
	r.px4.SetArmed(true)
	waitFor(t, 2*time.Second, "armed", func() bool { return r.a.NavigationState().Armed })
	if err := r.a.ApplyNavigationProfile(context.Background(), "slam", "test"); err == nil {
		t.Fatal("armed switch accepted")
	}
	sets, _, reboots := r.px4.NavigationTraffic()
	if len(sets) != 0 || len(reboots) != 0 {
		t.Fatal("wrote while armed")
	}
}

func TestNavigationEVGating(t *testing.T) {
	for _, profile := range []string{"gps", "unknown", "slam"} {
		t.Run(profile, func(t *testing.T) {
			r := newEVRig(true, &adapter.ExternalVisionOrigin{Lat: 21, Lon: 105})
			r.a.cfg.NavAuto = true
			r.a.nav.profile = profile
			r.a.v.linkUp = true
			r.a.v.lastHB = r.a.now()
			if err := r.a.SendExternalVision(adapter.ExternalVisionSample{}); err != nil {
				t.Fatal(err)
			}
			if profile == "slam" {
				if len(r.sent) != 2 {
					t.Fatal("SLAM did not send origin and odometry")
				}
			} else if len(r.sent) != 0 {
				t.Fatal("forwarded EV or origin outside SLAM")
			}
			r.sent = nil
			r.a.nav.switching = true
			_ = r.a.SendExternalVision(adapter.ExternalVisionSample{})
			if len(r.sent) != 0 {
				t.Fatal("EV during switch")
			}
		})
	}
}

func TestNavigationDiscoveryResetsOnReconnect(t *testing.T) {
	a, _ := newTestAdapter()
	a.cfg.NavAuto, a.cfg.ExternalVisionSend = true, true
	a.nav.profile, a.nav.known = "slam", true
	a.v.linkUp = false
	epoch := a.nav.epoch
	a.Handle(1, 1, &common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4})
	if a.NavigationState().Profile != "unknown" || a.NavigationState().Epoch == epoch {
		t.Fatal("retained profile on reconnect")
	}
	a.Handle(1, 1, &common.MessageParamValue{ParamId: "EKF2_GPS_CTRL", ParamType: common.MAV_PARAM_TYPE_INT32, ParamValue: parameterWire(7, common.MAV_PARAM_TYPE_INT32)})
	if a.NavigationState().Profile != "gps" {
		t.Fatal("failed to decode PX4 INT32")
	}
}

// Exercise the entire profile transaction without sockets as well. The fake PX4
// integration tests above cover MAVLink transport; this peer injects protocol replies.
func TestNavigationTransaction(t *testing.T) {
	for _, scenario := range []string{"slam", "gps", "readback failure", "arm mid-write", "reconnect mid-write", "cancel", "reboot denied"} {
		t.Run(scenario, func(t *testing.T) {
			a, _ := newTestAdapter()
			a.cfg.NavAuto, a.cfg.ExternalVisionSend = true, true
			a.v.sysID, a.v.linkUp, a.v.lastHB = 1, true, a.now()
			a.nav.profile, a.nav.known = "gps", true
			a.navigationBoot(5000)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// Expected values come directly from the requested PX4 profiles.
			values := map[string]float32{"EKF2_GPS_CTRL": 7, "EKF2_MAG_TYPE": 1, "EKF2_HGT_REF": 1, "EKF2_EV_CTRL": 15, "EKF2_EV_DELAY": 0, "NAV_ACC_RAD": 0.3, "EKF2_NOAID_TOUT": 5000000, "SYS_HAS_GPS": 1}
			target := map[string]float32{"EKF2_GPS_CTRL": 0, "EKF2_MAG_TYPE": 5, "EKF2_HGT_REF": 3, "EKF2_EV_CTRL": 11, "EKF2_EV_DELAY": 80, "NAV_ACC_RAD": 0.4, "EKF2_NOAID_TOUT": 3000000, "SYS_HAS_GPS": 0}
			profile := "slam"
			if scenario == "gps" {
				profile = "gps"
				target = values
			}
			sets, reads, reboots := 0, 0, 0
			reply := func(name string, kind common.MAV_PARAM_TYPE) {
				a.inbox <- &common.MessageParamValue{ParamId: name, ParamValue: parameterWire(values[name], kind), ParamType: kind}
			}
			kinds := map[string]common.MAV_PARAM_TYPE{}
			a.ev.write = func(msg message.Message) error {
				switch m := msg.(type) {
				case *common.MessageParamSet:
					sets++
					wantKind := common.MAV_PARAM_TYPE_INT32
					if m.ParamId == "EKF2_EV_DELAY" || m.ParamId == "NAV_ACC_RAD" {
						wantKind = common.MAV_PARAM_TYPE_REAL32
					}
					if m.ParamType != wantKind {
						t.Fatalf("wrong type for %s: %s", m.ParamId, m.ParamType)
					}
					got := m.ParamValue
					if m.ParamType == common.MAV_PARAM_TYPE_INT32 {
						got = float32(int32(math.Float32bits(got)))
					}
					if got != target[m.ParamId] {
						t.Fatalf("%s=%g want %g", m.ParamId, got, target[m.ParamId])
					}
					kinds[m.ParamId] = m.ParamType
					if scenario != "readback failure" || m.ParamId != "EKF2_HGT_REF" {
						values[m.ParamId] = got
					}
					reply(m.ParamId, m.ParamType)
				case *common.MessageParamRequestRead:
					reads++
					reply(m.ParamId, kinds[m.ParamId])
					if reads == 1 {
						switch scenario {
						case "arm mid-write":
							a.v.armed = true
						case "reconnect mid-write":
							a.resetNavigation()
						case "cancel":
							cancel()
						}
					}
				case *common.MessageCommandLong:
					if m.Command != common.MAV_CMD_PREFLIGHT_REBOOT_SHUTDOWN || m.Param1 != 1 {
						t.Fatalf("unexpected command %+v", m)
					}
					if reads != 8 || sets != 8 {
						t.Fatalf("reboot before all readbacks: sets=%d reads=%d", sets, reads)
					}
					reboots++
					result := common.MAV_RESULT_ACCEPTED
					if scenario == "reboot denied" {
						result = common.MAV_RESULT_DENIED
					}
					a.inbox <- &common.MessageCommandAck{Command: m.Command, Result: result}
				default:
					t.Fatalf("unexpected message %T", msg)
				}
				return nil
			}
			err := a.ApplyNavigationProfile(ctx, profile, "test reason")
			success := scenario == "slam" || scenario == "gps"
			if success {
				if err != nil || reboots != 1 {
					t.Fatalf("err=%v reboots=%d", err, reboots)
				}
				if a.NavigationState().Ready {
					t.Fatal("EV enabled before reboot evidence")
				}
				a.navigationBoot(100)
				a.onNavigationParam(&common.MessageParamValue{ParamId: "EKF2_GPS_CTRL", ParamValue: parameterWire(target["EKF2_GPS_CTRL"], common.MAV_PARAM_TYPE_INT32), ParamType: common.MAV_PARAM_TYPE_INT32})
				if got := a.NavigationState(); !got.Ready || got.Profile != profile {
					t.Fatalf("did not rediscover profile: %+v", got)
				}
			} else {
				if err == nil || (scenario != "reboot denied" && reboots != 0) {
					t.Fatalf("err=%v reboots=%d", err, reboots)
				}
				if a.navigationHealth().Healthy {
					t.Fatal("failed switch healthy")
				}
				if scenario == "arm mid-write" && sets != 1 {
					t.Fatalf("wrote after armed: %d", sets)
				}
			}
			event := <-a.events
			if event.Code != "nav.source" || event.Severity != urpv1.Severity_SEVERITY_WARNING || event.Attributes["from"] != "gps" || event.Attributes["to"] != profile || event.Attributes["reason"] != "test reason" {
				t.Fatalf("event=%+v", event)
			}
		})
	}
}
