package edge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// HoldoutConfig is the input of the single holdout run. Survivors is the frozen
// list of candidate ids.
type HoldoutConfig struct {
	Market, DB         string
	PlanSHA256, Commit string
	Survivors          []string
	ApprovedBy         string
	Now                time.Time
	// Intent is called when nothing but the write is left. An error keeps the
	// holdout sealed.
	Intent func() error
}

// maxNoData is the largest share of holdout signals without a result, in
// percent. Above it the market file is incomplete and the holdout stays sealed.
const maxNoData = 10

// HoldoutStatus is what a database says about its holdout, without results.
type HoldoutStatus struct {
	Opened          bool
	Survivors       []string
	ApprovedBy      string
	Signals, NoData int
}

// ReadHoldout returns the state of the holdout.
func ReadHoldout(ctx context.Context, path string) (HoldoutStatus, error) {
	var out HoldoutStatus
	db, err := openReadOnly(path)
	if err != nil {
		return out, err
	}
	defer db.Close()
	var survivors string
	err = db.QueryRowContext(ctx, `SELECT survivors_json, approved_by FROM holdout_opens`).Scan(&survivors, &out.ApprovedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("edge: read holdout state: %w", err)
	}
	out.Opened = true
	if err := json.Unmarshal([]byte(survivors), &out.Survivors); err != nil {
		return out, fmt.Errorf("edge: read holdout state: %w", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(fill = 'no_data'), 0) FROM signals JOIN outcomes USING (signal_id) WHERE split = 'holdout'`).Scan(&out.Signals, &out.NoData); err != nil {
		return out, fmt.Errorf("edge: read holdout state: %w", err)
	}
	return out, nil
}

// OpenHoldout records the opening and settles every armed holdout signal in one
// transaction, with the costs of the discovery run. It works once per database.
// Positions start flat: a trade of the embargo days is not taken into account.
func OpenHoldout(ctx context.Context, cfg HoldoutConfig) error {
	if len(cfg.Survivors) == 0 {
		return errors.New("edge: no survivors, the holdout stays sealed")
	}
	if strings.TrimSpace(cfg.ApprovedBy) == "" {
		return errors.New("edge: the holdout needs the name of the approving owner")
	}
	plan, costs, err := DiscoveryRun(ctx, cfg.DB)
	if err != nil {
		return err
	}
	if plan != cfg.PlanSHA256 {
		return errors.New("edge: the signals belong to another plan file")
	}
	status, err := ReadHoldout(ctx, cfg.DB)
	if err != nil {
		return err
	}
	if status.Opened {
		return errors.New("edge: the holdout has already been opened")
	}
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	signals, err := armedSignals(ctx, db, "holdout")
	if err != nil {
		return err
	}
	if err := db.Close(); err != nil {
		return fmt.Errorf("edge: %w", err)
	}
	survivors, err := json.Marshal(cfg.Survivors)
	if err != nil {
		return fmt.Errorf("edge: %w", err)
	}
	params := settleParams{Split: "holdout", Costs: costs}
	outcomes, data, err := settleSignals(ctx, cfg.Market, signals, &params, neededBars)
	if err != nil {
		return err
	}
	filled, missing := 0, 0
	for _, o := range outcomes {
		switch o.Fill {
		case "filled":
			filled++
		case "no_data":
			missing++
		}
	}
	if filled == 0 || 100*missing > maxNoData*len(signals) {
		return fmt.Errorf("edge: %d of %d holdout signals have no data and %d are filled; the holdout stays sealed, complete the market data first", missing, len(signals), filled)
	}
	run := SettleConfig{DB: cfg.DB, PlanSHA256: plan, Commit: cfg.Commit, Now: cfg.Now}
	return writeOutcomes(ctx, run, 3, data, signals, outcomes, params, func(tx *sql.Tx) error {
		if cfg.Intent != nil {
			if err := cfg.Intent(); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO holdout_opens VALUES (1, ?, ?, ?)`, cfg.Now.UnixMilli(), string(survivors), cfg.ApprovedBy); err != nil {
			return fmt.Errorf("edge: open holdout: %w", err)
		}
		return nil
	})
}

// DiscoveryRun returns the plan hash and the costs of the discovery settle run.
func DiscoveryRun(ctx context.Context, path string) (string, Costs, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return "", Costs{}, err
	}
	defer db.Close()
	var plan, raw string
	if err := db.QueryRowContext(ctx, `SELECT plan_sha256, params_json FROM runs WHERE run_id = 2 AND stage = 'settle'`).Scan(&plan, &raw); err != nil {
		return "", Costs{}, fmt.Errorf("edge: no settle run in this database: %w", err)
	}
	var params settleParams
	if err := json.Unmarshal([]byte(raw), &params); err != nil {
		return "", Costs{}, fmt.Errorf("edge: settle parameters: %w", err)
	}
	if params.Split != "discovery" || min(params.Costs.MakerBPS, params.Costs.TakerBPS, params.Costs.SlipBTCBPS, params.Costs.SlipAltBPS) <= 0 {
		return "", Costs{}, errors.New("edge: the settle run has no discovery split or no costs")
	}
	return plan, params.Costs, nil
}

// DiscoveryMark returns the state of the single discovery run: 0 before it, else
// the last value of MarkDiscovery.
func DiscoveryMark(ctx context.Context, path string) (int32, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var mark int32
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&mark); err != nil {
		return 0, fmt.Errorf("edge: read discovery mark: %w", err)
	}
	return mark, nil
}

// MarkDiscovery changes the mark from one value to another. The mark is outside
// the tables, so the digest does not change.
func MarkDiscovery(ctx context.Context, path string, from, to int32) error {
	db, err := openWritable(path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("edge: mark discovery: %w", err)
	}
	defer tx.Rollback()
	var mark int32
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&mark); err != nil {
		return fmt.Errorf("edge: mark discovery: %w", err)
	}
	if mark != from {
		return errors.New("edge: discovery has already run on this database")
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, to)); err != nil {
		return fmt.Errorf("edge: mark discovery: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("edge: mark discovery: %w", err)
	}
	return nil
}
