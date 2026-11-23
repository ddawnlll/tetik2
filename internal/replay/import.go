package replay

import (
	"context"
	"errors"

	"tetik/internal/ledger"
)

// ImportRecording copies every event in a recording directory into the ledger
// in one transaction. It is the bridge from the compressed recording format to
// the append-only SQLite log.
func ImportRecording(ctx context.Context, db *ledger.DB, recording string) (int, error) {
	if db == nil {
		return 0, errors.New("ledger is nil")
	}
	loaded, err := Load(recording)
	if err != nil {
		return 0, err
	}
	inputs := make([]ledger.EventInput, 0, len(loaded.Events))
	for _, event := range loaded.Events {
		kind := event.Kind
		if kind == "" {
			kind, err = ledger.EventKind(event.JSON)
			if err != nil {
				return 0, err
			}
		}
		tsMS := event.TSms
		if tsMS == 0 {
			if parsed, ok, err := ledger.EventTime(event.JSON); err == nil && ok {
				tsMS = parsed
			}
		}
		inputs = append(inputs, ledger.EventInput{TSms: tsMS, Kind: kind, JSON: event.JSON})
	}
	if len(inputs) == 0 {
		return 0, nil
	}
	ids, err := db.AppendBatch(ctx, inputs)
	if err != nil {
		return 0, err
	}
	return len(ids), nil
}
