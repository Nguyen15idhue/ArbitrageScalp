package signal

import (
	"math"
	"sync"
)

// DefaultWindowMinutes is the lookback used for the basis z-score. The design
// calls for a rolling 1440-minute (24h) window, so the distribution follows the
// coin instead of being frozen at whatever was true when params were fitted.
const DefaultWindowMinutes = 1440

// minWindowSamples is the point below which a rolling window is not trusted and
// the static fitted values are used instead.
const minWindowSamples = 60

// Window is a rolling ring buffer of 1-minute basis values, in basis points.
// It recomputes median/sigma whenever a new minute is appended, so a per-second
// z lookup stays O(1).
type Window struct {
	mu         sync.Mutex
	buf        []float64
	size       int
	lastMinute int64
	median     float64
	sigma      float64
}

// NewWindow seeds the buffer with historical samples (oldest first).
func NewWindow(size int, seedBP []float64) *Window {
	if size <= 0 {
		size = DefaultWindowMinutes
	}
	w := &Window{size: size}
	if len(seedBP) > size {
		seedBP = seedBP[len(seedBP)-size:]
	}
	w.buf = append(w.buf, seedBP...)
	if len(w.buf) > 0 {
		w.recompute()
	}
	return w
}

// Add appends the current basis once per minute. Multiple calls inside the same
// minute are ignored, so a fast polling loop does not distort the window.
func (w *Window) Add(basisBP float64, nowMS int64) {
	minute := nowMS / 60000
	w.mu.Lock()
	defer w.mu.Unlock()
	if minute == w.lastMinute {
		return
	}
	w.lastMinute = minute
	if len(w.buf) > 0 && math.Abs(basisBP) > 1e6 {
		return
	}
	w.buf = append(w.buf, basisBP)
	if len(w.buf) > w.size {
		w.buf = append([]float64(nil), w.buf[len(w.buf)-w.size:]...)
	}
	w.recompute()
}

func (w *Window) recompute() {
	w.median = median(w.buf)
	if len(w.buf) < 2 {
		w.sigma = 0
		return
	}
	var ss float64
	for _, v := range w.buf {
		d := v - w.median
		ss += d * d
	}
	w.sigma = math.Sqrt(ss / float64(len(w.buf)-1))
}

// Stats returns the current median and sigma, in basis points.
func (w *Window) Stats() (medianBP, sigmaBP float64, n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.median, w.sigma, len(w.buf)
}

// Len reports how many samples the window holds.
func (w *Window) Len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.buf)
}

// Ready reports whether the window has enough samples to be trusted.
func (w *Window) Ready() bool { return w.Len() >= minWindowSamples }
