package operator

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"
	cfgpkg "tetik/internal/config"
	"tetik/internal/guard"
)

func writeDoctorCondition(ctx context.Context, out io.Writer, ledgerPath string, grc cfgpkg.GuardRuntimeConfig, now time.Time) error {
	if ledgerPath == "" {
		_, err := fmt.Fprintln(out, "condition: unavailable reasons=[ledger_not_configured] next_entry_min=blocked (condition_unavailable)")
		return err
	}
	if _, err := os.Stat(ledgerPath); err != nil {
		if os.IsNotExist(err) {
			_, werr := fmt.Fprintln(out, "condition: unavailable reasons=[ledger_not_found] next_entry_min=blocked (condition_unavailable)")
			return werr
		}
		_, werr := fmt.Fprintf(out, "condition: unavailable reasons=[ledger_stat_error] next_entry_min=blocked (condition_unavailable)\n")
		return werr
	}
	db, err := sql.Open("sqlite", "file:"+ledgerPath+"?mode=ro")
	if err != nil {
		_, werr := fmt.Fprintln(out, "condition: unavailable reasons=[ledger_open_error] next_entry_min=blocked (condition_unavailable)")
		return werr
	}
	defer db.Close()

	cond, reasons, tilt, err := guard.MeasureConditionAndTilt(ctx, db, now, grc.Condition, grc.Tilt)
	if err != nil {
		_, werr := fmt.Fprintln(out, "condition: unavailable reasons=[ledger_query_error] next_entry_min=blocked (condition_unavailable)")
		return werr
	}
	waitMin, clause := guard.NextEntryWaitMinutes(cond, tilt, now)
	reasonList := strings.Join(reasons, ",")
	switch {
	case waitMin == 0:
		_, err = fmt.Fprintf(out, "condition: %s reasons=[%s] next_entry_min=0\n", cond.String(), reasonList)
	case waitMin > 0:
		_, err = fmt.Fprintf(out, "condition: %s reasons=[%s] next_entry_min=%d (%s)\n", cond.String(), reasonList, waitMin, clause)
	default:
		_, err = fmt.Fprintf(out, "condition: %s reasons=[%s] next_entry_min=blocked (%s)\n", cond.String(), reasonList, clause)
	}
	return err
}
