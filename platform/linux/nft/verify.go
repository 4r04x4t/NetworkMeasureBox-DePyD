package nft

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"nmb/platform/linux/nl"
)

// maxDepth bounds the nesting a dumped expression may have.
const maxDepth = 5

// errDepth is a dump nested deeper than any expression NMB writes.
var errDepth = errors.New("nft: expression nested too deep")

// Exprs is the normalized form of an NFTA_RULE_EXPRESSIONS payload: one string per expression,
// its name and every attribute (type and bytes, nested ones in braces), attributes sorted by
// type. The same function reads what NMB encodes and what the kernel dumps, so a rule is equal
// only when every attribute is (an unknown attribute or expression makes it unequal).
func Exprs(order binary.ByteOrder, b []byte) ([]string, error) {
	elems, err := nl.ParseAttrs(order, b)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(elems))
	for _, el := range elems {
		if el.Type != unix.NFTA_LIST_ELEM {
			return nil, fmt.Errorf("nft: list attribute %d", el.Type)
		}
		attrs, err := el.Attrs()
		if err != nil {
			return nil, err
		}
		name, ok := nl.Find(attrs, unix.NFTA_EXPR_NAME)
		if !ok {
			return nil, errors.New("nft: expression without a name")
		}
		s := name.String()
		if data, ok := nl.Find(attrs, unix.NFTA_EXPR_DATA); ok {
			if s, err = exprText(s, data); err != nil {
				return nil, err
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// exprText is a named expression with its data as comparable text.
func exprText(s string, data nl.Attr) (string, error) {
	if n, done, err := normalize(s, data); done || err != nil {
		return n, err
	}
	flat, err := flatten(data, dataNests(s), 1)
	if s == "exthdr" { // the kernel dumps a zero NFTA_EXTHDR_FLAGS a write may not carry
		flat = strings.Replace(flat, ",5=00000000", "", 1)
	}
	if err != nil {
		return "", err
	}
	return s + flat, nil
}

func sortedCopy(p []string) []string {
	q := slices.Clone(p)
	slices.Sort(q)
	return q
}

// dataNests are the attributes of an expression's data that hold an nft_data nest (the
// kernel dumps nests without NLA_F_NESTED, so the shape comes from nf_tables.h, not the flag).
func dataNests(expr string) []uint16 {
	switch expr {
	case "cmp":
		return []uint16{unix.NFTA_CMP_DATA}
	case "bitwise":
		return []uint16{unix.NFTA_BITWISE_MASK, unix.NFTA_BITWISE_XOR}
	case "immediate":
		return []uint16{unix.NFTA_IMMEDIATE_DATA}
	}
	return nil
}

// flatten writes a nest's attributes sorted; nests lists which of them are nests themselves
// (level 1: the expression's data; level 2: nft_data, whose NFTA_DATA_VERDICT is a nest;
// level 3: the verdict, all leaves).
func flatten(a nl.Attr, nests []uint16, depth int) (string, error) {
	if depth > maxDepth {
		return "", errDepth
	}
	attrs, err := a.Attrs()
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(attrs))
	for _, x := range attrs {
		v := hex.EncodeToString(x.Data)
		switch {
		case slices.Contains(nests, x.Type) && depth == 1:
			v, err = flatten(x, []uint16{unix.NFTA_DATA_VERDICT}, depth+1)
		case slices.Contains(nests, x.Type):
			v, err = flatten(x, nil, depth+1)
		}
		if err != nil {
			return "", err
		}
		parts = append(parts, strconv.Itoa(int(x.Type))+"="+v)
	}
	slices.Sort(parts)
	return "{" + strings.Join(parts, ",") + "}", nil
}

// dumpedChain is one chain as the kernel lists it.
type dumpedChain struct {
	table        string
	name, typ    string
	hook, policy uint32
	prio         int32
	rules        [][]string
}

func chainKey(c dumpedChain) string {
	return fmt.Sprintf("%s %s hook %d prio %d policy %d", c.name, c.typ, c.hook, c.prio, c.policy)
}

func decodeChain(order binary.ByteOrder, m nl.Message) (dumpedChain, error) {
	var c dumpedChain
	if len(m.Data) < 4 {
		return c, errors.New("nft: short chain message")
	}
	attrs, err := nl.ParseAttrs(order, m.Data[4:])
	if err != nil {
		return c, err
	}
	for _, a := range attrs {
		switch a.Type {
		case unix.NFTA_CHAIN_TABLE:
			c.table = a.String()
		case unix.NFTA_CHAIN_NAME:
			c.name = a.String()
		case unix.NFTA_CHAIN_TYPE:
			c.typ = a.String()
		case unix.NFTA_CHAIN_POLICY:
			c.policy = be32of(a)
		case unix.NFTA_CHAIN_HOOK:
			c.hook, c.prio, err = decodeHook(a)
		}
	}
	return c, err
}

func decodeHook(a nl.Attr) (uint32, int32, error) {
	hs, err := a.Attrs()
	if err != nil {
		return 0, 0, err
	}
	var num uint32
	var prio int32
	for _, h := range hs {
		switch h.Type {
		case unix.NFTA_HOOK_HOOKNUM:
			num = be32of(h)
		case unix.NFTA_HOOK_PRIORITY:
			prio = int32(be32of(h)) // #nosec G115 -- the kernel's signed be32
		}
	}
	return num, prio, nil
}

func be32of(a nl.Attr) uint32 {
	if len(a.Data) != 4 {
		return ^uint32(0)
	}
	return binary.BigEndian.Uint32(a.Data)
}

// decodeRule gives the rule's table, chain and normalized expressions.
func decodeRule(order binary.ByteOrder, m nl.Message) (string, string, []string, error) {
	if len(m.Data) < 4 {
		return "", "", nil, errors.New("nft: short rule message")
	}
	attrs, err := nl.ParseAttrs(order, m.Data[4:])
	if err != nil {
		return "", "", nil, err
	}
	table, _ := nl.Find(attrs, unix.NFTA_RULE_TABLE)
	chain, _ := nl.Find(attrs, unix.NFTA_RULE_CHAIN)
	ex, ok := nl.Find(attrs, unix.NFTA_RULE_EXPRESSIONS)
	if !ok {
		return table.String(), chain.String(), []string{}, nil
	}
	list, err := Exprs(order, ex.Data)
	return table.String(), chain.String(), list, err
}

// compare says what differs between the model and the dump ("" when equal).
func (e enc) compare(t Table, chains []dumpedChain) (string, error) {
	if len(chains) != len(t.Chains) {
		return fmt.Sprintf("%d chains, want %d", len(chains), len(t.Chains)), nil
	}
	for _, c := range t.Chains {
		i := slices.IndexFunc(chains, func(d dumpedChain) bool { return d.name == c.Name })
		if i < 0 {
			return "chain " + c.Name + " missing", nil
		}
		want := dumpedChain{name: c.Name, typ: c.Type, hook: c.Hook, prio: c.Priority, policy: nfAccept}
		if chainKey(chains[i]) != chainKey(want) {
			return "chain " + chainKey(chains[i]) + ", want " + chainKey(want), nil
		}
		if d, err := e.compareRules(c, chains[i].rules); d != "" || err != nil {
			return d, err
		}
	}
	return "", nil
}

func (e enc) compareRules(c Chain, got [][]string) (string, error) {
	if len(got) != len(c.Rules) {
		return fmt.Sprintf("chain %s has %d rules, want %d", c.Name, len(got), len(c.Rules)), nil
	}
	for i, r := range c.Rules {
		b, err := e.ruleExprs(r)
		if err != nil {
			return "", err
		}
		want, err := Exprs(e.order, b)
		if err != nil {
			return "", err
		}
		if !slices.Equal(want, got[i]) {
			return fmt.Sprintf("chain %s rule %d (%s): got %v want %v", c.Name, i, RuleText(r), got[i], want), nil
		}
	}
	return "", nil
}
