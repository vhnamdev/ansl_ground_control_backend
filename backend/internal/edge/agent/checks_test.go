package agent

import (
	"testing"
	"time"
)

func TestRobotChecksRelay(t *testing.T) {
	v, err := parseChecks([]byte(`OCK1{"checks":[{"name":"lidar","ok":true,"msg":"enp88s0 up"},{"name":"ca_link","ok":false,"msg":"serial CLOSED; pf_rx=4"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	var c checksState
	now := time.Now()
	if s := c.status(now); s.Healthy || s.Message != "stale" {
		t.Fatal("no report must be stale and unhealthy", s)
	}
	c.set(v, now)
	s := c.status(now)
	if s.Healthy || s.Message != "lidar=ok:enp88s0 up;ca_link=fail:serial CLOSED  pf_rx 4" {
		t.Fatalf("%+v", s)
	}
	if c.status(now.Add(6*time.Second)).Message != "stale" {
		t.Fatal("old report must go stale")
	}
	for _, bad := range []string{`{"checks":[]}`, `OCK1{"checks":[{"name":"Bad Name","ok":true}]}`, `OCK1{"checks":[]}`, `OCK1nope`} {
		if _, err := parseChecks([]byte(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestMotionCheckCirclingAndStall(t *testing.T) {
	var m motionCheck
	now := time.Now()
	// A 90 deg turn then straight: no warning.
	for i := 0; i < 30; i++ {
		now = now.Add(200 * time.Millisecond)
		m.update(true, 0.2, 0.28, now)
	}
	for i := 0; i < 10; i++ {
		now = now.Add(200 * time.Millisecond)
		m.update(true, 0.2, 0.0, now)
	}
	if len(m.warnings(now)) != 0 {
		t.Fatal("a normal turn warned", m.warnings(now))
	}
	// ugv-202 at 11:49: 0.3 rad/s the same way for 25 s.
	for i := 0; i < 125; i++ {
		now = now.Add(200 * time.Millisecond)
		m.update(true, 0.15, 0.3, now)
	}
	if w := m.warnings(now); len(w) != 1 || w[0][:9] != "steering=" {
		t.Fatal(w)
	}
	// ugv-201 at 11:42: AUTO, 0 m/s.
	var s motionCheck
	for i := 0; i < 70; i++ {
		now = now.Add(200 * time.Millisecond)
		s.update(true, 0.0, 0.0, now)
	}
	if w := s.warnings(now); len(w) != 1 || w[0][:6] != "drive=" {
		t.Fatal(w)
	}
	if len(s.warnings(now.Add(3*time.Minute))) != 0 {
		t.Fatal("warning must expire")
	}
}
