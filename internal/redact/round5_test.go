package redact_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"nmb/internal/redact"
	"nmb/internal/testbed/tier"
)

// pw7 is a made-up password, joined at run time (the scan of the tree reads literals).
var pw7 = "hunter" + "7x"

// r5Needles has the longest needle of the fourth check's harness (27 bytes): the window, and so
// every cut of a long line, stands where it stood there.
func r5Needles() redact.Needles {
	return redact.Needles{{Key: "n", Value: strings.Repeat("q", 27), Kind: redact.KindSecret}}
}

// 4.11, T-33 (fourth check, M1): on a line over a segment a region ends in a span; the next
// region's reading finds a match that begins before it (here the quoted value and the block
// inside the first value) and reaches into it. That match is under the marker the output ends
// in: a second marker beside it is read by a later pass as one value with the first.
func TestNoMarkerBesideTheRegionsLastMarker(t *testing.T) {
	z := strings.Repeat("0", 61311)
	in := "token=" + z + `my_password:"vfoe7z0f,-----BEGIN CERTIFICATE-----vjmu1orn-----END CERTIFICATE----- password: v7x5uc58email="vvruobnf ` +
		strings.Repeat("0", 38414) + " v3o3a0cx\n"
	for _, p := range longProfiles() {
		s := build(t, p, r5Needles())
		if got := longChecked(t, s, p.String(), in, true, "v7x5uc58", "v3o3a0cx"); got != "token="+mSecret+"\n" {
			t.Errorf("%v: got %q", p, got)
		}
	}
}

// 5.3 point 2, 4.11 (fourth check, plant q2): the union of a merge runs as far as the rule of
// the span that ends it. A one-line block wins over the pair's value it stands in, but the
// value ends the union and reaches the cut: the rest of the line up to white space is the
// value's (untilSpace), not the block's token.
func TestMergedValueRunsAsItsOwnRule(t *testing.T) {
	g := strings.Repeat("g", 70000)
	for name, in := range map[string]string{
		"block first in the value": "token=" + (ecBegin + "k" + ecEnd) + g + ",hunter7x;v7 tail7\nnext\n",
		"block later in the value": "token=ab" + (ecBegin + "k" + ecEnd) + g + ",hunter7x;v7 tail7\nnext\n",
	} {
		s := build(t, redact.ProfileLog, nil)
		if got := longChecked(t, s, name, in, true, "hunter7x"); got != "token="+mSecret+" tail7\nnext\n" {
			t.Errorf("%s: got %q", name, got[:min(len(got), 120)])
		}
	}
}

// 4.4 point 6 (fourth check, plant q12): where a block ends, the BEGIN lines before its END line
// on that line are walked in order; a block that is closed before the END line is passed over,
// and a BEGIN line after it without its own END line opens the next block. On a line that is
// held, the joined reading finds that block as well; on a line that is not read on (after a
// cut, or held too long) only this walk finds it.
func TestBlockBeforeEndLinePassesAClosedBlock(t *testing.T) {
	const rsaBegin = "-----BEGIN RSA " + "PRIVATE KEY-----"
	closed := "-----BEGIN " + "PRIVATE KEY-----a-----END " + "PRIVATE KEY----- "
	rest := "\nBODYLINE7\n" + closed + closed + rsaBegin + " " + ecEnd + " value77\nBODYLINE8\nmore88\n"
	for name, in := range map[string]string{
		"held line":                "x " + ecBegin + rest,
		"BEGIN line after a cut":   strings.Repeat("h", segSize+4500) + " token=" + ecBegin + rest,
		"held line grows too long": "a " + strings.Repeat("h", segSize-5000) + " " + ecBegin + "\nBODYLINE7\n" + closed + rsaBegin + " " + ecEnd + ">" + strings.Repeat("k", 9000) + " value77\nBODYLINE8\nmore88\n",
	} {
		for _, p := range allProfiles() {
			s := build(t, p, nil)
			got := longChecked(t, s, name, in, true, "BODYLINE", "value77", "more88")
			if !strings.HasSuffix(got, mSecret) {
				t.Errorf("%s %v: the output ends in %q", name, p, got[max(0, len(got)-60):])
			}
		}
	}
}

// 4.11 (fourth check, M2): one line of one-line blocks, each ending where the next begins. Each
// block on the dropped rest of the line ends once: the line's end and the walk of blockBefore
// are not looked for again from the start for each block, so the cost is linear in the line.
func TestBlocksOnOneLineLinear(t *testing.T) {
	tier.Need(t, tier.Unit)
	if raceEnabled {
		t.Skip("the race detector's cost per span spoils the ratio")
	}
	blk := "-----BEGIN EC " + "PRIVATE KEY-----k-----END EC " + "PRIVATE KEY-----"
	for _, p := range []redact.Profile{redact.ProfileLLM, redact.ProfileLog} {
		s := build(t, p, nil)
		small := bestScrub(s, strings.Repeat(blk, (128<<10)/len(blk))+"\n")
		d := bestScrub(s, strings.Repeat(blk, (1<<20)/len(blk))+"\n")
		t.Logf("%v: 1 MiB %v, 128 KiB %v", p, d, small)
		if d > 32*small+5*time.Millisecond { // 8 if linear, 64 if quadratic
			t.Errorf("%v: %v against %v for an eighth of the input", p, d, small)
		}
	}
}

// 4.11, T-33 (fourth check, the two inputs of seed 29): a long line, a match that the region
// before a cut finds just after that cut, and a match of the next region that begins before it.
// The region after the cut masks what the region before found after the cut (its reading had
// the whole line before it, as a later pass over the shorter output has), and it is settled
// with the output already written before it, not with the input that output stands for.
func TestRegionAfterCutKeepsTheMatchesOfTheOneBefore(t *testing.T) {
	s := build(t, redact.ProfileLog, r5Needles())
	// The first: a query value that takes the line's "a a a" up to the cut region, then a
	// pair whose name has no opening quote; whether it is a pair depends on the whole line.
	head := `x vtomr6ap\\v1xtkdnf\\"vw4li3l3" vt43bqxsvtv9cwao"https://` + "[REDACTED_PERSONAL]" +
		"my_password=vjt71gm6@vrgon42r.example.org/p?token=v8rbgkxf;my_password=vipv18ao?key="
	bad := 0
	places := 0
	for d := -300; d <= 300; d += stride(5, 50) {
		places++
		pad := strings.Repeat("a ", (61406+d-len(head))/2)
		in := `key="v1\` + "\n" + head + pad + `secret":"` + pw7 + `,key:"v7` + strings.Repeat(" a", 11000) + " token=v8\nnext\n"
		once := s.Scrub(nil, []byte(in))
		if string(s.Scrub(nil, once)) != string(once) {
			bad++
		}
	}
	if bad > 0 {
		t.Errorf("pair after the cut: %d of %d cut places not idempotent", bad, places)
	}
	g := strings.Repeat("ab,", 20470)
	for d := -9; d <= 9; d += stride(3, 9) {
		in := `token="v5;` + g[:len(g)+d-30] + "key: v6 token=" + ecBegin + "k" + ecEnd + `"token": "v99 ` + strings.Repeat("ab,", 11000) + " v7\nnext\n"
		longChecked(t, s, "block before the cut "+strconv.Itoa(d), in, true)
	}
}
