package redact_test

import (
	"errors"
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/testbed/host"
	"nmb/platform"
)

// T-27: CheckArgv refuses an argv holding a needle of the kinds secret, chat, circuit, email or
// a token shape and names only the tool id and the index; a personal needle is refused unless
// the tool's entry allows that key.
func TestCheckArgv(t *testing.T) {
	sec := host.Secrets(t)
	n := redact.Needles{{Key: "s", Value: sec.New(), Kind: redact.KindSecret},
		{Key: "telegram.allowed_chat_ids", Value: "48151623", Kind: redact.KindChat},
		{Key: "isp.circuit_id", Value: "DEU.LINE.0815", Kind: redact.KindCircuit},
		{Key: "owner.email", Value: "box-owner", Kind: redact.KindEmail},
		{Key: "network.pppoe_username", Value: "dslq7xzk9w", Kind: redact.KindPersonal}}
	allow := func(tool platform.ToolID, key string) bool {
		return tool == "pppoe-discovery" && key == "network.pppoe_username"
	}
	s := build(t, redact.ProfileLog, n, redact.WithArgvAllow(allow))
	refused := map[string][]string{
		"secret": {"-p", n[0].Value}, "chat": {"--chat=48151623"}, "circuit": {"DEU.LINE.0815"},
		"email": {"box-owner"}, "shape": {"-k", "gh" + "p_" + strings.Repeat("a", 36)},
		"personal": {"-u", "dslq7xzk9w"},
	}
	for name, argv := range refused {
		err := s.CheckArgv("ping", append([]string{"-c", "1"}, argv...))
		var e *redact.Error
		if !errors.As(err, &e) || e.Code != redact.CodeArgvSecret || e.Tool != "ping" || e.Index != len(argv)+1 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), argv[len(argv)-1]) {
			t.Errorf("%s: the error names the argument", name)
		}
	}
	if err := s.CheckArgv("pppoe-discovery", []string{"-U", "dslq7xzk9w"}); err != nil {
		t.Errorf("an allowed personal argument refused: %v", err)
	}
	if err := s.CheckArgv("ping", []string{"-c", "3", "192.0.2.1"}); err != nil {
		t.Errorf("a plain argv refused: %v", err)
	}
}
