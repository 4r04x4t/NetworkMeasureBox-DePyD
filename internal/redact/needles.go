package redact

import (
	"net/netip"
	"strings"
	"unicode/utf8"
)

// Limits of brief 4.11 (proposed values, †).
const (
	MaxNeedles     = 1024      // needles per scrubber, every variant counted
	MaxNeedleBytes = 128 << 10 // needle bytes per scrubber, every variant counted
)

// Needle is one registered value with its kind (5.2). Key names where it came from (a settings
// key such as "pppoe.username", a holder id, "run"): it decides the argv allow-list and is the
// only thing a leak report may print. Value is never printed.
type Needle struct {
	Key   string
	Value string
	Kind  Kind
}

// Needles is a set of needles.
type Needles []Needle

// addrNeedle is a registered address or prefix (4.4 point 1: parsed once, matched in every
// textual form by the address detector).
type addrNeedle struct {
	prefix netip.Prefix
	kind   Kind
	key    int
}

// needleSet is the compiled form of the needles of one scrubber.
type needleSet struct {
	exact   *automaton // secret, chat, circuit: raw bytes
	fold    *automaton // the folding kinds: simple-folded runes
	addrs   []addrNeedle
	keys    []string
	longest int // longest form in bytes (the Writer's look-back)
}

type formList struct {
	forms [][]byte
	pats  []pattern
	count int
	bytes int
}

// compileNeedles builds the needle set; over the limits of 4.11 it fails with too_many_needles.
func compileNeedles(needles Needles) (*needleSet, error) {
	set := &needleSet{keys: make([]string, len(needles))}
	var exact, fold formList
	for i, n := range needles {
		set.keys[i] = n.Key
		if !n.Kind.Valid() || n.Kind == KindLong {
			return nil, newError(CodeInvalid, "kind")
		}
		if n.Value == "" {
			continue
		}
		if a, ok := addrOf(n); ok {
			set.addrs = append(set.addrs, addrNeedle{a, n.Kind, i})
			continue
		}
		kind := n.Kind
		if kind == KindMAC {
			if _, ok := parseMACText([]byte(n.Value)); ok {
				continue // matched by the MAC detector of 4.5 in every form
			}
			kind = KindPersonal // 4.3: a mac value that is not a MAC address
		}
		if len(n.Value) < kind.minLen() {
			continue // below the kind's minimum (4.11); structural rules still apply
		}
		target := &exact
		if kind.folds() {
			target = &fold
		}
		target.add(n.Value, kind, i)
		if exact.count+fold.count > MaxNeedles || exact.bytes+fold.bytes > MaxNeedleBytes {
			return nil, newError(CodeTooManyNeedles, "")
		}
	}
	set.exact = newAutomaton(exact.forms, exact.pats)
	set.fold = newAutomaton(fold.forms, fold.pats)
	set.longest = max(longestForm(exact.forms), longestForm(fold.forms))
	return set, nil
}

func (l *formList) add(value string, kind Kind, key int) {
	boundary := kind.folds() && len(value) == boundaryNeedle
	for _, v := range variants(value) {
		form := []byte(v)
		if kind.folds() {
			form = foldString(v)
		}
		l.forms = append(l.forms, form)
		l.pats = append(l.pats, pattern{kind: kind, length: len(form),
			runes: utf8.RuneCount(form), boundary: boundary, key: key})
		l.count++
		l.bytes += len(form)
	}
}

func longestForm(forms [][]byte) int {
	n := 0
	for _, f := range forms {
		n = max(n, len(f))
	}
	return n
}

// addrOf parses the value of an address kind as an address or prefix.
func addrOf(n Needle) (netip.Prefix, bool) {
	if n.Kind != KindPublicIP && n.Kind != KindTailnet && n.Kind != KindSite {
		return netip.Prefix{}, false
	}
	v := strings.TrimSpace(n.Value)
	if p, err := netip.ParsePrefix(v); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(v); err == nil {
		a = a.WithZone("").Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

// Class is a key's class of spec/config/keys.json (F-04a 3.5): P plain, I personal, S secret.
type Class byte

// The classes of F-04a 3.5.
const (
	ClassPlain    Class = 'P'
	ClassPersonal Class = 'I'
	ClassSecret   Class = 'S'
)

// Setting is one key of the settings snapshot with its schema row (F-04a 3.5; kind of B-1).
type Setting struct {
	Key     string
	Value   string
	Default string
	Class   Class
	Kind    Kind
}

// SettingsNeedles are the needles of the settings (4.1 point 1): every non-empty value of an I
// or S key, except a value equal to its key's default. A key without a known class or kind is a
// secret (unknown keys count as S, kind secret; F-04a 3.4.1); a key with no default (a generated
// one) is always a needle.
func SettingsNeedles(settings []Setting) Needles {
	var out Needles
	for _, s := range settings {
		if s.Class == ClassPlain || s.Value == "" || (s.Default != "" && s.Value == s.Default) {
			continue
		}
		kind := s.Kind
		if (s.Class != ClassPersonal && s.Class != ClassSecret) || !kind.Valid() || kind == KindLong {
			kind = KindSecret
		}
		out = append(out, Needle{Key: s.Key, Value: s.Value, Kind: kind})
	}
	return out
}
