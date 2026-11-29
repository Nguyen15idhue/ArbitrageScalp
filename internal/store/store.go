// Package store keeps the probe history in SQLite so a restart (or the guard)
// never loses what happened. The raw JSONL journal stays append-only and is
// still the source of truth for analysis; this database is the queryable view.
package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

// Attempt is one order that was sent (or skipped) for one coin.
type Attempt struct {
	RunID     string  `json:"run_id"`
	Coin      string  `json:"coin"`
	TMS       int64   `json:"t_ms"`
	Z         float64 `json:"z"`
	DislocBP  float64 `json:"disloc_bp"`
	LatencyMS int64   `json:"latency_ms"`
	Result    string  `json:"result"` // filled | miss | reject | unwind
	OrderID   int64   `json:"order_id"`
	Reason    string  `json:"reason"`

	// Diagnostics for the entry ladder: what price we saw, what we sent, and
	// which leg filled first. Without these the dashboard can only say "miss",
	// which is how 11 attempts were spent without knowing why nothing filled.
	Mode      string `json:"mode"`
	PxTouch   string `json:"px_touch"`
	PxUsed    string `json:"px_used"`
	SpotTouch string `json:"spot_touch"`
	SpotUsed  string `json:"spot_used"`
	Improved  bool   `json:"improved"`
	Fallback  bool   `json:"fallback"`
	LegFirst  string `json:"leg_first"`
	LegGapMS  int64  `json:"leg_gap_ms"`
	TakerLegs int    `json:"taker_legs"`
}

// Position is one round trip. In Phase 2 it holds four legs: perp sell,
// spot buy, perp buy, spot sell.
type Position struct {
	ProbeID       string
	RunID         string
	Coin          string
	TOpenMS       int64
	POpen         string
	Qty           string
	Notional      string
	Z             float64
	DislocBP      float64
	OrderID       int64
	Status        string
	TCloseMS      int64
	PClose        string
	CloseOrder    int64
	FeeEntry      string
	FeeExit       string
	NetBP         float64
	HedgedGrossBP float64
	MFEBP         float64
	MAEBP         float64
	TMFEms        int64
	TMAEms        int64
	StopBPUsed    float64
	NetUSDT       string
	Markout10     float64
	Markout60     float64
	TTFms         int64
	HoldMS        int64
	LatencyMS     int64
	ExitReason    string
	Maker         bool

	// Phase 2 (paired) fields.
	Hedged          bool
	SpotEntryPx     string
	SpotExitPx      string
	SpotQty         string
	FeeSpotEntry    string
	FeeSpotExit     string
	SpotSlipEntryBP float64
	SpotSlipExitBP  float64
	LegRiskBP       float64
	BasisEntryBP    float64
	BasisExitBP     float64
	HedgeDiffUSDT   string

	// Phase 2B (dual maker) fields.
	LegGapMS       int64
	TakerLegs      int
	SpotEntryMaker bool
}

// Leg is one order of a pair, kept separately so a loss can be attributed.
type Leg struct {
	PairID    string
	Seq       int
	Venue     string // binance | mexc
	Side      string // SELL | BUY
	Type      string // GTX | MARKET | LIMIT_MAKER
	OrderID   string
	ClientID  string
	TReqMS    int64
	TFillMS   int64
	PIntended string
	PFill     string
	Qty       string
	Notional  string
	FeeUSDT   string
	SlipBP    float64
	Maker     bool
	Error     string
}

