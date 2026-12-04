// Package fakepx4 is a small PX4 stand-in for tests and rehearsals: it
// speaks enough MAVLink for the mavlink adapter (telemetry, RC_CHANNELS, the
// mission protocol, DO_SET_MODE / MISSION_START) and drives through a
// mission at one item per StepEvery. It is not a simulator: use PX4 SITL
// for physics and real failsafe behaviour.
package fakepx4

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

// PX4 custom modes (main << 16 | sub << 24).
const (
	ModeManual  uint32 = 1 << 16
	ModeLoiter  uint32 = 4<<16 | 3<<24
	ModeMission uint32 = 4<<16 | 4<<24
)

// Options configure the fake.
type Options struct {
	// Endpoint the fake uses, e.g. gomavlib.EndpointUDPClient{Address: "127.0.0.1:14550"}
	// towards an adapter listening on udp://:14550.
	Endpoint gomavlib.EndpointConf
	Lat, Lng float64
	// RC channel values in µs (index 0 = CH1); nil = no RC_CHANNELS.
	RC []uint16
	// StepEvery: time per mission item in AUTO.MISSION (default 1 s).
	StepEvery time.Duration
	// CircleRadius > 0: outside a mission, drive a circle of this radius (m)
	// so the map shows motion (cmd/fake-px4).
	CircleRadius float64
	// Fault injection. FailAtItem N > 0: answer item seq N with a mission
	// error. DropAckAfter N > 0: go silent after N items of an upload.
	FailAtItem   int
	DropAckAfter int
	// Params the fake answers PARAM_REQUEST_READ / PARAM_SET for (REAL32).
	Params map[string]float32
	// ParamTypes defaults to REAL32; INT32 uses PX4 bytewise wire encoding.
	ParamTypes map[string]common.MAV_PARAM_TYPE
	// IgnoreParamSet echoes the old value instead of accepting this parameter.
	IgnoreParamSet string
	// Logs are PX4 ULog payloads keyed by MAVLink log id.
	Logs map[uint16][]byte
	// DropLogPacketOnce drops the first LOG_DATA frame at each listed offset.
	DropLogPacketOnce map[uint32]bool
	// LogEntryInterval delays each LOG_ENTRY, like PX4 reading an SD card.
	LogEntryInterval time.Duration
}

// PX4 is a running fake.
type PX4 struct {
	o    Options
	node *gomavlib.Node
	stop chan struct{}
	done sync.WaitGroup

	mu               sync.Mutex
	armed            bool
	mode             uint32
	rc               []uint16
	items            []common.MessageMissionItemInt
	upload           []common.MessageMissionItemInt
	expect           int // items expected in the current upload (0 = none)
	received         int
	silent           bool
	cur              int
	stepAt           time.Time
	start            time.Time
	params           map[string]float32
	droppedLogPacket map[uint32]bool
	calCmds          []common.MessageCommandLong
	rebootCmds       []common.MessageCommandLong
	paramSets        []common.MessageParamSet
	paramReads       map[string]int
}

// New starts the fake.
func New(o Options) (*PX4, error) {
	if o.Endpoint == nil {
		return nil, errors.New("fakepx4: Endpoint is required")
	}
	if o.StepEvery <= 0 {
		o.StepEvery = time.Second
	}
	p := &PX4{o: o, mode: ModeManual, rc: o.RC, stop: make(chan struct{}), start: time.Now(), params: map[string]float32{}, paramReads: map[string]int{}, droppedLogPacket: map[uint32]bool{}}
	for k, v := range o.Params {
		p.params[k] = v
	}
	p.node = &gomavlib.Node{
		Endpoints:        []gomavlib.EndpointConf{o.Endpoint},
		Dialect:          common.Dialect,
		OutVersion:       gomavlib.V2,
		OutSystemID:      1,
		OutComponentID:   1,
		HeartbeatDisable: true,
	}
	if err := p.node.Initialize(); err != nil {
		return nil, err
	}
	p.done.Add(2)
	go p.recv()
	go p.loop()
	return p, nil
}

// Close stops the fake.
func (p *PX4) Close() {
	close(p.stop)
	p.node.Close()
	p.done.Wait()
}

