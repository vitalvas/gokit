package prometheus

import (
	"time"
)

// Timer measures the time since it was created, for use with an Observer:
//
//	timer := prometheus.NewTimer(histogram)
//	defer timer.ObserveDuration()
type Timer struct {
	begin    time.Time
	observer Observer
}

// NewTimer starts a Timer that reports to o.
func NewTimer(o Observer) *Timer {
	return &Timer{
		begin:    time.Now(),
		observer: o,
	}
}

// ObserveDuration observes the elapsed time in seconds and returns it; a nil
// Observer only returns it.
func (t *Timer) ObserveDuration() time.Duration {
	d := time.Since(t.begin)
	if t.observer != nil {
		t.observer.Observe(d.Seconds())
	}
	return d
}
