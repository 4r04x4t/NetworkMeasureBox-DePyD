package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
)

// The hash rule of the maintenance audit chain (F-04c 3.8.2): hash is the SHA-256, lower-case
// hex, over the bytes of the line with "hash":"" in place of the value; prev is the hash of the
// record before (64 zeros for seq 1 of a chain).

// ZeroHash is prev of a chain's first record.
const ZeroHash = "0000000000000000000000000000000000000000000000000000000000000000"

const hashMember = `"hash":"`

// AuditHashOK reports whether line carries hash as its one "hash" member in the compact form the
// box writes, and hash is the SHA-256 of the line with that value emptied. A line where the
// member text occurs other than once never links (a nested copy would make the rule ambiguous).
func AuditHashOK(line []byte, hash string) bool {
	if !hexOf(hash, AuditHashLen) {
		return false
	}
	member := []byte(hashMember + hash + `"`)
	at := bytes.Index(line, member)
	if at < 0 || bytes.Count(line, []byte(hashMember)) != 1 {
		return false
	}
	emptied := make([]byte, 0, len(line))
	emptied = append(emptied, line[:at+len(hashMember)]...)
	emptied = append(emptied, line[at+len(member)-1:]...)
	sum := sha256.Sum256(emptied)
	return hex.EncodeToString(sum[:]) == hash
}

// SealAudit fills the hash of a record written with "hash":"" (the writer's side of the rule;
// the box's audit writer and the tests use it). A line without exactly one empty hash member is
// returned unchanged with false.
func SealAudit(line []byte) ([]byte, bool) {
	empty := []byte(hashMember + `"`)
	if bytes.Count(line, []byte(hashMember)) != 1 || bytes.Count(line, empty) != 1 {
		return line, false
	}
	sum := sha256.Sum256(line)
	return bytes.Replace(line, empty, []byte(hashMember+hex.EncodeToString(sum[:])+`"`), 1), true
}