// SetArmed is the test hook for the safety switch / RC arm.
func (p *PX4) SetArmed(v bool) { p.mu.Lock(); p.armed = v; p.mu.Unlock() }

// SetMode forces the custom mode (as if changed by the RC mode switch or QGC).
func (p *PX4) SetMode(m uint32) { p.mu.Lock(); p.mode = m; p.mu.Unlock() }

// SetRC changes the RC channel values (nil stops RC_CHANNELS).
func (p *PX4) SetRC(ch []uint16) { p.mu.Lock(); p.rc = ch; p.mu.Unlock() }

// Mode returns the current custom mode.
func (p *PX4) Mode() uint32 { p.mu.Lock(); defer p.mu.Unlock(); return p.mode }

// Items returns the stored mission.
func (p *PX4) Items() []common.MessageMissionItemInt {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]common.MessageMissionItemInt(nil), p.items...)
}

func (p *PX4) write(m message.Message) { _ = p.node.WriteMessageAll(m) }

func (p *PX4) ack(t common.MAV_MISSION_RESULT) {
	p.write(&common.MessageMissionAck{TargetSystem: 254, TargetComponent: 191, Type: t, MissionType: common.MAV_MISSION_TYPE_MISSION})
}

func (p *PX4) recv() {
	defer p.done.Done()
	for evt := range p.node.Events() {
		f, ok := evt.(*gomavlib.EventFrame)
		if !ok {
			continue
		}
		p.handle(f.Message())
	}
}

