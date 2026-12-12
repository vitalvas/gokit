package prometheus

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestTimer(t *testing.T) {
	t.Run("observes elapsed seconds", func(t *testing.T) {
		var observed float64
		timer := NewTimer(ObserverFunc(func(v float64) { observed = v }))
		time.Sleep(time.Millisecond)
		d := timer.ObserveDuration()
		assert.GreaterOrEqual(t, d, time.Millisecond)
		assert.Equal(t, d.Seconds(), observed)
	})
	t.Run("nil observer only returns duration", func(t *testing.T) {
		timer := NewTimer(nil)
		time.Sleep(time.Millisecond)
		assert.GreaterOrEqual(t, timer.ObserveDuration(), time.Millisecond)
	})
}