const schema = `
CREATE TABLE IF NOT EXISTS runs (
  run_id      TEXT PRIMARY KEY,
  started_ms  INTEGER NOT NULL,
  mode        TEXT NOT NULL DEFAULT '',
  params_ms   INTEGER NOT NULL DEFAULT 0,
  coins       INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS attempts (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id      TEXT NOT NULL,
  coin        TEXT NOT NULL,
  t_ms        INTEGER NOT NULL,
  z           REAL,
  disloc_bp   REAL,
  latency_ms  INTEGER,
  result      TEXT NOT NULL,
  order_id    INTEGER,
  reason      TEXT
);
CREATE INDEX IF NOT EXISTS idx_attempts_t ON attempts(t_ms DESC);
CREATE INDEX IF NOT EXISTS idx_attempts_coin ON attempts(coin, t_ms DESC);
CREATE TABLE IF NOT EXISTS positions (
  probe_id       TEXT PRIMARY KEY,
  run_id         TEXT NOT NULL,
  coin           TEXT NOT NULL,
  t_open_ms      INTEGER NOT NULL,
  p_open         TEXT NOT NULL,
  qty            TEXT NOT NULL,
  notional_usdt  TEXT NOT NULL,
  z              REAL,
  disloc_bp      REAL,
  order_id       INTEGER,
  status         TEXT NOT NULL,
  t_close_ms     INTEGER,
  p_close        TEXT,
  close_order_id INTEGER,
  fee_entry_usdt TEXT DEFAULT '0',
  fee_exit_usdt  TEXT DEFAULT '0',
  net_bp         REAL,
  net_usdt       TEXT,
  markout_10_bp  REAL,
  markout_60_bp  REAL,
  ttf_ms         INTEGER,
  hold_ms        INTEGER,
  latency_ms     INTEGER,
  exit_reason    TEXT,
  maker          INTEGER
);
CREATE INDEX IF NOT EXISTS idx_positions_open ON positions(t_open_ms DESC);
CREATE INDEX IF NOT EXISTS idx_positions_status ON positions(status, t_open_ms DESC);
CREATE TABLE IF NOT EXISTS legs (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  pair_id     TEXT NOT NULL,
  seq         INTEGER NOT NULL,
  venue       TEXT NOT NULL,
  side        TEXT NOT NULL,
  otype       TEXT NOT NULL,
  order_id    TEXT,
  client_id   TEXT,
  t_req_ms    INTEGER,
  t_fill_ms   INTEGER,
  p_intended  TEXT,
  p_fill      TEXT,
  qty         TEXT,
  notional    TEXT,
  fee_usdt    TEXT,
  slip_bp     REAL,
  maker       INTEGER,
  error       TEXT
);
CREATE INDEX IF NOT EXISTS idx_legs_pair ON legs(pair_id, seq);
CREATE TABLE IF NOT EXISTS alerts (
  id      INTEGER PRIMARY KEY AUTOINCREMENT,
  ts_ms   INTEGER NOT NULL,
  level   TEXT NOT NULL,
  msg     TEXT NOT NULL,
  halt    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_alerts_ts ON alerts(ts_ms DESC);
CREATE TABLE IF NOT EXISTS pending_unwinds (
  sym      TEXT PRIMARY KEY,
  qty      TEXT NOT NULL,
  mid      TEXT NOT NULL,
  since_ms INTEGER NOT NULL,
  tries    INTEGER NOT NULL DEFAULT 0,
  warned   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS venue_positions (
  id      INTEGER PRIMARY KEY AUTOINCREMENT,
  ts_ms   INTEGER NOT NULL,
  venue   TEXT NOT NULL,
  symbol  TEXT NOT NULL,
  amt     TEXT NOT NULL,
  entry_px TEXT,
  upnl    TEXT
);
CREATE INDEX IF NOT EXISTS idx_venue_pos_ts ON venue_positions(ts_ms DESC);
CREATE TABLE IF NOT EXISTS spot_balances (
  id     INTEGER PRIMARY KEY AUTOINCREMENT,
  ts_ms  INTEGER NOT NULL,
  asset  TEXT NOT NULL,
  free   TEXT NOT NULL,
  locked TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_spot_bal_ts ON spot_balances(ts_ms DESC);
`