func (p *PX4) handle(msg message.Message) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch m := msg.(type) {
	case *common.MessageLogRequestList:
		last := uint16(0)
		for id := range p.o.Logs {
			if id > last {
				last = id
			}
		}
		if len(p.o.Logs) == 0 {
			p.write(&common.MessageLogEntry{Id: 0, NumLogs: 0})
			return
		}
		send := func() {
			for id, data := range p.o.Logs {
				p.write(&common.MessageLogEntry{Id: id, NumLogs: uint16(len(p.o.Logs)), LastLogNum: last, TimeUtc: uint32(time.Now().Unix()), Size: uint32(len(data))})
				if p.o.LogEntryInterval > 0 {
					select {
					case <-time.After(p.o.LogEntryInterval):
					case <-p.stop:
						return
					}
				}
			}
		}
		if p.o.LogEntryInterval > 0 {
			go send()
		} else {
			send()
		}
	case *common.MessageLogRequestData:
		data, ok := p.o.Logs[m.Id]
		if !ok {
			return
		}
		end := min(uint64(m.Ofs)+uint64(m.Count), uint64(len(data)))
		for ofs := uint64(m.Ofs); ofs < end; ofs += 90 {
			if p.o.DropLogPacketOnce[uint32(ofs)] && !p.droppedLogPacket[uint32(ofs)] {
				p.droppedLogPacket[uint32(ofs)] = true
				continue
			}
			n := min(90, int(end-ofs))
			var payload [90]uint8
			copy(payload[:], data[ofs:ofs+uint64(n)])
			p.write(&common.MessageLogData{Id: m.Id, Ofs: uint32(ofs), Count: uint8(n), Data: payload})
		}
	case *common.MessageLogRequestEnd:
		// Nothing to resume in the fake.
	case *common.MessageMissionClearAll:
		p.items, p.cur = nil, 0
		p.ack(common.MAV_MISSION_ACCEPTED)
	case *common.MessageMissionCount:
		p.upload, p.expect, p.received, p.silent = make([]common.MessageMissionItemInt, 0, m.Count), int(m.Count), 0, false
		if m.Count == 0 {
			p.items, p.expect = nil, 0
			p.ack(common.MAV_MISSION_ACCEPTED)
			return
		}
		p.write(&common.MessageMissionRequestInt{TargetSystem: 254, TargetComponent: 191, Seq: 0})
	case *common.MessageMissionItemInt:
		if p.expect == 0 || p.silent || int(m.Seq) != len(p.upload) {
			return
		}
		p.received++
		if p.o.DropAckAfter > 0 && p.received > p.o.DropAckAfter {
			p.silent = true
			return
		}
		if p.o.FailAtItem > 0 && int(m.Seq) == p.o.FailAtItem {
			p.expect = 0
			p.ack(common.MAV_MISSION_ERROR)
			return
		}
		p.upload = append(p.upload, *m)
		if len(p.upload) == p.expect {
			p.items, p.expect, p.cur = p.upload, 0, 0
			p.ack(common.MAV_MISSION_ACCEPTED)
			return
		}
		p.write(&common.MessageMissionRequestInt{TargetSystem: 254, TargetComponent: 191, Seq: uint16(len(p.upload))})
	case *common.MessageMissionRequestList:
		p.write(&common.MessageMissionCount{TargetSystem: 254, TargetComponent: 191, Count: uint16(len(p.items))})
	case *common.MessageMissionRequestInt:
		if int(m.Seq) < len(p.items) {
			it := p.items[m.Seq]
			it.TargetSystem, it.TargetComponent = 254, 191
			p.write(&it)
		}
	case *common.MessageParamRequestRead:
		p.paramReads[m.ParamId]++
		if v, ok := p.params[m.ParamId]; ok {
			p.paramValue(m.ParamId, v)
		}
	case *common.MessageParamSet:
		if _, ok := p.params[m.ParamId]; ok {
			p.paramSets = append(p.paramSets, *m)
			if p.o.IgnoreParamSet != m.ParamId {
				if m.ParamType == common.MAV_PARAM_TYPE_INT32 {
					p.params[m.ParamId] = float32(int32(math.Float32bits(m.ParamValue)))
				} else {
					p.params[m.ParamId] = m.ParamValue
				}
			}
			p.paramValue(m.ParamId, p.params[m.ParamId])
		}
	case *common.MessageCommandLong:
		res := common.MAV_RESULT_ACCEPTED
		switch m.Command {
		case common.MAV_CMD_DO_SET_MODE:
			p.mode = uint32(m.Param2)<<16 | uint32(m.Param3)<<24
		case common.MAV_CMD_MISSION_START:
			if len(p.items) == 0 {
				res = common.MAV_RESULT_DENIED
			} else {
				p.mode, p.stepAt = ModeMission, time.Now()
			}
		case common.MAV_CMD_PREFLIGHT_REBOOT_SHUTDOWN:
			p.rebootCmds = append(p.rebootCmds, *m)
			p.start = time.Now()
		case common.MAV_CMD_PREFLIGHT_CALIBRATION:
			p.calCmds = append(p.calCmds, *m)
			res = common.MAV_RESULT_IN_PROGRESS // PX4 answers a calibration with IN_PROGRESS, then the result later
		default:
			res = common.MAV_RESULT_UNSUPPORTED
		}
		p.write(&common.MessageCommandAck{Command: m.Command, Result: res, TargetSystem: 254, TargetComponent: 191})
		p.heartbeat() // the new mode shows at once
	}
}

// paramValue answers with one parameter. Callers hold p.mu.
func (p *PX4) paramValue(name string, v float32) {
	kind := p.o.ParamTypes[name]
	if kind == 0 {
		kind = common.MAV_PARAM_TYPE_REAL32
	}
	if kind == common.MAV_PARAM_TYPE_INT32 {
		v = math.Float32frombits(uint32(int32(v)))
	}
	p.write(&common.MessageParamValue{ParamId: name, ParamValue: v, ParamType: kind,
		ParamCount: uint16(len(p.params)), ParamIndex: 0})
}

// CalibrationCommands returns the PREFLIGHT_CALIBRATION commands received.
func (p *PX4) CalibrationCommands() []common.MessageCommandLong {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]common.MessageCommandLong(nil), p.calCmds...)
}

// StatusText sends a STATUSTEXT line like PX4's "[cal] progress 40".
func (p *PX4) StatusText(text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.write(&common.MessageStatustext{Severity: common.MAV_SEVERITY_INFO, Text: text})
}

// Param returns a parameter's current value.
func (p *PX4) Param(name string) float32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.params[name]
}

