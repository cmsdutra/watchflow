package core

import (
	"testing"
	"time"
)

func TestHumanDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{30 * time.Second, "menos de 1min"},
		{45*time.Minute + 59*time.Second, "45min"},
		{3*time.Hour + 10*time.Minute, "3h 10min"},
		{46*time.Hour + 27*time.Minute, "1d 22h"},
	}
	for _, c := range cases {
		if got := humanDuration(c.in); got != c.want {
			t.Errorf("humanDuration(%v) = %q, esperado %q", c.in, got, c.want)
		}
	}
}