// migrations are applied after the schema so an existing database picks up new
// columns. Errors mentioning a duplicate column are expected and ignored.
var migrations = []string{
	`ALTER TABLE positions ADD COLUMN hedged_gross_bp REAL`,
	`ALTER TABLE positions ADD COLUMN mfe_bp REAL`,
	`ALTER TABLE positions ADD COLUMN mae_bp REAL`,
	`ALTER TABLE positions ADD COLUMN t_mfe_ms INTEGER`,
	`ALTER TABLE positions ADD COLUMN t_mae_ms INTEGER`,
	`ALTER TABLE positions ADD COLUMN stop_bp_used REAL`,
	`ALTER TABLE positions ADD COLUMN hedged INTEGER DEFAULT 0`,
	`ALTER TABLE positions ADD COLUMN spot_entry_px TEXT`,
	`ALTER TABLE positions ADD COLUMN spot_exit_px TEXT`,
	`ALTER TABLE positions ADD COLUMN spot_qty TEXT`,
	`ALTER TABLE positions ADD COLUMN fee_spot_entry TEXT DEFAULT '0'`,
	`ALTER TABLE positions ADD COLUMN fee_spot_exit TEXT DEFAULT '0'`,
	`ALTER TABLE positions ADD COLUMN spot_slip_entry_bp REAL`,
	`ALTER TABLE positions ADD COLUMN spot_slip_exit_bp REAL`,
	`ALTER TABLE positions ADD COLUMN leg_risk_bp REAL`,
	`ALTER TABLE positions ADD COLUMN basis_entry_bp REAL`,
	`ALTER TABLE positions ADD COLUMN basis_exit_bp REAL`,
	`ALTER TABLE positions ADD COLUMN leg_gap_ms INTEGER`,
	`ALTER TABLE positions ADD COLUMN taker_legs INTEGER DEFAULT 0`,
	`ALTER TABLE positions ADD COLUMN spot_entry_maker INTEGER DEFAULT 1`,
	`ALTER TABLE positions ADD COLUMN hedge_diff_usdt TEXT DEFAULT '0'`,
	`ALTER TABLE attempts ADD COLUMN mode TEXT`,
	`ALTER TABLE attempts ADD COLUMN px_touch TEXT`,
	`ALTER TABLE attempts ADD COLUMN px_used TEXT`,
	`ALTER TABLE attempts ADD COLUMN spot_px_touch TEXT`,
	`ALTER TABLE attempts ADD COLUMN spot_px_used TEXT`,
	`ALTER TABLE attempts ADD COLUMN improved INTEGER DEFAULT 0`,
	`ALTER TABLE attempts ADD COLUMN fallback INTEGER DEFAULT 0`,
	`ALTER TABLE attempts ADD COLUMN leg_first TEXT`,
	`ALTER TABLE attempts ADD COLUMN leg_gap_ms INTEGER DEFAULT 0`,
	`ALTER TABLE attempts ADD COLUMN taker_legs INTEGER DEFAULT 0`,
}

// Open creates or opens the database and applies the schema.
func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One writer keeps SQLITE_BUSY away; the probe writes at most a few rows a
	// minute, so a single connection is plenty.
	db.SetMaxOpenConns(1)
	db.SetConnMaxLifetime(0)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			_ = db.Close()
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// StartRun records a run so fills can be grouped later.
func (s *Store) StartRun(runID string, startedMS int64, mode string, paramsMS int64, coins int) error {
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO runs(run_id, started_ms, mode, params_ms, coins) VALUES(?,?,?,?,?)`,
		runID, startedMS, mode, paramsMS, coins)
	return err
}

func (s *Store) AddAttempt(a Attempt) error {
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	_, err := s.db.Exec(
		`INSERT INTO attempts(run_id, coin, t_ms, z, disloc_bp, latency_ms, result, order_id, reason,
		                      mode, px_touch, px_used, spot_px_touch, spot_px_used,
		                      improved, fallback, leg_first, leg_gap_ms, taker_legs)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.RunID, a.Coin, a.TMS, a.Z, a.DislocBP, a.LatencyMS, a.Result, a.OrderID, a.Reason,
		a.Mode, a.PxTouch, a.PxUsed, a.SpotTouch, a.SpotUsed,
		b2i(a.Improved), b2i(a.Fallback), a.LegFirst, a.LegGapMS, a.TakerLegs)
	return err
}

