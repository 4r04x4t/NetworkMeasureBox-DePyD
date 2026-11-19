package main

import "testing"

// Integrator's decision for F-05a's golden harness: the allowances name single files and calls;
// a forbidden call in any other tests/ file is still reported, and an allowed file is relaxed
// for its named calls only.
func TestGoldenAllowancesAreFileNarrow(t *testing.T) {
	if !has(t, "tests/golden/other_test.go", RuleGetenv, "planted: getenv") {
		t.Error("os.Getenv in a tests/ file outside AllowedFiles is not reported")
	}
	if has(t, "tests/golden/p0_test.go", RuleGetenv, "os.Getenv") {
		t.Error("os.Getenv in tests/golden/p0_test.go is reported although AllowedFiles names it")
	}
	if !has(t, "tests/golden/p0_test.go", RuleRealClock, "planted: realclock") {
		t.Error("time.Now in tests/golden/p0_test.go is not reported; its allowance names no clock call")
	}
	for _, p := range AllowedFiles() {
		for _, r := range p.Rules {
			if r == RuleGetenv || r == RuleRealClock {
				t.Errorf("%s relaxes the whole %s rule; name the call", p.File, r)
			}
		}
	}
	if err := validateFiles(AllowedFiles()); err != nil {
		t.Fatal(err)
	}
}
