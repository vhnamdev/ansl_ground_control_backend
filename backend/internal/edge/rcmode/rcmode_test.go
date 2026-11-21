package rcmode

import "testing"

func TestParseRule(t *testing.T) {
	for _, tc := range []struct {
		in string
		ok bool
	}{
		{"ch5<1300&&ch8>1700", true},
		{"ch7>=1500", true},
		{" ch1 <= 1000 && ch18 > 2000 ", true},
		{"", true}, // disabled
		{"ch0<1000", false},
		{"ch5<<1300", false},
		{"ch5<3000", false},
		{"ch5<700", false},
		{"ch19>1500", false},
		{"foo", false},
		{"ch5<1300&&", false},
		{"ch5=1300", false},
	} {
		_, err := Parse(tc.in)
		if (err == nil) != tc.ok {
			t.Errorf("Parse(%q) err = %v, want ok=%v", tc.in, err, tc.ok)
		}
	}
	if r, _ := Parse(""); r.Enabled() {
		t.Error("empty rule must be disabled")
	}
	if r, _ := Parse("ch5<1300&&ch8>1700"); r.String() != "ch5<1300&&ch8>1700" {
		t.Errorf("String() = %q", r.String())
	}
}

func TestManualEvaluation(t *testing.T) {
	r, err := Parse("ch5<1300&&ch8>1700")
	if err != nil {
		t.Fatal(err)
	}
	ch := func(c5, c8 uint16) []uint16 {
		v := make([]uint16, 8)
		for i := range v {
			v[i] = 1500
		}
		v[4], v[7] = c5, c8
		return v
	}
	if !r.Manual(ch(1000, 1900)) {
		t.Error("ch5=1000 ch8=1900 should be manual")
	}
	if r.Manual(ch(1000, 1500)) {
		t.Error("ch8=1500 should not be manual")
	}
	if r.Manual(ch(1400, 1900)) {
		t.Error("ch5=1400 should not be manual")
	}
	if r.Manual([]uint16{1000, 1500, 1500, 1500, 1000}) {
		t.Error("too few channels must not be manual")
	}
	// 0 and 65535 mean "channel unused" in MAVLink RC_CHANNELS.
	if r.Manual(ch(0, 1900)) || r.Manual(ch(1000, 65535)) {
		t.Error("unused channel values must not count")
	}
	var off Rule
	if off.Manual(ch(1000, 1900)) {
		t.Error("disabled rule is never manual")
	}
	ge, _ := Parse("ch7>=1500")
	if !ge.Manual([]uint16{0, 0, 0, 0, 0, 0, 1500}) {
		t.Error(">= boundary")
	}
}