// AddLeg records one order of a pair.
func (s *Store) AddLeg(l Leg) error {
	maker := 0
	if l.Maker {
		maker = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO legs(pair_id, seq, venue, side, otype, order_id, client_id, t_req_ms,
		                  t_fill_ms, p_intended, p_fill, qty, notional, fee_usdt, slip_bp, maker, error)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.PairID, l.Seq, l.Venue, l.Side, l.Type, l.OrderID, l.ClientID, l.TReqMS,
		l.TFillMS, l.PIntended, l.PFill, l.Qty, l.Notional, l.FeeUSDT, l.SlipBP, maker, l.Error)
	return err
}

// OpenPosition records a filled entry. status='open' until Closed is called.
func (s *Store) OpenPosition(p Position) error {
	p.Status = "open"
	maker := 0
	if p.Maker {
		maker = 1
	}
	hedged := 0
	if p.Hedged {
		hedged = 1
	}
	spotMaker := 0
	if p.SpotEntryMaker {
		spotMaker = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO positions(
		   probe_id, run_id, coin, t_open_ms, p_open, qty, notional_usdt, z, disloc_bp,
		   order_id, status, fee_entry_usdt, latency_ms, maker,
		   hedged, spot_entry_px, spot_qty, fee_spot_entry, spot_slip_entry_bp, basis_entry_bp,
		   leg_gap_ms, taker_legs, spot_entry_maker)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ProbeID, p.RunID, p.Coin, p.TOpenMS, p.POpen, p.Qty, p.Notional, p.Z, p.DislocBP,
		p.OrderID, p.Status, p.FeeEntry, p.LatencyMS, maker,
		hedged, p.SpotEntryPx, p.SpotQty, p.FeeSpotEntry, p.SpotSlipEntryBP, p.BasisEntryBP,
		p.LegGapMS, p.TakerLegs, spotMaker)
	return err
}

// ClosePosition fills in the exit side of an existing position.
func (s *Store) ClosePosition(p Position) error {
	_, err := s.db.Exec(
		`UPDATE positions SET
		   status='closed', t_close_ms=?, p_close=?, close_order_id=?,
		   fee_entry_usdt=?, fee_exit_usdt=?, net_bp=?, net_usdt=?,
		   markout_10_bp=?, markout_60_bp=?, ttf_ms=?, hold_ms=?, exit_reason=?,
		   mfe_bp=?, mae_bp=?, t_mfe_ms=?, t_mae_ms=?, stop_bp_used=?,
		   spot_exit_px=?, fee_spot_exit=?, spot_slip_exit_bp=?, leg_risk_bp=?,
		   basis_exit_bp=?, hedged_gross_bp=?, hedge_diff_usdt=?
		 WHERE probe_id=?`,
		p.TCloseMS, p.PClose, p.CloseOrder, p.FeeEntry, p.FeeExit, p.NetBP, p.NetUSDT,
		p.Markout10, p.Markout60, p.TTFms, p.HoldMS, p.ExitReason,
		p.MFEBP, p.MAEBP, p.TMFEms, p.TMAEms, p.StopBPUsed,
		p.SpotExitPx, p.FeeSpotExit, p.SpotSlipExitBP, p.LegRiskBP,
		p.BasisExitBP, p.HedgedGrossBP, p.HedgeDiffUSDT, p.ProbeID)
	return err
}

