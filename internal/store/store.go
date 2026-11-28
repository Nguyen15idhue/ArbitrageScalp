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
	RunID     string
	Coin      string
	TMS       int64
	Z         float64
	DislocBP  float64
	LatencyMS int64
	Result    string // filled | miss | reject
	OrderID   int64
	Reason    string
}

// Position is one round trip. It is inserted when the entry fills and updated
// when the exit fills, so "status=open" is the live state.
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
  hedged_gross_bp REAL,
  mfe_bp         REAL,
  mae_bp         REAL,
  t_mfe_ms       INTEGER,
  t_mae_ms       INTEGER,
  stop_bp_used   REAL,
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
`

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
	st := &Store{db: db}
	// Additive migrations for databases created by an older build.
	migrations := []string{
		`ALTER TABLE positions ADD COLUMN hedged_gross_bp REAL`,
		`ALTER TABLE positions ADD COLUMN mfe_bp REAL`,
		`ALTER TABLE positions ADD COLUMN mae_bp REAL`,
		`ALTER TABLE positions ADD COLUMN t_mfe_ms INTEGER`,
		`ALTER TABLE positions ADD COLUMN t_mae_ms INTEGER`,
		`ALTER TABLE positions ADD COLUMN stop_bp_used REAL`,
	}
	for _, m := range migrations {
		if _, err := db.Exec(m); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			_ = db.Close()
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	return st, nil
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
	_, err := s.db.Exec(
		`INSERT INTO attempts(run_id, coin, t_ms, z, disloc_bp, latency_ms, result, order_id, reason)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		a.RunID, a.Coin, a.TMS, a.Z, a.DislocBP, a.LatencyMS, a.Result, a.OrderID, a.Reason)
	return err
}

// OpenPosition records a filled entry. status='open' until Closed is called.
func (s *Store) OpenPosition(p Position) error {
	p.Status = "open"
	maker := 0
	if p.Maker {
		maker = 1
	}
	_, err := s.db.Exec(
		`INSERT INTO positions(
		   probe_id, run_id, coin, t_open_ms, p_open, qty, notional_usdt, z, disloc_bp,
		   order_id, status, fee_entry_usdt, latency_ms, maker)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ProbeID, p.RunID, p.Coin, p.TOpenMS, p.POpen, p.Qty, p.Notional, p.Z, p.DislocBP,
		p.OrderID, p.Status, p.FeeEntry, p.LatencyMS, maker)
	return err
}

// ClosePosition fills in the exit side of an existing position.
func (s *Store) ClosePosition(p Position) error {
	_, err := s.db.Exec(
		`UPDATE positions SET
		   status='closed', t_close_ms=?, p_close=?, close_order_id=?,
		   fee_entry_usdt=?, fee_exit_usdt=?, net_bp=?, net_usdt=?, hedged_gross_bp=?,
		   mfe_bp=?, mae_bp=?, t_mfe_ms=?, t_mae_ms=?, stop_bp_used=?,
		   markout_10_bp=?, markout_60_bp=?, ttf_ms=?, hold_ms=?, exit_reason=?
		 WHERE probe_id=?`,
		p.TCloseMS, p.PClose, p.CloseOrder, p.FeeEntry, p.FeeExit, p.NetBP, p.NetUSDT, p.HedgedGrossBP,
		p.MFEBP, p.MAEBP, p.TMFEms, p.TMAEms, p.StopBPUsed,
		p.Markout10, p.Markout60, p.TTFms, p.HoldMS, p.ExitReason, p.ProbeID)
	return err
}

// RecentClosed returns the latest closed round trips, newest first.
func (s *Store) RecentClosed(limit int) ([]Position, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.Query(
		`SELECT probe_id, run_id, coin, t_open_ms, p_open, qty, notional_usdt, z, disloc_bp,
		        COALESCE(order_id,0), status, COALESCE(t_close_ms,0), COALESCE(p_close,''), COALESCE(close_order_id,0),
		        COALESCE(fee_entry_usdt,'0'), COALESCE(fee_exit_usdt,'0'),
		        COALESCE(net_bp,0), COALESCE(net_usdt,'0'), COALESCE(hedged_gross_bp,0),
		        COALESCE(mfe_bp,0), COALESCE(mae_bp,0), COALESCE(t_mfe_ms,0), COALESCE(t_mae_ms,0), COALESCE(stop_bp_used,0),
		        COALESCE(markout_10_bp,0), COALESCE(markout_60_bp,0),
		        COALESCE(ttf_ms,0), COALESCE(hold_ms,0), COALESCE(latency_ms,0),
		        COALESCE(exit_reason,''), COALESCE(maker,0)
		 FROM positions WHERE status='closed' ORDER BY t_close_ms DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Position
	for rows.Next() {
		var p Position
		var maker int
		if err := rows.Scan(&p.ProbeID, &p.RunID, &p.Coin, &p.TOpenMS, &p.POpen, &p.Qty, &p.Notional,
			&p.Z, &p.DislocBP, &p.OrderID, &p.Status, &p.TCloseMS, &p.PClose, &p.CloseOrder,
			&p.FeeEntry, &p.FeeExit, &p.NetBP, &p.NetUSDT, &p.HedgedGrossBP,
			&p.MFEBP, &p.MAEBP, &p.TMFEms, &p.TMAEms, &p.StopBPUsed,
			&p.Markout10, &p.Markout60, &p.TTFms, &p.HoldMS, &p.LatencyMS,
			&p.ExitReason, &maker); err != nil {
			// One malformed historical row must not wipe the whole view.
			continue
		}
		p.Maker = maker == 1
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

// NowMS is a helper for callers that only need a timestamp.
func NowMS() int64 { return time.Now().UnixMilli() }
