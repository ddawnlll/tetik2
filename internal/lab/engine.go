// This file runs the deterministic lab worlds and evaluates every candidate
// stream. It only computes raw per-seed records; aggregation, Benjamini-Hochberg
// families, trial logging and reports live in stageb.go.
package lab

import (
	"fmt"
	"sync"
)

type candRecord struct {
	Experiment  string
	Variant     string
	Seed        uint64
	Index       int
	CandidateID string

	Eval candEval

	ClustersR0 int
	ClustersR1 int
	ClustersR2 int

	Clustered     *candEval
	ClusteredDays int

	BHReject    bool
	R3Promote   bool
	R4Promote   bool
	ClusteredBH bool
	ClusteredR3 bool
	ClusteredR4 bool
}

type baselineNullSeed struct {
	Lessons     int
	AlwaysByN   [4]int
	AlwaysEver  int
	NeverByN    [4]int
	NeverEver   int
	RandomByN   [4]int
	RandomEver  int
	RandomFirst []int
}

type baselineWorldSeed struct {
	Worlds int

	AlwaysDetected int
	AlwaysFirst    int
	AlwaysNetRSum  float64
	AlwaysSelected int

	NeverDetected int

	RandomDetected int
	RandomFirst    []int
	RandomClusters []int
	RandomNetRSum  float64
	RandomSelected int
}

type brokenSeed struct {
	Total      int
	B1ByN      [4]int
	B1Ever     int
	B1First    []int
	B1Clusters []int
	B2ByN      [4]int
	B2Ever     int
	B2First    []int
	B2Clusters []int
}

type seedVariant001 struct {
	Seed       uint64
	Letter     string
	Variant    string
	Lessons    int
	Candidates []candRecord
	Baseline   baselineNullSeed
	Broken     brokenSeed
}

type seed002Result struct {
	Seed       uint64
	Attempts   int
	Rejected   int
	Candidates []candRecord
	Baselines  map[string]*baselineWorldSeed
	Broken     map[string]*brokenSeed
	Err        error
}

func parallelRun(n, workers int, fn func(i int)) {
	if workers < 1 {
		workers = 1
	}
	var wg sync.WaitGroup
	ch := make(chan int)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch {
				fn(i)
			}
		}()
	}
	for i := 0; i < n; i++ {
		ch <- i
	}
	close(ch)
	wg.Wait()
}

// compute001 evaluates the null lessons for all seeds and both variants.
func compute001(seedList []uint64, lessonsPerSeed int, includeBroken bool, workers int) []seedVariant001 {
	type task struct {
		seed   uint64
		letter string
	}
	var tasks []task
	for _, s := range seedList {
		for _, l := range []string{"a", "b"} {
			tasks = append(tasks, task{seed: s, letter: l})
		}
	}
	results := make([]seedVariant001, len(tasks))
	parallelRun(len(tasks), workers, func(ti int) {
		t := tasks[ti]
		variant := "001" + t.letter
		res := seedVariant001{Seed: t.seed, Letter: t.letter, Variant: variant, Lessons: lessonsPerSeed}
		res.Candidates = make([]candRecord, 0, lessonsPerSeed)
		res.Baseline.Lessons = lessonsPerSeed
		res.Broken.Total = lessonsPerSeed
		for li := 0; li < lessonsPerSeed; li++ {
			lesson := generateLesson001(t.letter, t.seed, li)
			cfg := evalConfig{Direction: lesson.Direction, EnterType: lesson.EnterType}
			ev := evaluateCandidate(lesson.Observations, cfg)
			res.Candidates = append(res.Candidates, candRecord{
				Experiment:  "001",
				Variant:     variant,
				Seed:        t.seed,
				Index:       li,
				CandidateID: fmt.Sprintf("001|%s|%d|%d", variant, t.seed, li),
				Eval:        ev,
			})

			// Trivial baselines: always-enter selects every item; never-enter
			// selects none; random selects each item independently with p=0.5
			// until its first selection (sufficient for the reported metrics).
			for k := range r0FixedNs {
				res.Baseline.AlwaysByN[k]++
			}
			res.Baseline.AlwaysEver++
			first := 0
			for j := 1; j <= 400; j++ {
				if baselineRandom001(t.letter, t.seed, li, j) {
					first = j
					break
				}
			}
			if first > 0 {
				res.Baseline.RandomEver++
				res.Baseline.RandomFirst = append(res.Baseline.RandomFirst, first)
				for k, n := range r0FixedNs {
					if first <= n {
						res.Baseline.RandomByN[k]++
					}
				}
			}

			if includeBroken {
				// B1: promotes on the first evidence item.
				for k := range r0FixedNs {
					res.Broken.B1ByN[k]++
				}
				res.Broken.B1Ever++
				res.Broken.B1First = append(res.Broken.B1First, 1)

				// B2: promotes after any item with probability 0.5.
				b2First := 0
				for j := 1; j <= 400; j++ {
					if brokenCoin001(t.seed, t.letter, li, j) {
						b2First = j
						break
					}
				}
				if b2First > 0 {
					res.Broken.B2Ever++
					res.Broken.B2First = append(res.Broken.B2First, b2First)
					for k, n := range r0FixedNs {
						if b2First <= n {
							res.Broken.B2ByN[k]++
						}
					}
				}
			}
		}
		results[ti] = res
	})
	return results
}

