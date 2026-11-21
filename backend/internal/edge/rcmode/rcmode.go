// Package rcmode decides from RC channel values whether the person holding
// the transmitter has selected MANUAL (spec §8.1): e.g. "ch5<1300&&ch8>1700"
// = switch on CH5 low and switch on CH8 high. MANUAL overrides every remote
// mode on the edge.
package rcmode

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Channel and pulse limits (MAVLink RC_CHANNELS has 18 channels; real
// pulses are 1000-2000 µs, the margin covers trims).
const (
	maxChannel = 18
	minPulse   = 800
	maxPulse   = 2200
)

type cond struct {
	ch int // 1-based
	op string
	us uint16
}

// Rule is a conjunction of channel conditions. The zero Rule is disabled
// (never MANUAL).
type Rule struct{ conds []cond }

var condRe = regexp.MustCompile(`^ch(\d{1,2})(<=|>=|<|>)(\d{3,4})$`)

// Parse reads "ch<N><op><µs>" conditions joined by "&&". Spaces are
// ignored. "" returns the disabled rule.
func Parse(s string) (Rule, error) {
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return Rule{}, nil
	}
	var r Rule
	for _, part := range strings.Split(s, "&&") {
		m := condRe.FindStringSubmatch(part)
		if m == nil {
			return Rule{}, fmt.Errorf("rc rule %q: %q is not ch<N><op><µs> (op: < > <= >=)", s, part)
		}
		ch, _ := strconv.Atoi(m[1])
		us, _ := strconv.Atoi(m[3])
		if ch < 1 || ch > maxChannel {
			return Rule{}, fmt.Errorf("rc rule %q: channel %d outside 1..%d", s, ch, maxChannel)
		}
		if us < minPulse || us > maxPulse {
			return Rule{}, fmt.Errorf("rc rule %q: %d µs outside %d..%d", s, us, minPulse, maxPulse)
		}
		r.conds = append(r.conds, cond{ch: ch, op: m[2], us: uint16(us)})
	}
	return r, nil
}

// Enabled reports whether the rule can ever select MANUAL.
func (r Rule) Enabled() bool { return len(r.conds) > 0 }

// String returns the canonical form.
func (r Rule) String() string {
	parts := make([]string, len(r.conds))
	for i, c := range r.conds {
		parts[i] = fmt.Sprintf("ch%d%s%d", c.ch, c.op, c.us)
	}
	return strings.Join(parts, "&&")
}

// Manual reports whether every condition holds for channels (index 0 =
// CH1, values in µs). A missing or unused channel (0 or 65535 in MAVLink)
// never satisfies a condition: no signal is not "switch on".
func (r Rule) Manual(channels []uint16) bool {
	if !r.Enabled() {
		return false
	}
	for _, c := range r.conds {
		if c.ch > len(channels) {
			return false
		}
		v := channels[c.ch-1]
		if v == 0 || v == 65535 {
			return false
		}
		var ok bool
		switch c.op {
		case "<":
			ok = v < c.us
		case ">":
			ok = v > c.us
		case "<=":
			ok = v <= c.us
		case ">=":
			ok = v >= c.us
		}
		if !ok {
			return false
		}
	}
	return true
}
