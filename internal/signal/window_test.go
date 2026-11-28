package signal

import (
	"math"
	"testing"
)

func TestWindowSeedStats(t *testing.T) {
	seed := []float64{10, 12, 14, 16, 18}
	w := NewWindow(100, seed)
	med, sig, n := w.Stats()
	if n != 5 {
		t.Fatalf("n = %d, muốn 5", n)
	}
	if med != 14 {
		t.Fatalf("median = %f, muốn 14", med)
	}
	// sample stdev of {10,12,14,16,18} = sqrt(40/4) = 3.1623
	if math.Abs(sig-3.1623) > 0.001 {
		t.Fatalf("sigma = %f, muốn 3.1623", sig)
	}
}

func TestWindowAddOncePerMinute(t *testing.T) {
	w := NewWindow(100, []float64{1, 2, 3})
	// same minute three times → only the first is appended
	w.Add(10, 60_000)
	w.Add(20, 60_500)
	w.Add(30, 60_999)
	if w.Len() != 4 {
		t.Fatalf("len = %d, muốn 4 (chỉ thêm 1 lần mỗi phút)", w.Len())
	}
	// next minute appends
	w.Add(40, 120_000)
	if w.Len() != 5 {
		t.Fatalf("len = %d, muốn 5", w.Len())
	}
}

func TestWindowCapsAtSize(t *testing.T) {
	w := NewWindow(3, nil)
	for i := 0; i < 10; i++ {
		w.Add(float64(i), int64(i+1)*60_000)
	}
	if w.Len() != 3 {
		t.Fatalf("len = %d, muốn 3", w.Len())
	}
	med, _, _ := w.Stats()
	if med != 8 {
		t.Fatalf("median = %f, muốn 8 (3 mẫu cuối: 7,8,9)", med)
	}
}

func TestWindowReady(t *testing.T) {
	w := NewWindow(100, []float64{1, 2, 3})
	if w.Ready() {
		t.Fatal("3 mẫu chưa đủ để dùng")
	}
	seed := make([]float64, minWindowSamples)
	for i := range seed {
		seed[i] = float64(i)
	}
	if !NewWindow(100, seed).Ready() {
		t.Fatalf("%d mẫu phải đủ", minWindowSamples)
	}
}

// The whole point of the rolling window: a coin whose basis regime drifts must
// not keep producing "z = 5" forever.
func TestWindowFollowsDrift(t *testing.T) {
	seed := make([]float64, 600)
	for i := range seed {
		seed[i] = 5 // basis ổn định 5bp
	}
	w := NewWindow(600, seed)

	zBefore := func(basis float64) float64 {
		med, sig, _ := w.Stats()
		_ = sig
		return basis - med
	}
	if d := zBefore(30); d < 20 {
		t.Fatalf("disloc trước khi drift = %f, muốn ~25", d)
	}
	// 600 phút basis mới ở 30bp → median dời về 30
	for i := 0; i < 600; i++ {
		w.Add(30, int64(i+1000)*60_000)
	}
	med, _, _ := w.Stats()
	if math.Abs(med-30) > 0.001 {
		t.Fatalf("median sau drift = %f, muốn 30", med)
	}
}
