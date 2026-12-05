package portal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// The vault keeps saved portal logins encrypted with the device's own key (AES-256-GCM, the
// network's name as additional data). The key is a root-only file of nmb-netd's state, never in
// a backup, bundle or report; a copy of the logins file alone opens nothing.
const (
	keyLen    = 32
	vaultMax  = 64 << 10
	loginsMax = 32
)

// Vault is the key file and the logins file.
type Vault struct {
	KeyFile, File string
}

// ErrVault is a store that cannot be read or written.
var ErrVault = errors.New("portal: the login store cannot be used")

func (v Vault) key() ([]byte, error) {
	k, err := os.ReadFile(v.KeyFile)
	if err == nil && len(k) == keyLen {
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, ErrVault
	}
	k = make([]byte, keyLen)
	if _, err := io.ReadFull(rand.Reader, k); err != nil {
		return nil, ErrVault
	}
	if err := writeAtomic(v.KeyFile, k); err != nil {
		return nil, ErrVault
	}
	return k, nil
}

func (v Vault) aead() (cipher.AEAD, error) {
	k, err := v.key()
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, ErrVault
	}
	return cipher.NewGCM(b)
}

// Load reads every saved login; a sealed entry that does not open is left out.
func (v Vault) Load() (map[string]Login, error) {
	out := map[string]Login{}
	b, err := os.ReadFile(v.File)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil || len(b) > vaultMax {
		return out, ErrVault
	}
	var sealed map[string][]byte
	if json.Unmarshal(b, &sealed) != nil {
		return out, ErrVault
	}
	g, err := v.aead()
	if err != nil {
		return out, err
	}
	for net, box := range sealed {
		if len(box) < g.NonceSize() {
			continue
		}
		plain, err := g.Open(nil, box[:g.NonceSize()], box[g.NonceSize():], []byte(net))
		var l Login
		if err != nil || json.Unmarshal(plain, &l) != nil || l.Network != net {
			continue
		}
		out[net] = l
	}
	return out, nil
}

// Save writes all logins (at most loginsMax).
func (v Vault) Save(all map[string]Login) error {
	if len(all) > loginsMax {
		return ErrVault
	}
	g, err := v.aead()
	if err != nil {
		return err
	}
	sealed := map[string][]byte{}
	for net, l := range all {
		plain, _ := json.Marshal(l) // #nosec G117 -- sealed below, the purpose of the vault
		nonce := make([]byte, g.NonceSize())
		if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
			return ErrVault
		}
		sealed[net] = g.Seal(nonce, nonce, plain, []byte(net))
	}
	b, _ := json.Marshal(sealed)
	if len(b) > vaultMax {
		return ErrVault
	}
	return writeAtomic(v.File, b)
}

func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".portal-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