// heartbeat sends HEARTBEAT with the current mode. Callers hold p.mu.
func (p *PX4) heartbeat() {
	base := common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED
	if p.armed {
		base |= common.MAV_MODE_FLAG_SAFETY_ARMED
	}
	p.write(&common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4,
		BaseMode: base, CustomMode: p.mode, SystemStatus: common.MAV_STATE_ACTIVE, MavlinkVersion: 3})
}

func (p *PX4) loop() {
	defer p.done.Done()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for i := 0; ; i++ {
		select {
		case <-p.stop:
			return
		case <-t.C:
		}
		p.mu.Lock()
		now := time.Now()
		// Mission progress.
		if p.mode == ModeMission && p.armed && len(p.items) > 0 && now.Sub(p.stepAt) >= p.o.StepEvery {
			p.stepAt = now
			p.write(&common.MessageMissionItemReached{Seq: uint16(p.cur)})
			if p.cur+1 >= len(p.items) {
				p.mode = ModeLoiter // mission complete: PX4 loiters
			} else {
				p.cur++
			}
		}
		if i%10 == 0 {
			p.heartbeat()
		}
		if i%2 == 0 {
			lat, lng, hdg := p.position(now)
			p.write(&common.MessageGlobalPositionInt{TimeBootMs: uint32(now.Sub(p.start).Milliseconds()),
				Lat: int32(lat * 1e7), Lon: int32(lng * 1e7), Hdg: uint16(hdg * 100)})
			p.write(&common.MessageGpsRawInt{FixType: common.GPS_FIX_TYPE_3D_FIX, SatellitesVisible: 14, Eph: 90})
			p.write(&common.MessageAttitude{Yaw: float32(hdg * math.Pi / 180)})
			if len(p.items) > 0 {
				p.write(&common.MessageMissionCurrent{Seq: uint16(p.cur), Total: uint16(len(p.items))})
			}
			if p.rc != nil {
				var ch [18]uint16
				copy(ch[:], p.rc)
				p.write(&common.MessageRcChannels{Chancount: uint8(len(p.rc)), Chan1Raw: ch[0], Chan2Raw: ch[1], Chan3Raw: ch[2],
					Chan4Raw: ch[3], Chan5Raw: ch[4], Chan6Raw: ch[5], Chan7Raw: ch[6], Chan8Raw: ch[7], Chan9Raw: ch[8],
					Chan10Raw: ch[9], Chan11Raw: ch[10], Chan12Raw: ch[11], Chan13Raw: ch[12], Chan14Raw: ch[13],
					Chan15Raw: ch[14], Chan16Raw: ch[15], Chan17Raw: ch[16], Chan18Raw: ch[17], Rssi: 200})
			}
		}
		p.mu.Unlock()
	}
}

// position: at the current mission item when in a mission, else on the
// circle (or at the start point). Callers hold p.mu.
func (p *PX4) position(now time.Time) (lat, lng, hdg float64) {
	if len(p.items) > 0 && (p.mode == ModeMission || p.mode == ModeLoiter) {
		it := p.items[p.cur]
		if it.X != 0 || it.Y != 0 {
			return float64(it.X) / 1e7, float64(it.Y) / 1e7, 0
		}
	}
	if p.o.CircleRadius <= 0 {
		return p.o.Lat, p.o.Lng, 0
	}
	th := now.Sub(p.start).Seconds() / p.o.CircleRadius // 1 m/s
	e, n := p.o.CircleRadius*math.Cos(th), p.o.CircleRadius*math.Sin(th)
	hdg = math.Mod(math.Atan2(-math.Sin(th), math.Cos(th))*180/math.Pi+360, 360)
	return p.o.Lat + n/111_320, p.o.Lng + e/(111_320*math.Cos(p.o.Lat*math.Pi/180)), hdg
}

// NavigationTraffic returns copies of profile writes, explicit reads and reboot requests.
func (p *PX4) NavigationTraffic() ([]common.MessageParamSet, map[string]int, []common.MessageCommandLong) {
	p.mu.Lock()
	defer p.mu.Unlock()
	reads := map[string]int{}
	for name, n := range p.paramReads {
		reads[name] = n
	}
	return append([]common.MessageParamSet(nil), p.paramSets...), reads, append([]common.MessageCommandLong(nil), p.rebootCmds...)
}
