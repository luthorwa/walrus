package runner

import "testing"

func TestAsBool(t *testing.T) {
	cases := []struct {
		in   any
		want bool
	}{
		{true, true},
		{false, false},
		{"true", true},
		{"TRUE", true},
		{"t", true},
		{"1", true},
		{"false", false},
		{"f", false},
		{"0", false},
		{"yes", false},
		{1, false},
		{0, false},
		{nil, false},
	}
	for _, c := range cases {
		if got := asBool(c.in); got != c.want {
			t.Fatalf("asBool(%v) = %v, ожидалось %v", c.in, got, c.want)
		}
	}
}
