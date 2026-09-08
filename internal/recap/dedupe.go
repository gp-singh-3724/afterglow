package recap

import (
	"hash/fnv"
	"strconv"
	"strings"
)

// --- S4 -------------------------------------------------------------------

// stageExactDupes collapses messages with identical Norm onto the earliest one.
//
// The first person to say it said it; everyone after echoed it. The survivor
// carries EchoCount, so the wave is not lost — forty identical hype lines are
// one quote and one strong peak-moment signal, not forty compliments.
//
// "Earliest" is by SentAt, ties broken by input order, which is capture order.
// It matters that it is the earliest and not an arbitrary member: the person
// who started the wave is the one the moment belongs to.
func stageExactDupes(cs []Candidate, _ SessionFacts, _ Config) ([]Candidate, []Drop) {
	groups := make(map[string][]int, len(cs))
	for i, c := range cs {
		groups[c.Norm] = append(groups[c.Norm], i)
	}

	survivor := make(map[int]int, len(groups)) // index -> echo count
	for _, idx := range groups {
		best := idx[0]
		for _, i := range idx[1:] {
			if cs[i].SentAt.Before(cs[best].SentAt) {
				best = i
			}
		}
		echoes := 0
		for _, i := range idx {
			echoes += cs[i].EchoCount
		}
		survivor[best] = echoes
	}

	kept := make([]Candidate, 0, len(survivor))
	var drops []Drop
	for i, c := range cs {
		echoes, ok := survivor[i]
		if !ok {
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: ReasonEcho})
			continue
		}
		c.EchoCount = echoes
		kept = append(kept, c)
	}
	return kept, drops
}

// --- S5 -------------------------------------------------------------------

// stageNearDupes collapses near-identical messages onto the earliest one.
//
// The method is boring on purpose: block by (length bucketed to 16 characters,
// hash of the first shingle), then compare pairwise inside a block by Jaccard
// over shingles, merging at cfg.NearDupeThreshold or above, with at most
// cfg.NearDupeBlockCompareCap comparisons per candidate.
//
// NOT MinHash and NOT LSH: those are built for near-duplicate detection over
// millions of documents. We have ten thousand short strings, once a day, on an
// idle box, already cut down by S3 and S4. The sketching would cost more code
// than it saves time, and it would make a wrong merge impossible to explain.
//
// NOT embeddings: they would put a network call in the one stage that has to be
// offline-testable, and they would spend model money to save model money.
func stageNearDupes(cs []Candidate, _ SessionFacts, cfg Config) ([]Candidate, []Drop) {
	type block struct{ members []int }
	blocks := make(map[string]*block)

	// mergedInto[i] is the index of the survivor i was folded into.
	mergedInto := make(map[int]int, len(cs))
	echoes := make([]int, len(cs))
	for i := range cs {
		echoes[i] = cs[i].EchoCount
	}

	// Shingles are computed once per candidate rather than once per comparison:
	// the comparison cap means each set is read up to 128 times.
	sh := make([]map[string]struct{}, len(cs))
	for i := range cs {
		sh[i] = shingles(cs[i].Norm)
	}

	for i := range cs {
		key := blockKey(cs[i].Norm)
		b := blocks[key]
		if b == nil {
			b = &block{}
			blocks[key] = b
		}

		target := -1
		compared := 0
		for _, j := range b.members {
			if compared >= cfg.NearDupeBlockCompareCap {
				break
			}
			compared++
			if jaccard(sh[i], sh[j]) >= cfg.NearDupeThreshold {
				target = j
				break
			}
		}
		if target < 0 {
			b.members = append(b.members, i)
			continue
		}

		// The earlier message is always the survivor. Members are appended in
		// input order, which is capture order, so the block member is earlier.
		if cs[i].SentAt.Before(cs[target].SentAt) {
			mergedInto[target] = i
			echoes[i] += echoes[target]
			for k, m := range b.members {
				if m == target {
					b.members[k] = i
				}
			}
			continue
		}
		mergedInto[i] = target
		echoes[target] += echoes[i]
	}

	kept := make([]Candidate, 0, len(cs))
	var drops []Drop
	for i, c := range cs {
		if _, merged := mergedInto[i]; merged {
			drops = append(drops, Drop{MessageID: c.MessageID, Reason: ReasonNearEcho})
			continue
		}
		c.EchoCount = echoes[i]
		kept = append(kept, c)
	}
	return kept, drops
}

// shingles is the comparison set for one normalised message.
//
// Three-word shingles for anything with three or more words. Below that there
// are no word shingles to take, so it falls back to character trigrams over the
// message with its spaces removed — which is what makes "LETSGOOOOO" and
// "LETS GOOOO" the same hype wave rather than two, while leaving "ily" and
// "❤️ u" as the two different things they are.
func shingles(norm string) map[string]struct{} {
	out := make(map[string]struct{})
	words := strings.Fields(norm)
	if len(words) >= 3 {
		for i := 0; i+3 <= len(words); i++ {
			out[strings.Join(words[i:i+3], " ")] = struct{}{}
		}
		return out
	}

	tight := []rune(strings.Join(words, ""))
	if len(tight) <= 3 {
		out[string(tight)] = struct{}{}
		return out
	}
	for i := 0; i+3 <= len(tight); i++ {
		out[string(tight[i:i+3])] = struct{}{}
	}
	return out
}

// blockKey keeps the pairwise comparison local: length bucketed to 16
// characters, plus a hash of the first shingle. Two messages that differ in
// length by more than a bucket, or that do not start the same way, are not
// near duplicates of each other in any sense this stage cares about.
//
// The accepted cost is a missed merge across a bucket boundary — the two are
// then two candidate lines instead of one, which is a rounding error against
// the budget and never a wrong quote.
func blockKey(norm string) string {
	tight := len(strings.ReplaceAll(norm, " ", ""))
	h := fnv.New64a()
	h.Write([]byte(firstShingle(norm)))
	return strconv.Itoa(tight/16) + ":" + strconv.FormatUint(h.Sum64(), 16)
}

// firstShingle is the shingle the block key hashes: the first three words, or
// the first three characters of the space-stripped message when there are fewer
// than three words.
func firstShingle(norm string) string {
	words := strings.Fields(norm)
	if len(words) >= 3 {
		return strings.Join(words[:3], " ")
	}
	tight := []rune(strings.Join(words, ""))
	if len(tight) > 3 {
		tight = tight[:3]
	}
	return string(tight)
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}
