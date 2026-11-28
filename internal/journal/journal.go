package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Nguyen15idhue/ArbitrageScalp/internal/config"
	"github.com/shopspring/decimal"
)

type BookSnapshot struct {
	Bid      decimal.Decimal `json:"bid"`
	Ask      decimal.Decimal `json:"ask"`
	Mid      decimal.Decimal `json:"mid"`
	SpreadBP float64         `json:"spread_bp"`
	DepthTop float64         `json:"depth_top_usdt"`
}

type ProbeRecord struct {
	RunID   string `json:"run_id"`
	ProbeID string `json:"probe_id"`

	Coin  string `json:"coin"`
	Venue string `json:"venue"`
	Side  string `json:"side"`
	Mode  string `json:"mode"`

	TSignal int64   `json:"t_signal,omitempty"`
	Z       float64 `json:"z,omitempty"`

	TPlace int64           `json:"t_place"`
	PLimit decimal.Decimal `json:"p_limit"`
	Size   decimal.Decimal `json:"size_usdt"`

	BookAtPlace BookSnapshot `json:"book_at_place"`

	PriceFraction float64 `json:"price_fraction,omitempty"`

	PerpBidT0 decimal.Decimal `json:"perp_bid_t0,omitempty"`
	PerpAskT0 decimal.Decimal `json:"perp_ask_t0,omitempty"`
	PerpMidT0 decimal.Decimal `json:"perp_mid_t0,omitempty"`
	BasisT0BP float64         `json:"basis_t0_bp,omitempty"`
	// DislocT0BP is the entry dislocation: basis minus the fitted median, in bp.
	DislocT0BP float64 `json:"disloc_t0_bp,omitempty"`

	TCancel int64 `json:"t_cancel,omitempty"`

	TFill     int64           `json:"t_fill,omitempty"`
	PFill     decimal.Decimal `json:"p_fill,omitempty"`
	QtyFill   decimal.Decimal `json:"qty_fill,omitempty"`
	IsPartial bool            `json:"is_partial,omitempty"`

	MidT0   *decimal.Decimal `json:"mid_t0,omitempty"`
	MidT200 *decimal.Decimal `json:"mid_t200ms,omitempty"`
	MidT1s  *decimal.Decimal `json:"mid_t1s,omitempty"`
	MidT2s  *decimal.Decimal `json:"mid_t2s,omitempty"`
	MidT5s  *decimal.Decimal `json:"mid_t5s,omitempty"`
	MidT10s *decimal.Decimal `json:"mid_t10s,omitempty"`
	MidT30s *decimal.Decimal `json:"mid_t30s,omitempty"`
	MidT60s *decimal.Decimal `json:"mid_t60s,omitempty"`

	PerpMidT10s     *decimal.Decimal `json:"perp_mid_t10s,omitempty"`
	BasisT10sBP     *float64         `json:"basis_t10s_bp,omitempty"`
	PerpMidT60s     *decimal.Decimal `json:"perp_mid_t60s,omitempty"`
	BasisT60sBP     *float64         `json:"basis_t60s_bp,omitempty"`
	GTXFill200ms    bool             `json:"gtx_fill_200ms,omitempty"`
	GTXFill1s       bool             `json:"gtx_fill_1s,omitempty"`
	GTXFillPrice    decimal.Decimal  `json:"gtx_fill_price,omitempty"`
	GTXTradeCount1s int              `json:"gtx_trade_count_1s,omitempty"`

	TClose           int64           `json:"t_close,omitempty"`
	PClose           decimal.Decimal `json:"p_close,omitempty"`
	CloseCostBP      float64         `json:"close_cost_bp,omitempty"`
	FeePaid          decimal.Decimal `json:"fee_paid,omitempty"`
	ExitFeePaid      decimal.Decimal `json:"exit_fee_paid,omitempty"`
	SlippageCostUSDT decimal.Decimal `json:"slippage_cost_usdt,omitempty"`

	// Execution quality: how fast the runner reacted and how the exit went.
	SignalToOrderMS int64   `json:"signal_to_order_ms,omitempty"`
	HoldMS          int64   `json:"hold_ms,omitempty"`
	ExitReason      string  `json:"exit_reason,omitempty"`
	NetBP           float64 `json:"net_bp,omitempty"`
	HedgedGrossBP   float64 `json:"hedged_gross_bp,omitempty"`
	MFEBP           float64 `json:"mfe_bp,omitempty"`
	MAEBP           float64 `json:"mae_bp,omitempty"`
	TMFEms          int64   `json:"t_mfe_ms,omitempty"`
	TMAEms          int64   `json:"t_mae_ms,omitempty"`
	StopBPUsed      float64 `json:"stop_bp_used,omitempty"`

	DryRun bool   `json:"dry_run,omitempty"`
	Note   string `json:"note,omitempty"`
}

type Run struct {
	ID       string
	Dir      string
	MetaPath string

	mu       sync.Mutex
	probeF   *os.File
	eventF   *os.File
	probeBuf *bufio.Writer
	eventBuf *bufio.Writer
	closed   bool
}

func NewRun(dataDir string, cfg *config.Config) (*Run, error) {
	now := time.Now().UTC()
	id := fmt.Sprintf("%s-%s-%s", now.Format("20060102-150405"), cfg.Mode, cfg.Symbol)
	dir := filepath.Join(dataDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	meta := cfg.Redacted()
	meta["run_id"] = id
	meta["started_at"] = now.Format(time.RFC3339)
	meta["started_at_ms"] = now.UnixMilli()
	b, _ := json.MarshalIndent(meta, "", "  ")
	metaPath := filepath.Join(dir, "meta.json")
	if err := os.WriteFile(metaPath, b, 0o644); err != nil {
		return nil, err
	}

	pf, err := os.OpenFile(filepath.Join(dir, "probes.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	ef, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		_ = pf.Close()
		return nil, err
	}
	return &Run{
		ID: id, Dir: dir, MetaPath: metaPath,
		probeF: pf, eventF: ef,
		probeBuf: bufio.NewWriter(pf), eventBuf: bufio.NewWriter(ef),
	}, nil
}

func (r *Run) AppendProbe(p ProbeRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return fmt.Errorf("run đã đóng")
	}
	p.RunID = r.ID
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err := r.probeBuf.Write(append(b, '\n')); err != nil {
		return err
	}
	return r.probeBuf.Flush()
}

func (r *Run) AppendEvent(level, event, msg string, fields map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return fmt.Errorf("run đã đóng")
	}
	rec := map[string]any{
		"ts_ms": time.Now().UnixMilli(),
		"level": level,
		"event": event,
		"msg":   msg,
	}
	for k, v := range fields {
		rec[k] = v
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if _, err := r.eventBuf.Write(append(b, '\n')); err != nil {
		return err
	}
	return r.eventBuf.Flush()
}

func (r *Run) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	err1 := r.probeBuf.Flush()
	err2 := r.eventBuf.Flush()
	err3 := r.probeF.Close()
	err4 := r.eventF.Close()
	for _, e := range []error{err1, err2, err3, err4} {
		if e != nil {
			return e
		}
	}
	return nil
}

func ReadProbes(runDir string) ([]ProbeRecord, error) {
	f, err := os.Open(filepath.Join(runDir, "probes.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []ProbeRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var p ProbeRecord
		if err := json.Unmarshal(line, &p); err != nil {
			return nil, fmt.Errorf("%s: %w", runDir, err)
		}
		out = append(out, p)
	}
	return out, sc.Err()
}
