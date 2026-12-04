// Package donate holds the project's donation addresses (package SUPPORT; Python's
// nmb/common/donate.py): one list that the Web UI build, the public results page, the bot and
// "nmbd --donate" all read, so a change is made here only. donate_test.go checks every
// address's checksum (base58 for Solana, bech32/bech32m for Bitcoin, EIP-55 for EVM), so a
// mistyped character fails the tests instead of sending money elsewhere.
package donate

import "strings"

// Address is one donation address.
type Address struct {
	Key     string // stable id
	Network string // shown as is (network names are not translated)
	Address string
}

var addresses = [...]Address{
	{"sol", "Solana", "An7eoFNzfVwudvHJNte8pB2xRh85uP4CN18zERVNWAWj"},
	{"btc_segwit", "Bitcoin (Native SegWit)", "bc1q6syess8m43gsw8zlykkvuvcg0qhxv8dmtvjehm"},
	{"btc_taproot", "Bitcoin (Taproot)", "bc1pfwmanxzpa3d52trthxxvd70m9dmguwt09tzcwufdwptgjr23nevq6g7l9g"},
	{"evm", "Ethereum / BNB / Polygon / ERC-20 (EVM)", "0x23B12da9f4a224e7Fad4CCa5B17Bb450F3d4ABC4"},
}

// Addresses returns a copy of the list, in the order the screens show it.
func Addresses() []Address { return append([]Address(nil), addresses[:]...) }

// PlainText is one "network: address" line per address, each after indent (terminals, logs).
func PlainText(indent string) string {
	lines := make([]string, len(addresses))
	for i, a := range addresses {
		lines[i] = indent + a.Network + ": " + a.Address
	}
	return strings.Join(lines, "\n")
}
