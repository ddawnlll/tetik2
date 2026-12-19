// This file appends one canonical trial record per lab run.
//
// Every run, including failed and exploratory ones, must add one line to
// docs/lab/trials.jsonl with experiment id, git commit, seed, parameters,
// result and UTC timestamp. The file is append-only and is never rewritten.
package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
)

// TrialRecord is one line in docs/lab/trials.jsonl.
type TrialRecord struct {
	ExperimentID string         `json:"experiment_id"`
	GitCommit    string         `json:"git_commit"`
	Seed         uint64         `json:"seed"`
	Parameters   map[string]any `json:"parameters"`
	Result       any            `json:"result"`
	Error        string         `json:"error,omitempty"`
	Timestamp    string         `json:"timestamp"`
}

// Runner executes one experiment callback and records its outcome.
type Runner struct {
	TrialsPath string
	GitCommit  string
	Now        func() time.Time
}

// Execute runs one experiment and returns its serializable result.
type Execute func(ctx context.Context) (any, error)

var appendMu sync.Mutex

// Run calls execute, appends exactly one trial line, and returns the record.
//
// A callback error is recorded in the trial line and returned to the caller.
// A nil callback is recorded as an error run. Parameter maps are nil-safe.
func (r Runner) Run(ctx context.Context, experimentID string, seed uint64, parameters map[string]any, execute Execute) (TrialRecord, error) {
	if r.TrialsPath == "" {
		return TrialRecord{}, errors.New("lab runner: empty trials path")
	}
	if experimentID == "" {
		return TrialRecord{}, errors.New("lab runner: empty experiment id")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if parameters == nil {
		parameters = map[string]any{}
	}
	now := r.Now
	if now == nil {
		now = time.Now
	}
	record := TrialRecord{
		ExperimentID: experimentID,
		GitCommit:    r.GitCommit,
		Seed:         seed,
		Parameters:   parameters,
		Timestamp:    now().UTC().Format(time.RFC3339Nano),
	}
	var runErr error
	if execute == nil {
		runErr = errors.New("lab runner: nil execute")
	} else {
		record.Result, runErr = execute(ctx)
	}
	if runErr != nil {
		record.Error = runErr.Error()
	}
	line, err := encodeTrial(record)
	if err != nil {
		// The run still happened. Record the encoding failure instead of
		// losing the line, then report the original failure to the caller.
		encodingErr := err
		record.Result = nil
		record.Error = "encode result: " + encodingErr.Error()
		line, err = encodeTrial(record)
		if err != nil {
			return record, errors.Join(runErr, err)
		}
	}
	if err := appendLine(r.TrialsPath, line); err != nil {
		return record, errors.Join(runErr, err)
	}
	return record, runErr
}

func encodeTrial(record TrialRecord) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(record); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func appendLine(path string, line []byte) error {
	appendMu.Lock()
	defer appendMu.Unlock()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(line); err != nil {
		return err
	}
	return file.Sync()
}
