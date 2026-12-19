// Package lab holds the offline experiment harness for testing learning rules.
//
// It defines the Learner and World contracts, deterministic seed derivation and
// the append-only trial recorder. It never touches exchange, network or LLM
// paths and is isolated from production trading packages except for read-only
// calls to exported learning functions in later stages.
package lab