const closedCols = `probe_id, run_id, coin, t_open_ms, p_open, qty, notional_usdt, z, disloc_bp,
	COALESCE(order_id,0), status, COALESCE(t_close_ms,0), COALESCE(p_close,''), COALESCE(close_order_id,0),
	COALESCE(fee_entry_usdt,'0'), COALESCE(fee_exit_usdt,'0'),
	COALESCE(net_bp,0), COALESCE(net_usdt,'0'), COALESCE(hedged_gross_bp,0),
	COALESCE(mfe_bp,0), COALESCE(mae_bp,0), COALESCE(t_mfe_ms,0), COALESCE(t_mae_ms,0), COALESCE(stop_bp_used,0),
	COALESCE(markout_10_bp,0), COALESCE(markout_60_bp,0),
	COALESCE(ttf_ms,0), COALESCE(hold_ms,0), COALESCE(latency_ms,0),
	COALESCE(exit_reason,''), COALESCE(maker,0),
	COALESCE(hedged,0), COALESCE(spot_entry_px,''), COALESCE(spot_exit_px,''), COALESCE(spot_qty,''),
	COALESCE(fee_spot_entry,'0'), COALESCE(fee_spot_exit,'0'),
	COALESCE(spot_slip_entry_bp,0), COALESCE(spot_slip_exit_bp,0), COALESCE(leg_risk_bp,0),
	COALESCE(basis_entry_bp,0), COALESCE(basis_exit_bp,0), COALESCE(hedge_diff_usdt,'0'),
	COALESCE(leg_gap_ms,0), COALESCE(taker_legs,0), COALESCE(spot_entry_maker,1)`

func scanPosition(rows *sql.Rows) (Position, error) {
	var p Position
	var maker, hedged, spotMaker int
	err := rows.Scan(&p.ProbeID, &p.RunID, &p.Coin, &p.TOpenMS, &p.POpen, &p.Qty, &p.Notional,
		&p.Z, &p.DislocBP, &p.OrderID, &p.Status, &p.TCloseMS, &p.PClose, &p.CloseOrder,
		&p.FeeEntry, &p.FeeExit, &p.NetBP, &p.NetUSDT, &p.HedgedGrossBP,
		&p.MFEBP, &p.MAEBP, &p.TMFEms, &p.TMAEms, &p.StopBPUsed,
		&p.Markout10, &p.Markout60, &p.TTFms, &p.HoldMS, &p.LatencyMS,
		&p.ExitReason, &maker,
		&hedged, &p.SpotEntryPx, &p.SpotExitPx, &p.SpotQty,
		&p.FeeSpotEntry, &p.FeeSpotExit,
		&p.SpotSlipEntryBP, &p.SpotSlipExitBP, &p.LegRiskBP,
		&p.BasisEntryBP, &p.BasisExitBP, &p.HedgeDiffUSDT,
		&p.LegGapMS, &p.TakerLegs, &spotMaker)
	p.Maker = maker == 1
	p.SpotEntryMaker = spotMaker == 1
	p.Hedged = hedged == 1
	return p, err
}

// CloseMissing marks a position closed because the venue does not hold it.
func (s *Store) CloseMissing(probeID, reason string) error {
	_, err := s.db.Exec(
		`UPDATE positions SET status='closed', t_close_ms=?, exit_reason=? WHERE probe_id=? AND status='open'`,
		time.Now().UnixMilli(), reason, probeID)
	return err
}

// NoteCloseFailed keeps a position open but records that an exit failed, so the
// dashboard and guard never believe a still-open position is flat.
func (s *Store) NoteCloseFailed(probeID, reason string) error {
	_, err := s.db.Exec(
		`UPDATE positions SET status='open', exit_reason=? WHERE probe_id=?`, reason, probeID)
	return err
}

