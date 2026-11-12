// Package conformance holds the suites that a fake and the real implementation of one F-04
// interface must both pass (brief F-06 5.3.2, REQ-TS-0205, REQ-CT-0013, KF-0074): a fake that
// passes the same cases as the real code cannot return an invented shape. The fake's package runs
// a suite in the unit tier; the real implementation's package runs the same suite in its tier.
//
// A suite is a list of cases. Each case says which implementations it applies to, so a case that
// only a fake can drive (a reboot, a suspend) is listed as such, never silently dropped.
package conformance

import (
	"fmt"
	"strings"
	"testing"
)

// Kind tells a suite what it runs on.
type Kind int

// The two kinds of implementation a suite runs on.
const (
	Fake Kind = iota + 1
	Real
)

func (k Kind) String() string {
	switch k {
	case Fake:
		return "fake"
	case Real:
		return "real"
	}
	return fmt.Sprintf("kind(%d)", int(k))
}

// Case is one behaviour of an interface.
type Case struct {
	Name string
	// FakeOnly marks a case that needs a control only a fake has; Reason says which.
	FakeOnly bool
	Reason   string
	Run      func(t testing.TB)
}

// Run runs every case that applies to kind as a subtest and logs the ones that do not, with
// their reason. It returns the names of the cases that ran.
func Run(t *testing.T, kind Kind, cases []Case) []string {
	t.Helper()
	if err := Validate(cases); err != nil {
		t.Fatalf("conformance: %v", err)
	}
	var ran []string
	for _, c := range cases {
		if c.FakeOnly && kind != Fake {
			t.Logf("conformance: case %s not applicable to the %s implementation: %s", c.Name, kind, c.Reason)
			continue
		}
		run := c.Run
		t.Run(c.Name, func(t *testing.T) { run(t) })
		ran = append(ran, c.Name)
	}
	return ran
}

// Validate checks a suite: unique names of the form of a Go subtest, a function each, and a
// reason for every fake-only case.
func Validate(cases []Case) error {
	seen := map[string]bool{}
	for _, c := range cases {
		if c.Name == "" || strings.ContainsAny(c.Name, " /") {
			return fmt.Errorf("case name %q: empty or with a space or slash", c.Name)
		}
		if seen[c.Name] {
			return fmt.Errorf("case %s listed twice", c.Name)
		}
		seen[c.Name] = true
		if c.Run == nil {
			return fmt.Errorf("case %s has no function", c.Name)
		}
		if c.FakeOnly && c.Reason == "" {
			return fmt.Errorf("fake-only case %s has no reason", c.Name)
		}
	}
	return nil
}
