package store

import (
	"path/filepath"
	"testing"
	"time"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAlertRoundTrip(t *testing.T) {
	st := openTemp(t)
	if err := st.AddAlert("warn", "sổ mỏng", false); err != nil {
		t.Fatal(err)
	}
	a, ok, err := st.LatestAlert(time.Hour)
	if err != nil || !ok {
		t.Fatalf("latest: ok=%v err=%v", ok, err)
	}
	if a.Level != "warn" || a.Msg != "sổ mỏng" || a.Halt {
		t.Fatalf("sai alert: %+v", a)
	}
	if err := st.AddAlert("halt", "dừng vào lệnh", true); err != nil {
		t.Fatal(err)
	}
	a, ok, _ = st.LatestAlert(time.Hour)
	if !ok || !a.Halt {
		t.Fatalf("halt không được lưu: %+v", a)
	}
	// An empty message clears the banner.
	if err := st.AddAlert("info", "", false); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.LatestAlert(time.Hour); ok {
		t.Fatal("banner rỗng phải coi là đã xoá")
	}
}

func TestPendingUnwindSurvives(t *testing.T) {
	st := openTemp(t)
	if err := st.SavePendingUnwind(PendingUnwind{Sym: "OPUSDT", Qty: "145.8", Mid: "0.065"}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListPendingUnwinds()
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if list[0].Sym != "OPUSDT" || list[0].Tries != 0 {
		t.Fatalf("sai dữ liệu: %+v", list[0])
	}
	if err := st.SavePendingUnwind(PendingUnwind{Sym: "OPUSDT", Qty: "145.8", Mid: "0.065", Tries: 2, Warned: true}); err != nil {
		t.Fatal(err)
	}
	list, _ = st.ListPendingUnwinds()
	if len(list) != 1 || list[0].Tries != 2 || !list[0].Warned {
		t.Fatalf("không cập nhật: %+v", list)
	}
	if err := st.DeletePendingUnwind("OPUSDT"); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListPendingUnwinds(); len(list) != 0 {
		t.Fatalf("phải rỗng, còn %d", len(list))
	}
}

func TestVenueSnapshotReplaces(t *testing.T) {
	st := openTemp(t)
	ts := time.Now().UnixMilli()
	if err := st.SaveVenueSnapshot(ts, []VenuePosition{{Venue: "binance", Symbol: "BULLAUSDT", Amt: "-213"}},
		[]SpotBalance{{Asset: "MANTRA", Free: "4917"}}); err != nil {
		t.Fatal(err)
	}
	gotTS, pos, bal, err := st.VenueSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if gotTS != ts || len(pos) != 1 || len(bal) != 1 {
		t.Fatalf("snapshot sai: ts=%d pos=%v bal=%v", gotTS, pos, bal)
	}
	// A second save replaces, never appends.
	if err := st.SaveVenueSnapshot(ts+1000, nil, nil); err != nil {
		t.Fatal(err)
	}
	_, pos, bal, _ = st.VenueSnapshot()
	if len(pos) != 0 || len(bal) != 0 {
		t.Fatalf("snapshot phải được thay, còn %d/%d", len(pos), len(bal))
	}
}
