package secret

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/bot/bottest"
)

// folder is a folder of the test user, mode 0700, and the secret file's path in it.
func folder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "nmb")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "bot-secret")
}

func put(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil { // #nosec G306 -- the mode under test
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// B-R03: the secret comes from standard input only, is stored 0600 and reads back.
func TestSecretOnlyFromStdin(t *testing.T) {
	path := folder(t)
	text := bottest.SecretFile("chat_ids = 4242, 4243", "language = hu", "name = Home box", "notify_speed = failed", "commands = false")
	if _, why := ReadInput(strings.NewReader(text), true); why != ReasonTerminal {
		t.Fatalf("a terminal: %q", why)
	}
	data, why := ReadInput(strings.NewReader(strings.TrimSuffix(text, "\n")), false)
	if why != "" || string(data) != text {
		t.Fatalf("input: %q", why)
	}
	if why := Write(path, data, me()); why != "" {
		t.Fatalf("write: %q", why)
	}
	st, err := os.Lstat(path)
	if err != nil || st.Mode() != 0o600 {
		t.Fatalf("mode %v %v", st.Mode(), err)
	}
	if _, err := os.Lstat(path + tmpSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Error("the temporary file is left")
	}
	s, why := Read(path, me())
	if why != "" || s.Usable() != "" {
		t.Fatalf("read: %q %q", why, s.Usable())
	}
	if got := string(s.Token.AppendPath(nil)); got != bottest.Token() {
		t.Error("the token read is not the token stored")
	}
	if fmt.Sprint(s.ChatIDs) != "[4242 4243]" || s.Language != "hu" || s.Name != "Home box" || s.NotifySpeed != NotifyFailed {
		t.Errorf("settings %+v", s)
	}
	staleLink(t, path, data)
	if why := Remove(path); why != "" {
		t.Fatal(why)
	}
	if _, why := Read(path, me()); why != ReasonMissing {
		t.Errorf("after the removal: %q", why)
	}
	if why := Remove(path); why != "" {
		t.Errorf("removing a missing file: %q", why)
	}
}

// staleLink: a stale temporary file that is a link is removed and never followed.
func staleLink(t *testing.T, path string, data []byte) {
	t.Helper()
	victim := filepath.Join(t.TempDir(), "victim")
	put(t, victim, "keep", 0o600)
	if err := os.Symlink(victim, path+tmpSuffix); err != nil {
		t.Fatal(err)
	}
	if why := Write(path, data, me()); why != "" {
		t.Fatalf("write over a stale link: %q", why)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" { // #nosec G304 -- the test's own file
		t.Error("the link's target was written")
	}
}

// fileCase is one refused or accepted file of TestSecretFileModeAndOwner.
type fileCase struct {
	name string
	make func(t *testing.T, path string)
	o    func() Owner
	want Reason
}

func fileCases() []fileCase {
	good := bottest.SecretFile("chat_ids = 4242")
	plain := func(mode os.FileMode) func(*testing.T, string) {
		return func(t *testing.T, p string) { put(t, p, good, mode) }
	}
	return []fileCase{
		{"0600", plain(0o600), me, ""},
		{"0400", plain(0o400), me, ""},
		{"0640", plain(0o640), me, ReasonMode},
		{"0604", plain(0o604), me, ReasonMode},
		{"0610", plain(0o610), me, ReasonMode},
		{"wrong owner", plain(0o600), func() Owner { return Owner{UID: me().UID + 1} }, ReasonWrongOwner},
		{"a symlink", func(t *testing.T, p string) {
			put(t, p+".real", good, 0o600)
			if err := os.Symlink(p+".real", p); err != nil {
				t.Fatal(err)
			}
		}, me, ReasonNotRegular},
		{"a FIFO", func(t *testing.T, p string) {
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				t.Fatal(err)
			}
		}, me, ReasonNotRegular},
		{"a second name", func(t *testing.T, p string) {
			put(t, p, good, 0o600)
			if err := os.Link(p, p+".link"); err != nil {
				t.Fatal(err)
			}
		}, me, ReasonNotRegular},
		{"513 bytes", func(t *testing.T, p string) { put(t, p, good+strings.Repeat("\n", MaxBytes+1-len(good)), 0o600) }, me, ReasonOversized},
		{"512 bytes", func(t *testing.T, p string) { put(t, p, good+strings.Repeat("\n", MaxBytes-len(good)), 0o600) }, me, ""},
		{"a second token line", func(t *testing.T, p string) { put(t, p, good+"token = "+bottest.OtherToken()+"\n", 0o600) }, me, ReasonDuplicateKey},
		{"missing", func(*testing.T, string) {}, me, ReasonMissing},
		{"a folder", func(t *testing.T, p string) {
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
		}, me, ReasonNotRegular},
	}
}

// B-R03, attack test 3: a file that is not the owner's 0600 regular file of at most 512 bytes
// with one token line is refused with its reason.
func TestSecretFileModeAndOwner(t *testing.T) {
	for _, c := range fileCases() {
		path := folder(t)
		c.make(t, path)
		if _, why := Read(path, c.o()); why != c.want {
			t.Errorf("%s: %q, want %q", c.name, why, c.want)
		}
	}
	// the folder: writable by others, or a link
	path := folder(t)
	put(t, path, bottest.SecretFile(), 0o600)
	if err := os.Chmod(filepath.Dir(path), 0o777); err != nil { // #nosec G302 -- the mode under test
		t.Fatal(err)
	}
	if _, why := Read(path, me()); why != ReasonMode {
		t.Errorf("a folder others write: %q", why)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(path), link); err != nil {
		t.Fatal(err)
	}
	if _, why := Read(filepath.Join(link, "bot-secret"), me()); why != ReasonNotRegular {
		t.Errorf("a folder that is a link: %q", why)
	}
}

// parseCases are contents and the reason each is refused with ("" taken).
func parseCases() map[string]Reason {
	tok := "token = " + bottest.Token() + "\n"
	return map[string]Reason{
		tok:                 "",
		"\n\n" + tok + "\n": "",
		"  token   =   " + bottest.Token() + "  \n": "",
		"":                                      ReasonNoToken,
		"chat_ids = 4242\n":                     ReasonNoToken,
		"token = \n":                            ReasonBadToken,
		"token = 4242:short\n":                  ReasonBadToken,
		"token = :" + bottest.TokenKey() + "\n": ReasonBadToken,
		"token = " + bottest.Token() + "/x\n":   ReasonBadToken,
		"token = " + bottest.Token() + strings.Repeat("a", 64) + "\n": ReasonBadToken,
		"token = 123456789012345678901:" + bottest.TokenKey() + "\n":  ReasonBadToken,
		tok + "# a comment\n":                            ReasonBadLine,
		tok + "chat_ids\n":                               ReasonBadLine,
		tok + "chat_ids = 4242\r\n":                      ReasonBadLine,
		tok + "name = a\x00b\n":                          ReasonBadLine,
		tok + "name = \xff\n":                            ReasonBadLine,
		tok + "password = x\n":                           ReasonUnknownKey,
		tok + "Token = x\n":                              ReasonUnknownKey,
		tok + "chat_ids = 1\nchat_ids = 2\n":             ReasonDuplicateKey,
		tok + "chat_ids = \n":                            ReasonBadChatIDs,
		tok + "chat_ids = 0\n":                           ReasonBadChatIDs,
		tok + "chat_ids = -4242\n":                       ReasonBadChatIDs,
		tok + "chat_ids = +4242\n":                       ReasonBadChatIDs,
		tok + "chat_ids = 04242\n":                       ReasonBadChatIDs,
		tok + "chat_ids = 4242,4242\n":                   ReasonBadChatIDs,
		tok + "chat_ids = 1,2,3,4,5\n":                   ReasonBadChatIDs,
		tok + "chat_ids = 1,2,3,4\n":                     "",
		tok + "chat_ids = 9007199254740992\n":            ReasonBadChatIDs,
		tok + "chat_ids = 9007199254740991\n":            "",
		tok + "chat_ids = 4242;4243\n":                   ReasonBadChatIDs,
		tok + "language = xx\n":                          ReasonBadLanguage,
		tok + "language = EN\n":                          ReasonBadLanguage,
		tok + "language = pt_br\n":                       "",
		tok + "name = \n":                                ReasonBadName,
		tok + "name = a/b\n":                             ReasonBadName,
		tok + "name = <b>x</b>\n":                        ReasonBadName,
		tok + "name = " + strings.Repeat("a", 25) + "\n": ReasonBadName,
		tok + "name = " + strings.Repeat("á", 24) + "\n": "",
		tok + "notify_speed = sometimes\n":               ReasonBadNotify,
		tok + "notify_speed = none\n":                    "",
		tok + "commands = true\n":                        ReasonBadCommands,
		tok + "commands = false\n":                       "",
	}
}

// B-R23: every refused content has its reason code, and no value of the file.
func TestBadSecretFileReasons(t *testing.T) {
	for text, want := range parseCases() {
		s, why := Parse([]byte(text))
		if why != want {
			t.Errorf("%q: %q, want %q", strings.ReplaceAll(text, bottest.Token(), "<token>"), why, want)
		}
		if why != "" && (s.Token.Set() || len(s.ChatIDs) != 0) {
			t.Errorf("a refused file gave settings")
		}
		if bottest.Leak(string(why)) != "" {
			t.Error("a reason holds the token")
		}
	}
	s, _ := Parse([]byte(bottest.SecretFile()))
	if s.Usable() != ReasonNoChatIDs || s.Language != DefaultLanguage || s.Name != DefaultName || s.NotifySpeed != NotifyAll {
		t.Errorf("defaults %+v, usable %q", s, s.Usable())
	}
	if (Settings{}).Usable() != ReasonNoToken {
		t.Error("the zero settings are usable")
	}
}

type holder struct {
	Open   Token
	closed Token
	ptr    *Token
}

// B-R04: the token prints as the mask with every verb, alone, inside a struct, as JSON and in
// an error; a hidden field shows no byte of it either.
func TestTokenTypePrintsMasked(t *testing.T) {
	tok, ok := NewToken([]byte(bottest.Token()))
	if !ok {
		t.Fatal("the fake token has not the token's form")
	}
	h := holder{Open: tok, closed: tok, ptr: &tok}
	decimal := strings.Trim(fmt.Sprint([]byte(bottest.TokenKey())), "[]")
	var out []string
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%c", "%U", "%T", "%p", "%08v"} {
		out = append(out, fmt.Sprintf(verb, tok), fmt.Sprintf(verb, &tok), fmt.Sprintf(verb, h), fmt.Sprintf(verb, &h),
			fmt.Sprintf(verb, []Token{tok}), fmt.Sprintf(verb, map[string]Token{"t": tok}),
			fmt.Sprintf(verb, Settings{Token: tok}), fmt.Sprintf(verb, fmt.Errorf("wrapped: %v %s", tok, tok)))
	}
	j, err := json.Marshal(struct{ T Token }{tok})
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, string(j), tok.String(), tok.GoString())
	for _, text := range out {
		if bottest.Leak(text) != "" || strings.Contains(text, decimal) || strings.Contains(text, fmt.Sprintf("%x", bottest.TokenKey())) {
			t.Fatalf("the token is printed: %s", strings.ReplaceAll(text, bottest.Token(), "<token>"))
		}
	}
	if fmt.Sprintf("%v", tok) != Masked || string(j) != `{"T":"`+Masked+`"}` {
		t.Errorf("not the mask: %v %s", tok, j)
	}
	other := tok
	tok.Wipe()
	if tok.Set() || other.Set() || len(other.AppendPath(nil)) != 0 {
		t.Error("a wiped token still holds bytes")
	}
	if _, ok := NewToken(nil); ok || (Token{}).Set() || (Token{}).AppendPath([]byte("x"))[0] != 'x' {
		t.Error("the zero token")
	}
}

// AppendPath is the one reader of the token's bytes: outside this package only the Telegram
// client's request line calls it (brief 5.6).
func TestTokenBytesHaveOneReader(t *testing.T) {
	var users []string
	for _, root := range []string{"..", "../../../cmd/nmb-bot"} {
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p) // #nosec G304 -- a source file of this module
			if err != nil {
				return err
			}
			if n := strings.Count(string(b), ".AppendPath("); n > 0 {
				users = append(users, fmt.Sprintf("%s:%d", filepath.ToSlash(p), n))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(users) != "[../tg/request.go:1]" {
		t.Errorf("the token's bytes are read in %v, want one call in tg/request.go", users)
	}
}
