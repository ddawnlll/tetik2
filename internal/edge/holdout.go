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
	db, err := openReadOnly(cfg.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	var opened bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM holdout_opens)`).Scan(&opened); err != nil {
		return fmt.Errorf("edge: read holdout state: %w", err)
	}
	if opened {
		return errors.New("edge: the holdout has already been opened")
	}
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
	run := SettleConfig{DB: cfg.DB, PlanSHA256: plan, Commit: cfg.Commit, Now: cfg.Now}
	return writeOutcomes(ctx, run, 3, data, signals, outcomes, params, func(tx *sql.Tx) error {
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

// ClaimDiscovery marks the database as used by the single discovery run. The
// mark is outside the tables, so the digest does not change.
func ClaimDiscovery(ctx context.Context, path string) error {
	db, err := openWritable(path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("edge: claim discovery: %w", err)
	}
	defer tx.Rollback()
	var mark int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&mark); err != nil {
		return fmt.Errorf("edge: claim discovery: %w", err)
	}
	if mark != 0 {
		return errors.New("edge: discovery has already run on this database")
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 4`); err != nil {
		return fmt.Errorf("edge: claim discovery: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("edge: claim discovery: %w", err)
	}
	return nil
}
