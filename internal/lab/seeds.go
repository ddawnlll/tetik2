// This file records deterministic random streams for lab experiments.
//
// The seed rule is fixed by the approved plans: SHA-256 over a namespaced key
// gives the two 64-bit seeds for math/rand/v2 PCG. No global RNG is used, so
// every experiment can be regenerated from its explicit seed and key.
package lab

import (
	"crypto/sha256"
	"encoding/binary"
	"math/rand/v2"
)

const seedNamespace = "tetik-lab-v1|"

// NewStream returns a deterministic PCG stream for an explicit experiment key.
func NewStream(key string) *rand.Rand {
	sum := sha256.Sum256([]byte(seedNamespace + key))
	a := binary.BigEndian.Uint64(sum[:8])
	b := binary.BigEndian.Uint64(sum[8:16])
	return rand.New(rand.NewPCG(a, b))
}