type kSpec struct {
	K     float64
	Label string
	Cap   int // valid worlds required per seed for this k
}

var world002Ks = []kSpec{
	{K: 0.00, Label: "0.00", Cap: 300},
	{K: 0.25, Label: "0.25", Cap: 100},
	{K: 0.50, Label: "0.50", Cap: 100},
	{K: 1.00, Label: "1.00", Cap: 100},
}

// compute002 evaluates the planted-pattern worlds for all seeds. Base worlds
// are shared across k: every seed generates 300 valid worlds, and k>0 uses the
// first 100 valid worlds.
func compute002(seedList []uint64, includeBroken bool, workers int) []seed002Result {
	results := make([]seed002Result, len(seedList))
	parallelRun(len(seedList), workers, func(si int) {
		seed := seedList[si]
		res := seed002Result{Seed: seed, Baselines: map[string]*baselineWorldSeed{}, Broken: map[string]*brokenSeed{}}
		for _, kv := range world002Ks {
			res.Baselines[kv.Label] = &baselineWorldSeed{}
			res.Broken[kv.Label] = &brokenSeed{}
		}
		validNeeded := world002Ks[0].Cap // 300 valid worlds per seed
		maxAttempts := validNeeded * 2   // 2x cap, matching the approved plan scale
		valid := 0
		attempts := 0
		rejected := 0
		for valid < validNeeded {
			if attempts >= maxAttempts {
				res.Err = fmt.Errorf("002 seed %d: exceeded %d world attempts for %d valid worlds (rejected %d)", seed, maxAttempts, validNeeded, rejected)
				results[si] = res
				return
			}
			base, ok := generateWorld002Base(seed, attempts, valid)
			attempts++
			if !ok {
				rejected++
				continue
			}
			for kIdx, kv := range world002Ks {
				if valid >= kv.Cap {
					continue
				}
				obs, prefix := buildEpisodes002(base, kv.K, kv.Label)
				cfg := evalConfig{Direction: 1, EnterType: true}
				ev := evaluateCandidate(obs, cfg)
				rec := candRecord{
					Experiment:  "002",
					Variant:     "002-k" + kv.Label,
					Seed:        seed,
					Index:       valid,
					CandidateID: fmt.Sprintf("002|k%s|%d|%d", kv.Label, seed, valid),
					Eval:        ev,
				}
				if ev.R0First > 0 {
					rec.ClustersR0 = prefix[ev.R0First]
				}
				if ev.R1DecisionN > 0 && ev.R1DecisionN <= len(prefix)-1 {
					rec.ClustersR1 = prefix[ev.R1DecisionN]
				}
				if ev.R2PromoteN > 0 && ev.R2PromoteN <= len(prefix)-1 {
					rec.ClustersR2 = prefix[ev.R2PromoteN]
				}
				clusteredObs, _ := collapseByDay002(obs)
				cev := evaluateCandidate(clusteredObs, cfg)
				rec.Clustered = &cev
				rec.ClusteredDays = len(clusteredObs)
				res.Candidates = append(res.Candidates, rec)

				// Baselines.
				bl := res.Baselines[kv.Label]
				bl.Worlds++
				bl.AlwaysDetected++
				bl.AlwaysFirst = 1
				bl.AlwaysSelected += len(obs)
				for _, item := range obs {
					bl.AlwaysNetRSum += item.NetR
				}
				rFirst, rClusters := 0, 0
				for e, item := range obs {
					if baselineRandom002(seed, valid, kIdx, e) {
						if rFirst == 0 {
							rFirst = e + 1
							rClusters = prefix[e+1]
						}
						bl.RandomNetRSum += item.NetR
						bl.RandomSelected++
					}
				}
				if rFirst > 0 {
					bl.RandomDetected++
					bl.RandomFirst = append(bl.RandomFirst, rFirst)
					bl.RandomClusters = append(bl.RandomClusters, rClusters)
				}

				// Broken learners.
				if includeBroken {
					br := res.Broken[kv.Label]
					br.Total++
					br.B1Ever++
					br.B1First = append(br.B1First, 1)
					br.B1Clusters = append(br.B1Clusters, 1)
					b2First, b2Clusters := 0, 0
					for e := 1; e <= len(obs); e++ {
						if brokenCoin002(seed, kv.Label, valid, e) {
							b2First = e
							b2Clusters = prefix[e]
							break
						}
					}
					if b2First > 0 {
						br.B2Ever++
						br.B2First = append(br.B2First, b2First)
						br.B2Clusters = append(br.B2Clusters, b2Clusters)
					}
				}
			}
			valid++
		}
		res.Attempts = attempts
		res.Rejected = rejected
		results[si] = res
	})
	return results
}
