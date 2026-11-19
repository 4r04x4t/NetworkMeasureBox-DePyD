package redact

// Kind is the kind of a masked value; it decides the marker (brief 4.2). The order of the
// constants is the precedence at equal span length (4.4 point 1, Overlap): a lower value wins.
type Kind uint8

// The kinds of brief 4.2, in the order of its table.
const (
	KindSecret Kind = iota + 1
	KindChat
	KindCircuit
	KindDDNS
	KindPersonal
	KindEmail
	KindPublicIP
	KindTailnet
	KindSite
	KindMAC
	KindLong
	kindEnd
)

// Minimum needle lengths of brief 4.11 (bytes of the raw value).
const (
	minExactNeedle = 4 // secret, chat, circuit: a substring anywhere
	minFoldNeedle  = 3 // personal, ddns, email, tailnet, site names
	boundaryNeedle = 3 // a folding needle of exactly this length matches at token boundaries only
)

type kindInfo struct {
	name   string
	marker string
	fold   bool
}

// kindTable is the constant table of brief 4.2 (markers.json's content until B-7 is merged).
func kindTable(k Kind) kindInfo {
	switch k {
	case KindSecret:
		return kindInfo{"secret", "[REDACTED_SECRET]", false}
	case KindChat:
		return kindInfo{"chat", "[REDACTED_CHAT_ID]", false}
	case KindCircuit:
		return kindInfo{"circuit", "[REDACTED_CIRCUIT_ID]", false}
	case KindDDNS:
		return kindInfo{"ddns", "[REDACTED_DDNS]", true}
	case KindPersonal:
		return kindInfo{"personal", "[REDACTED_PERSONAL]", true}
	case KindEmail:
		return kindInfo{"email", "[REDACTED_EMAIL]", true}
	case KindPublicIP:
		return kindInfo{"public_ip", "[REDACTED_PUBLIC_IP]", true}
	case KindTailnet:
		return kindInfo{"tailnet", "[REDACTED_TAILNET]", true}
	case KindSite:
		return kindInfo{"site", "[REDACTED_SITE]", true}
	case KindMAC:
		return kindInfo{"mac", "[MAC]", false}
	case KindLong:
		return kindInfo{"long", "[REDACTED_SECRET]", false}
	}
	return kindInfo{"", "", false}
}

// Valid reports whether k is one of the kinds of brief 4.2.
func (k Kind) Valid() bool { return k >= KindSecret && k < kindEnd }

// String is the kind's name of brief 4.2 (never a value).
func (k Kind) String() string { return kindTable(k).name }

// Marker is the fixed marker of the kind (brief 4.2). Kind mac has no fixed marker: its values
// get the pseudonym of 4.5 in profile llm and are kept elsewhere.
func (k Kind) Marker() string { return kindTable(k).marker }

// folds reports whether needles of the kind match with Unicode simple case folding (4.4 point 1).
func (k Kind) folds() bool { return kindTable(k).fold }

func (k Kind) minLen() int {
	if k.folds() {
		return minFoldNeedle
	}
	return minExactNeedle
}

// ParseKind returns the kind of a name of brief 4.2.
func ParseKind(name string) (Kind, bool) {
	for k := KindSecret; k < kindEnd; k++ {
		if kindTable(k).name == name {
			return k, true
		}
	}
	return 0, false
}

// Markers lists every fixed marker (for B-3's refusal of markers as values and for tests).
func Markers() []string {
	var out []string
	seen := map[string]bool{}
	for k := KindSecret; k < kindEnd; k++ {
		m := k.Marker()
		if k != KindMAC && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}
