package xlsx

import "testing"

func TestParseScalar(t *testing.T) {
	cases := []struct {
		in   string
		want any
	}{
		{"", nil},
		{"123", int64(123)},
		{"-5", int64(-5)},
		{"0", int64(0)},
		{"3.14", 3.14},
		{"0.5", 0.5},
		{"-0.25", -0.25},
		{"1E-3", 0.001},
		{"1.5e+20", 1.5e20},
		{"0.30000000000000004", 0.30000000000000004},
		{"TRUE", true},
		{"false", false},
		// Text that would change if converted stays text.
		{"00123", "00123"},
		{"007", "007"},
		{"0123456789", "0123456789"},
		{"-007", "-007"},
		{" 42 ", " 42 "},
		{"+33", "+33"},
		{"1.50", "1.50"},
		{"007.5", "007.5"},
		{".5", ".5"},
		{"-0", "-0"},
		{"12345678901234567890", "12345678901234567890"}, // beyond int64 and float64 precision
		{"4111111111111111", int64(4111111111111111)},    // fits int64 exactly
		{"inf", "inf"},
		{"NaN", "NaN"},
		{"0x10", "0x10"},
		{"1_000", "1_000"},
		{"1e", "1e"},
		{"abc", "abc"},
	}
	for _, c := range cases {
		if got := parseScalar(c.in); got != c.want {
			t.Errorf("parseScalar(%q) = %#v (%T), want %#v (%T)", c.in, got, got, c.want, c.want)
		}
	}
}