// RecentAttempts lists the latest entries with their outcome, so the dashboard
// can show why nothing filled instead of an empty "fills" table.
func (s *Store) RecentAttempts(limit int) ([]Attempt, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT run_id, coin, t_ms, COALESCE(z,0), COALESCE(disloc_bp,0),
		COALESCE(latency_ms,0), result, COALESCE(order_id,0), COALESCE(reason,''),
		COALESCE(mode,''), COALESCE(leg_first,''), COALESCE(taker_legs,0), COALESCE(px_used,''),
		COALESCE(spot_px_used,''), COALESCE(improved,0), COALESCE(fallback,0)
		FROM attempts ORDER BY t_ms DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attempt
	for rows.Next() {
		var a Attempt
		var improved, fallback int
		if err := rows.Scan(&a.RunID, &a.Coin, &a.TMS, &a.Z, &a.DislocBP, &a.LatencyMS,
			&a.Result, &a.OrderID, &a.Reason, &a.Mode, &a.LegFirst, &a.TakerLegs,
			&a.PxUsed, &a.SpotUsed, &improved, &fallback); err != nil {
			continue
		}
		a.Improved = improved == 1
		a.Fallback = fallback == 1
		out = append(out, a)
	}
	return out, rows.Err()
}

// SlipHistory averages the realised spot slippage of the last n pairs of one
// coin. The live depth reading is optimistic: it is taken before the order is
// sent, and AKE still slipped 24 bp per side on a book that looked fine.
func (s *Store) SlipHistory(sym string, n int) (float64, int, error) {
	if n <= 0 {
		n = 10
	}
	var avg *float64
	var cnt int
	err := s.db.QueryRow(`SELECT AVG((COALESCE(spot_slip_entry_bp,0)+COALESCE(spot_slip_exit_bp,0))/2), COUNT(*)
		FROM (SELECT * FROM positions WHERE coin=? AND status='closed'
		      ORDER BY t_close_ms DESC LIMIT ?)`, sym, n).Scan(&avg, &cnt)
	if err != nil || avg == nil {
		return 0, 0, err
	}
	return *avg, cnt, nil
}

// RecentClosed returns the latest closed round trips, newest first.
func (s *Store) RecentClosed(limit int) ([]Position, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.Query(
		`SELECT `+closedCols+` FROM positions WHERE status='closed'
		 ORDER BY t_close_ms DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Position
	for rows.Next() {
		p, err := scanPosition(rows)
		if err != nil {
			// One malformed historical row must not wipe the whole view.
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OpenPositions lists positions still open, used to detect an orphan after a
// process restart.
func (s *Store) OpenPositions() ([]Position, error) {
	rows, err := s.db.Query(
		`SELECT probe_id, coin, t_open_ms, p_open, qty, notional_usdt, COALESCE(order_id,0)
		 FROM positions WHERE status='open' ORDER BY t_open_ms DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Position
	for rows.Next() {
		var p Position
		if err := rows.Scan(&p.ProbeID, &p.Coin, &p.TOpenMS, &p.POpen, &p.Qty, &p.Notional, &p.OrderID); err != nil {
			return nil, err
		}
		p.Status = "open"
		out = append(out, p)
	}
	return out, rows.Err()
}

// Totals returns lifetime fill count, average net bp and sum net USDT.
func (s *Store) Totals() (n int, avgNetBP float64, sumUSDT float64, err error) {
	row := s.db.QueryRow(
		`SELECT COUNT(*), COALESCE(AVG(net_bp),0), COALESCE(SUM(CAST(net_usdt AS REAL)),0)
		 FROM positions WHERE status='closed'`)
	err = row.Scan(&n, &avgNetBP, &sumUSDT)
	return
}

// Daily returns per-day aggregates, newest first.
type Daily struct {
	Day     string  `json:"day"`
	Fills   int     `json:"fills"`
	AvgNet  float64 `json:"avg_net_bp"`
	SumUSDT float64 `json:"sum_net_usdt"`
}

func (s *Store) Daily(days int) ([]Daily, error) {
	if days <= 0 {
		days = 7
	}
	rows, err := s.db.Query(`
		SELECT date(t_close_ms/1000,'unixepoch') AS d, COUNT(*),
		       COALESCE(AVG(net_bp),0), COALESCE(SUM(CAST(net_usdt AS REAL)),0)
		FROM positions WHERE status='closed'
		GROUP BY d ORDER BY d DESC LIMIT ?`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Daily
	for rows.Next() {
		var d Daily
		if err := rows.Scan(&d.Day, &d.Fills, &d.AvgNet, &d.SumUSDT); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Waterfall aggregates the PnL attribution over the last n closed pairs.
type Waterfall struct {
	N              int     `json:"n"`
	BasisCaptureBP float64 `json:"basis_capture_bp"`
	FeeBP          float64 `json:"fee_bp"`
	SpotSlipBP     float64 `json:"spot_slip_bp"`
	PerpExitSlipBP float64 `json:"perp_exit_slip_bp"`
	LegRiskBP      float64 `json:"leg_risk_bp"`
	NetBP          float64 `json:"net_bp"`
	NetUSDT        float64 `json:"net_usdt"`
	HedgeFails     int     `json:"hedge_fails"`
	SpotMakerShare float64 `json:"spot_maker_share"`
	TakerLegShare  float64 `json:"taker_leg_share"`
	LegGapMS       float64 `json:"leg_gap_ms"`
}

func (s *Store) Waterfall(n int) (Waterfall, error) {
	if n <= 0 {
		n = 20
	}
	row := s.db.QueryRow(`
		SELECT COUNT(*),
		       COALESCE(AVG(basis_entry_bp - basis_exit_bp),0),
		       COALESCE(AVG((COALESCE(fee_entry_usdt,'0') + COALESCE(fee_exit_usdt,'0')
		                     + COALESCE(fee_spot_entry,'0') + COALESCE(fee_spot_exit,'0'))
		                    / CAST(notional_usdt AS REAL) * 10000),0),
		       COALESCE(AVG(spot_slip_entry_bp + spot_slip_exit_bp),0),
		       COALESCE(AVG(leg_risk_bp),0),
		       COALESCE(AVG(net_bp),0),
		       COALESCE(SUM(CAST(net_usdt AS REAL)),0),
		       COALESCE(AVG(spot_entry_maker),1)*100,
		       COALESCE(AVG(taker_legs),0),
		       COALESCE(AVG(leg_gap_ms),0)
		FROM (SELECT * FROM positions WHERE status='closed' AND hedged=1
		      ORDER BY t_close_ms DESC LIMIT ?)`, n)
	var w Waterfall
	if err := row.Scan(&w.N, &w.BasisCaptureBP, &w.FeeBP, &w.SpotSlipBP,
		&w.LegRiskBP, &w.NetBP, &w.NetUSDT,
		&w.SpotMakerShare, &w.TakerLegShare, &w.LegGapMS); err != nil {
		return w, err
	}
	return w, nil
}

// ---------- operational state (everything except the coin signal pipeline) ----------

// Alert is one dashboard banner row.
type Alert struct {
	TSMS  int64
	Level string
	Msg   string
	Halt  bool
}

// AddAlert stores a banner. An empty Msg means "clear".
func (s *Store) AddAlert(level, msg string, halt bool) error {
	h := 0
	if halt {
		h = 1
	}
	_, err := s.db.Exec(`INSERT INTO alerts(ts_ms, level, msg, halt) VALUES(?,?,?,?)`,
		time.Now().UnixMilli(), level, msg, h)
	return err
}

// LatestAlert returns the newest banner inside maxAge.
func (s *Store) LatestAlert(maxAge time.Duration) (Alert, bool, error) {
	var a Alert
	var h int
	err := s.db.QueryRow(`SELECT ts_ms, level, msg, halt FROM alerts ORDER BY ts_ms DESC, id DESC LIMIT 1`).
		Scan(&a.TSMS, &a.Level, &a.Msg, &h)
	if err != nil {
		return a, false, err
	}
	a.Halt = h == 1
	if a.Msg == "" || time.Since(time.UnixMilli(a.TSMS)) > maxAge {
		return a, false, nil
	}
	return a, true, nil
}

// PendingUnwind is a spot long that still has to be sold.
type PendingUnwind struct {
	Sym    string
	Qty    string
	Mid    string
	Since  int64
	Tries  int
	Warned bool
}

func (s *Store) SavePendingUnwind(p PendingUnwind) error {
	tries := p.Tries
	warned := 0
	if p.Warned {
		warned = 1
	}
	if p.Since == 0 {
		p.Since = time.Now().UnixMilli()
	}
	_, err := s.db.Exec(`INSERT INTO pending_unwinds(sym, qty, mid, since_ms, tries, warned)
		VALUES(?,?,?,?,?,?)
		ON CONFLICT(sym) DO UPDATE SET qty=excluded.qty, mid=excluded.mid, tries=excluded.tries,
		warned=excluded.warned`, p.Sym, p.Qty, p.Mid, p.Since, tries, warned)
	return err
}

func (s *Store) ListPendingUnwinds() ([]PendingUnwind, error) {
	rows, err := s.db.Query(`SELECT sym, qty, mid, since_ms, tries, warned FROM pending_unwinds`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingUnwind
	for rows.Next() {
		var p PendingUnwind
		var warned int
		if err := rows.Scan(&p.Sym, &p.Qty, &p.Mid, &p.Since, &p.Tries, &warned); err != nil {
			continue
		}
		p.Warned = warned == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeletePendingUnwind(sym string) error {
	_, err := s.db.Exec(`DELETE FROM pending_unwinds WHERE sym=?`, sym)
	return err
}

// VenuePosition is one row of the venue snapshot.
type VenuePosition struct {
	Venue  string
	Symbol string
	Amt    string
	Entry  string
	UPnL   string
}

// SpotBalance is one non-zero spot balance.
type SpotBalance struct {
	Asset string
	Free  string
}

// SaveVenueSnapshot replaces the "latest" snapshot: the old rows are pruned so
// the table stays small, and the newest ts is what the dashboard reads.
func (s *Store) SaveVenueSnapshot(tsMS int64, positions []VenuePosition, balances []SpotBalance) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM venue_positions`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM spot_balances`); err != nil {
		return err
	}
	for _, p := range positions {
		if _, err := tx.Exec(`INSERT INTO venue_positions(ts_ms, venue, symbol, amt, entry_px, upnl)
			VALUES(?,?,?,?,?,?)`, tsMS, p.Venue, p.Symbol, p.Amt, p.Entry, p.UPnL); err != nil {
			return err
		}
	}
	for _, b := range balances {
		if _, err := tx.Exec(`INSERT INTO spot_balances(ts_ms, asset, free, locked)
			VALUES(?,?,?,?)`, tsMS, b.Asset, b.Free, "0"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// VenueSnapshot returns the last saved snapshot.
func (s *Store) VenueSnapshot() (tsMS int64, positions []VenuePosition, balances []SpotBalance, err error) {
	rows, err := s.db.Query(`SELECT ts_ms, venue, symbol, amt, COALESCE(entry_px,''), COALESCE(upnl,'')
		FROM venue_positions ORDER BY id`)
	if err != nil {
		return 0, nil, nil, err
	}
	for rows.Next() {
		var p VenuePosition
		var ts int64
		if err := rows.Scan(&ts, &p.Venue, &p.Symbol, &p.Amt, &p.Entry, &p.UPnL); err != nil {
			continue
		}
		tsMS = ts
		positions = append(positions, p)
	}
	rows.Close()
	brows, err := s.db.Query(`SELECT ts_ms, asset, free FROM spot_balances ORDER BY id`)
	if err != nil {
		return tsMS, positions, nil, err
	}
	defer brows.Close()
	for brows.Next() {
		var b SpotBalance
		var ts int64
		if err := brows.Scan(&ts, &b.Asset, &b.Free); err != nil {
			continue
		}
		tsMS = ts
		balances = append(balances, b)
	}
	return tsMS, positions, balances, nil
}

// NowMS is a helper for callers that only need a timestamp.
func NowMS() int64 { return time.Now().UnixMilli() }
