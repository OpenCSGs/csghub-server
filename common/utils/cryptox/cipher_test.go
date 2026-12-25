package cryptox

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var (
	testMasterKey = []byte("0123456789abcdef0123456789abcdef")
	testSalt      = []byte("0123456789abcdef")
)

type failingReader struct{}

type wrongBlockSize struct{}

// BlockSize returns a non-AES block size to force cipher.NewGCM validation failure.
func (w wrongBlockSize) BlockSize() int {
	return 8
}

// Encrypt is a no-op block method used only to satisfy cipher.Block in tests.
func (w wrongBlockSize) Encrypt(dst, src []byte) {
	copy(dst, src)
}

// Decrypt is a no-op block method used only to satisfy cipher.Block in tests.
func (w wrongBlockSize) Decrypt(dst, src []byte) {
	copy(dst, src)
}

// Read always fails so tests can verify nonce generation error handling.
func (f failingReader) Read(_ []byte) (int, error) {
	return 0, errors.New("random failed")
}

// TestNewCipherValidatesConfig verifies weak or missing keying material is rejected.
func TestNewCipherValidatesConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "missing master key",
			cfg: Config{
				Salt: testSalt,
			},
		},
		{
			name: "short master key",
			cfg: Config{
				MasterKey: []byte("short"),
				Salt:      testSalt,
			},
		},
		{
			name: "missing salt",
			cfg: Config{
				MasterKey: testMasterKey,
			},
		},
		{
			name: "short salt",
			cfg: Config{
				MasterKey: testMasterKey,
				Salt:      []byte("short"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cipher, err := NewCipher(tt.cfg)
			if err == nil {
				t.Fatal("expected config error")
			}
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("expected ErrInvalidConfig, got %v", err)
			}
			if cipher != nil {
				t.Fatalf("expected nil cipher, got %#v", cipher)
			}
		})
	}
}

// TestCipherEncryptDecryptString verifies the string helper round-trips versioned ciphertext.
func TestCipherEncryptDecryptString(t *testing.T) {
	cipher := newTestCipher(t, "credential/token/")

	ciphertext, err := cipher.EncryptString("secret-token", "user-1")
	if err != nil {
		t.Fatalf("encrypt string: %v", err)
	}
	if !strings.HasPrefix(ciphertext, "v1:") {
		t.Fatalf("expected v1 ciphertext prefix, got %q", ciphertext)
	}
	if strings.Contains(ciphertext, "secret-token") {
		t.Fatalf("ciphertext contains plaintext: %q", ciphertext)
	}

	plaintext, err := cipher.DecryptString(ciphertext, "user-1")
	if err != nil {
		t.Fatalf("decrypt string: %v", err)
	}
	if plaintext != "secret-token" {
		t.Fatalf("expected plaintext %q, got %q", "secret-token", plaintext)
	}
}

// TestCipherEncryptDecryptBytes verifies the byte helper preserves arbitrary binary plaintext.
func TestCipherEncryptDecryptBytes(t *testing.T) {
	cipher := newTestCipher(t, "blob/")
	plaintext := []byte{0, 1, 2, 3, 255}

	ciphertext, err := cipher.Encrypt(plaintext, "repo-1")
	if err != nil {
		t.Fatalf("encrypt bytes: %v", err)
	}

	decrypted, err := cipher.Decrypt(ciphertext, "repo-1")
	if err != nil {
		t.Fatalf("decrypt bytes: %v", err)
	}
	if string(decrypted) != string(plaintext) {
		t.Fatalf("expected decrypted bytes %v, got %v", plaintext, decrypted)
	}
}

// TestCipherEncryptDecryptMultiPartScope verifies multi-part scopes round-trip and resist part-boundary collisions.
func TestCipherEncryptDecryptMultiPartScope(t *testing.T) {
	cipher := newTestCipher(t, "multipart/")

	ciphertext, err := cipher.EncryptString("secret-token", "user", "42", "repo", "7")
	if err != nil {
		t.Fatalf("encrypt multi-part scope: %v", err)
	}

	plaintext, err := cipher.DecryptString(ciphertext, "user", "42", "repo", "7")
	if err != nil {
		t.Fatalf("decrypt multi-part scope: %v", err)
	}
	if plaintext != "secret-token" {
		t.Fatalf("expected plaintext %q, got %q", "secret-token", plaintext)
	}

	// A scope whose parts concatenate to the same bytes but split differently must not decrypt,
	// proving the length-prefixed join keeps part boundaries part of the derived key.
	_, err = cipher.DecryptString(ciphertext, "user", "427", "epo", "7")
	if err == nil {
		t.Fatal("expected decrypt error for ambiguous part regrouping")
	}
	if !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext, got %v", err)
	}
}

// TestCipherEncryptDecryptEmptyPlaintext verifies empty plaintext remains distinct from failures.
func TestCipherEncryptDecryptEmptyPlaintext(t *testing.T) {
	cipher := newTestCipher(t, "empty/")

	ciphertext, err := cipher.EncryptString("", "")
	if err != nil {
		t.Fatalf("encrypt empty plaintext: %v", err)
	}

	plaintext, err := cipher.DecryptString(ciphertext, "")
	if err != nil {
		t.Fatalf("decrypt empty plaintext: %v", err)
	}
	if plaintext != "" {
		t.Fatalf("expected empty plaintext, got %q", plaintext)
	}
}

// TestCipherUsesDifferentNonceForEachEncryption verifies AES-GCM uses a fresh nonce per encryption.
func TestCipherUsesDifferentNonceForEachEncryption(t *testing.T) {
	cipher := newTestCipher(t, "nonce/")

	first, err := cipher.EncryptString("same-plaintext", "same-scope")
	if err != nil {
		t.Fatalf("first encrypt: %v", err)
	}
	second, err := cipher.EncryptString("same-plaintext", "same-scope")
	if err != nil {
		t.Fatalf("second encrypt: %v", err)
	}
	if first == second {
		t.Fatal("expected different ciphertexts for repeated encryption")
	}
}

// TestCipherRejectsWrongScope verifies scope participates in key derivation.
func TestCipherRejectsWrongScope(t *testing.T) {
	cipher := newTestCipher(t, "scope/")

	ciphertext, err := cipher.EncryptString("secret-token", "user-1")
	if err != nil {
		t.Fatalf("encrypt string: %v", err)
	}

	_, err = cipher.DecryptString(ciphertext, "user-2")
	if err == nil {
		t.Fatal("expected decrypt error for wrong scope")
	}
	if !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext, got %v", err)
	}
}

// TestCipherRejectsWrongInfoPrefix verifies InfoPrefix domain-separates derived keys.
func TestCipherRejectsWrongInfoPrefix(t *testing.T) {
	first := newTestCipher(t, "first/")
	second := newTestCipher(t, "second/")

	ciphertext, err := first.EncryptString("secret-token", "shared-scope")
	if err != nil {
		t.Fatalf("encrypt string: %v", err)
	}

	_, err = second.DecryptString(ciphertext, "shared-scope")
	if err == nil {
		t.Fatal("expected decrypt error for wrong info prefix")
	}
	if !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected ErrInvalidCiphertext, got %v", err)
	}
}

// TestCipherRejectsMalformedCiphertext verifies version, encoding, and length validation.
func TestCipherRejectsMalformedCiphertext(t *testing.T) {
	cipher := newTestCipher(t, "malformed/")

	tests := []struct {
		name       string
		ciphertext string
		wantErr    error
	}{
		{
			name:       "unsupported version",
			ciphertext: "v2:abcd",
			wantErr:    ErrUnsupportedVersion,
		},
		{
			name:       "missing separator",
			ciphertext: "not-versioned",
			wantErr:    ErrUnsupportedVersion,
		},
		{
			name:       "invalid base64",
			ciphertext: "v1:not valid base64",
			wantErr:    ErrInvalidCiphertext,
		},
		{
			name:       "too short",
			ciphertext: "v1:AQID",
			wantErr:    ErrInvalidCiphertext,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := cipher.DecryptString(tt.ciphertext, "scope")
			if err == nil {
				t.Fatal("expected decrypt error")
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected %v, got %v", tt.wantErr, err)
			}
		})
	}
}

// TestCipherDetectsTamperedCiphertext verifies AEAD integrity: any single-bit change in the
// nonce or sealed bytes must cause authentication to fail rather than return wrong plaintext.
func TestCipherDetectsTamperedCiphertext(t *testing.T) {
	cipher := newTestCipher(t, "tamper/")

	encoded, err := cipher.EncryptString("secret-token", "user-1")
	if err != nil {
		t.Fatalf("encrypt string: %v", err)
	}

	payload := strings.TrimPrefix(encoded, "v1:")
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	// Flip one bit in every byte position (nonce + ciphertext + tag) and require rejection.
	for i := range raw {
		mutated := append([]byte(nil), raw...)
		mutated[i] ^= 0x01
		tampered := "v1:" + base64.RawURLEncoding.EncodeToString(mutated)

		_, err := cipher.DecryptString(tampered, "user-1")
		if err == nil {
			t.Fatalf("expected tamper at byte %d to fail authentication", i)
		}
		if !errors.Is(err, ErrInvalidCiphertext) {
			t.Fatalf("expected ErrInvalidCiphertext at byte %d, got %v", i, err)
		}
	}
}

// TestCipherConcurrentUseIsRaceFree verifies a single Cipher can encrypt and decrypt from many
// goroutines at once. Run with -race to catch shared mutable state.
func TestCipherConcurrentUseIsRaceFree(t *testing.T) {
	cipher := newTestCipher(t, "concurrent/")

	const goroutines = 32
	var wg sync.WaitGroup
	wg.Add(goroutines)
	errCh := make(chan error, goroutines)

	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			scope := "worker-" + strconv.Itoa(id)
			for i := 0; i < 50; i++ {
				ciphertext, err := cipher.EncryptString("payload", scope)
				if err != nil {
					errCh <- err
					return
				}
				plaintext, err := cipher.DecryptString(ciphertext, scope)
				if err != nil {
					errCh <- err
					return
				}
				if plaintext != "payload" {
					errCh <- errors.New("plaintext mismatch under concurrency")
					return
				}
			}
		}(g)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent cipher use failed: %v", err)
	}
}

// TestCipherReturnsRandomReaderError verifies nonce generation failures are returned.
func TestCipherReturnsRandomReaderError(t *testing.T) {
	cipher := newTestCipher(t, "random/")
	cipher.random = failingReader{}

	_, err := cipher.EncryptString("secret", "scope")
	if err == nil {
		t.Fatal("expected random reader error")
	}
	if !strings.Contains(err.Error(), "generate nonce") {
		t.Fatalf("expected nonce error, got %v", err)
	}
}

// TestCipherRejectsUninitializedCipher verifies nil and zero-value ciphers fail closed.
func TestCipherRejectsUninitializedCipher(t *testing.T) {
	var nilCipher *Cipher
	_, err := nilCipher.EncryptString("secret", "scope")
	if err == nil {
		t.Fatal("expected nil cipher encrypt error")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}

	_, err = nilCipher.DecryptString("v1:AQID", "scope")
	if err == nil {
		t.Fatal("expected nil cipher decrypt error")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}

	cipher := &Cipher{}
	_, err = cipher.EncryptString("secret", "scope")
	if err == nil {
		t.Fatal("expected uninitialized cipher encrypt error")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

// TestCipherFallsBackToCryptoRandWhenReaderIsNil verifies a nil internal reader remains usable.
func TestCipherFallsBackToCryptoRandWhenReaderIsNil(t *testing.T) {
	cipher := newTestCipher(t, "nil-random/")
	cipher.random = nil

	ciphertext, err := cipher.EncryptString("secret", "scope")
	if err != nil {
		t.Fatalf("encrypt with nil random reader: %v", err)
	}
	plaintext, err := cipher.DecryptString(ciphertext, "scope")
	if err != nil {
		t.Fatalf("decrypt with nil random reader: %v", err)
	}
	if plaintext != "secret" {
		t.Fatalf("expected plaintext %q, got %q", "secret", plaintext)
	}
}

// TestNewGCMRejectsInvalidKeyLength verifies AES key length errors are wrapped consistently.
func TestNewGCMRejectsInvalidKeyLength(t *testing.T) {
	_, err := newGCM([]byte("short"))
	if err == nil {
		t.Fatal("expected invalid key length error")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

// TestNewGCMRejectsInvalidBlockSize verifies GCM block-size errors are wrapped consistently.
func TestNewGCMRejectsInvalidBlockSize(t *testing.T) {
	_, err := newGCMFromBlock(wrongBlockSize{})
	if err == nil {
		t.Fatal("expected invalid block size error")
	}
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

// TestNewCipherCopiesConfigSlices verifies caller mutation cannot alter initialized cipher state.
func TestNewCipherCopiesConfigSlices(t *testing.T) {
	masterKey := append([]byte(nil), testMasterKey...)
	salt := append([]byte(nil), testSalt...)

	cipher, err := NewCipher(Config{
		MasterKey:  masterKey,
		Salt:       salt,
		InfoPrefix: "copy/",
	})
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	for i := range masterKey {
		masterKey[i] = 0
	}
	for i := range salt {
		salt[i] = 0
	}

	ciphertext, err := cipher.EncryptString("secret", "scope")
	if err != nil {
		t.Fatalf("encrypt after config mutation: %v", err)
	}
	plaintext, err := cipher.DecryptString(ciphertext, "scope")
	if err != nil {
		t.Fatalf("decrypt after config mutation: %v", err)
	}
	if plaintext != "secret" {
		t.Fatalf("expected plaintext %q, got %q", "secret", plaintext)
	}
}

// TestBuildScopeIsStableAndUnambiguous verifies length-prefixed scope construction.
func TestBuildScopeIsStableAndUnambiguous(t *testing.T) {
	if buildScope() != "" {
		t.Fatalf("expected empty scope for no parts, got %q", buildScope())
	}

	first := buildScope("ab", "c")
	second := buildScope("a", "bc")

	if first == second {
		t.Fatalf("expected different scopes, got %q", first)
	}
	if first != buildScope("ab", "c") {
		t.Fatalf("expected stable scope, got %q", first)
	}
}

// newTestCipher creates a test cipher with valid keying material.
func newTestCipher(t *testing.T, infoPrefix string) *Cipher {
	t.Helper()

	cipher, err := NewCipher(Config{
		MasterKey:  testMasterKey,
		Salt:       testSalt,
		InfoPrefix: infoPrefix,
	})
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	if cipher.random == nil {
		t.Fatal("cipher random reader must be initialized")
	}
	return cipher
}

// TestMaskCredential covers opaque prefixes, short secrets, and Unicode boundaries.
func TestMaskCredential(t *testing.T) {
	cases := map[string]string{
		"": "", "abcd": "********", "abc": "********",
		"gf-abcdefghxyz": "gf********yz", "sk-abcdefghxyz": "sk********yz",
		"gm_abcdefghxyz": "gm********yz", "abcdefghijklmn": "ab********mn",
		"密钥内容测试结束": "密钥********结束",
	}
	for value, want := range cases {
		t.Run(value, func(t *testing.T) {
			if got := MaskCredential(value); got != want {
				t.Fatalf("mask: got %q, want %q", got, want)
			}
		})
	}
}

// TestIdentityLookupHash verifies domain separation and stable keyed indexes.
func TestIdentityLookupHash(t *testing.T) {
	c, err := NewCipher(Config{MasterKey: testMasterKey, Salt: testSalt, InfoPrefix: "identity/"})
	require.NoError(t, err)
	h, err := c.LookupHash("11010519491231002X", "id-number")
	require.NoError(t, err)
	require.Len(t, h, 64)
	again, err := c.LookupHash("11010519491231002X", "id-number")
	require.NoError(t, err)
	require.Equal(t, h, again)
	other, err := c.LookupHash("11010519491231002X", "other-purpose")
	require.NoError(t, err)
	require.NotEqual(t, h, other)
	ciphertext, err := c.EncryptString("11010519491231002X", "alice")
	require.NoError(t, err)
	_, err = c.DecryptString(ciphertext, "bob")
	require.Error(t, err)
	rotated, err := NewCipher(Config{MasterKey: []byte("abcdef0123456789abcdef0123456789ab"), Salt: testSalt, InfoPrefix: "identity/"})
	require.NoError(t, err)
	rh, err := rotated.LookupHash("11010519491231002X", "id-number")
	require.NoError(t, err)
	require.NotEqual(t, h, rh)
}

func TestNewKeyRingValidation(t *testing.T) {
	keyV1 := []byte("11111111111111111111111111111111")
	keyV2 := []byte("22222222222222222222222222222222")

	cases := []struct {
		name string
		cfg  KeyRingConfig
	}{
		{
			name: "missing active key id",
			cfg:  KeyRingConfig{Keys: map[string][]byte{"v1": keyV1}, Salt: testSalt},
		},
		{
			name: "invalid active key id with colon",
			cfg:  KeyRingConfig{ActiveKeyID: "v2:bad", Keys: map[string][]byte{"v2:bad": keyV2}, Salt: testSalt},
		},
		{
			name: "empty keys map",
			cfg:  KeyRingConfig{ActiveKeyID: "v2", Salt: testSalt},
		},
		{
			name: "active key id absent from keys",
			cfg:  KeyRingConfig{ActiveKeyID: "v2", Keys: map[string][]byte{"v1": keyV1}, Salt: testSalt},
		},
		{
			name: "duplicate trimmed key id",
			cfg: KeyRingConfig{
				ActiveKeyID: "v2",
				Keys:        map[string][]byte{"v2": keyV2, "v1": keyV1, " v1 ": keyV1},
				Salt:        testSalt,
			},
		},
		{
			name: "short key in ring",
			cfg: KeyRingConfig{
				ActiveKeyID: "v2",
				Keys:        map[string][]byte{"v2": keyV2, "v1": []byte("short")},
				Salt:        testSalt,
			},
		},
		{
			name: "short salt",
			cfg: KeyRingConfig{
				ActiveKeyID: "v2",
				Keys:        map[string][]byte{"v2": keyV2},
				Salt:        []byte("short"),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ring, err := NewKeyRing(tc.cfg)
			require.Nil(t, ring)
			require.ErrorIs(t, err, ErrInvalidConfig)
		})
	}
}

func TestKeyRingEncryptDecryptAndRotation(t *testing.T) {
	keyV1 := []byte("11111111111111111111111111111111")
	keyV2 := []byte("22222222222222222222222222222222")
	keyV3 := []byte("33333333333333333333333333333333")

	legacyCipher, err := NewCipher(Config{MasterKey: keyV1, Salt: testSalt, InfoPrefix: "cred/"})
	require.NoError(t, err)
	v1Ciphertext, err := legacyCipher.EncryptString("legacy-secret", "access-token", "42")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(v1Ciphertext, "v1:"))

	ringV2, err := NewKeyRing(KeyRingConfig{
		ActiveKeyID: "v2",
		Keys:        map[string][]byte{"v2": keyV2, "v1": keyV1},
		Salt:        testSalt,
		InfoPrefix:  "cred/",
	})
	require.NoError(t, err)
	require.Equal(t, "v2", ringV2.ActiveKeyID())
	require.Equal(t, "v2:v2:", ringV2.ActiveCiphertextPrefix())
	require.False(t, ringV2.IsActiveCiphertext(v1Ciphertext))

	// Legacy v1 ciphertext decrypts via v1 key and signals NeedsUpgrade.
	plain, meta, err := ringV2.DecryptWithMetadata(v1Ciphertext, "access-token", "42")
	require.NoError(t, err)
	require.Equal(t, "legacy-secret", string(plain))
	require.Equal(t, DecryptMetadata{Version: "v1", KeyID: "v1", IsActiveKey: false, NeedsUpgrade: true}, meta)

	// New encryption writes v2:<activeID>: envelope.
	v2Ciphertext, err := ringV2.EncryptString("v2-secret", "access-token", "42")
	require.NoError(t, err)
	require.True(t, ringV2.IsActiveCiphertext(v2Ciphertext))
	require.NotContains(t, v2Ciphertext, "v2-secret")

	plain, meta, err = ringV2.DecryptWithMetadata(v2Ciphertext, "access-token", "42")
	require.NoError(t, err)
	require.Equal(t, "v2-secret", string(plain))
	require.Equal(t, DecryptMetadata{Version: "v2", KeyID: "v2", IsActiveKey: true, NeedsUpgrade: false}, meta)

	// Multi-generation rotation v1 -> v2 -> v3 decrypts all generations cleanly.
	ringV3, err := NewKeyRing(KeyRingConfig{
		ActiveKeyID: "v3",
		Keys:        map[string][]byte{"v3": keyV3, "v2": keyV2, "v1": keyV1},
		OrderedIDs:  []string{"v3", "v2", "v1"},
		Salt:        testSalt,
		InfoPrefix:  "cred/",
	})
	require.NoError(t, err)

	plain, meta, err = ringV3.DecryptWithMetadata(v1Ciphertext, "access-token", "42")
	require.NoError(t, err)
	require.Equal(t, "legacy-secret", string(plain))
	require.Equal(t, DecryptMetadata{Version: "v1", KeyID: "v1", IsActiveKey: false, NeedsUpgrade: true}, meta)

	plain, meta, err = ringV3.DecryptWithMetadata(v2Ciphertext, "access-token", "42")
	require.NoError(t, err)
	require.Equal(t, "v2-secret", string(plain))
	require.Equal(t, DecryptMetadata{Version: "v2", KeyID: "v2", IsActiveKey: false, NeedsUpgrade: true}, meta)

	v3Ciphertext, err := ringV3.EncryptString("v3-secret", "access-token", "42")
	require.NoError(t, err)
	require.True(t, ringV3.IsActiveCiphertext(v3Ciphertext))
	plainStr, err := ringV3.DecryptString(v3Ciphertext, "access-token", "42")
	require.NoError(t, err)
	require.Equal(t, "v3-secret", plainStr)
}

func TestKeyRingSecurityAndErrors(t *testing.T) {
	keyV1 := []byte("11111111111111111111111111111111")
	keyV2 := []byte("22222222222222222222222222222222")

	ring, err := NewKeyRing(KeyRingConfig{
		ActiveKeyID: "v2",
		Keys:        map[string][]byte{"v2": keyV2, "v1": keyV1},
		Salt:        testSalt,
		InfoPrefix:  "sec/",
	})
	require.NoError(t, err)

	encoded, err := ring.EncryptString("secret-token", "scope-a")
	require.NoError(t, err)
	payload := strings.TrimPrefix(encoded, "v2:v2:")

	t.Run("swapping key id to another valid key fails auth", func(t *testing.T) {
		_, err := ring.DecryptString("v2:v1:"+payload, "scope-a")
		require.ErrorIs(t, err, ErrInvalidCiphertext)
	})

	t.Run("swapping key id to unknown key returns ErrUnknownKeyID", func(t *testing.T) {
		_, err := ring.DecryptString("v2:v99:"+payload, "scope-a")
		require.ErrorIs(t, err, ErrUnknownKeyID)
	})

	t.Run("wrong scope fails auth", func(t *testing.T) {
		_, err := ring.DecryptString(encoded, "scope-b")
		require.ErrorIs(t, err, ErrInvalidCiphertext)
	})

	t.Run("tampered v2 payload byte fails auth", func(t *testing.T) {
		raw, decErr := base64.RawURLEncoding.DecodeString(payload)
		require.NoError(t, decErr)
		raw[len(raw)-1] ^= 0x01
		tampered := "v2:v2:" + base64.RawURLEncoding.EncodeToString(raw)
		_, err := ring.DecryptString(tampered, "scope-a")
		require.ErrorIs(t, err, ErrInvalidCiphertext)
	})

	t.Run("malformed envelopes fail closed", func(t *testing.T) {
		_, err := ring.DecryptString("v2:missingcolon", "scope-a")
		require.ErrorIs(t, err, ErrInvalidCiphertext)

		_, err = ring.DecryptString("v2::"+payload, "scope-a")
		require.ErrorIs(t, err, ErrInvalidCiphertext)

		_, err = ring.DecryptString("v3:v2:"+payload, "scope-a")
		require.ErrorIs(t, err, ErrUnsupportedVersion)

		_, err = ring.DecryptString("v1:not valid base64", "scope-a")
		require.ErrorIs(t, err, ErrInvalidCiphertext)
	})

	t.Run("nil keyring fails closed", func(t *testing.T) {
		var nilRing *KeyRing
		require.Empty(t, nilRing.ActiveKeyID())
		require.Empty(t, nilRing.ActiveCiphertextPrefix())
		require.False(t, nilRing.IsActiveCiphertext(encoded))
		_, ok := nilRing.CipherByID("v2")
		require.False(t, ok)
		_, err := nilRing.EncryptString("x", "s")
		require.ErrorIs(t, err, ErrInvalidConfig)
		_, err = nilRing.DecryptString(encoded, "s")
		require.ErrorIs(t, err, ErrInvalidConfig)
		_, err = nilRing.LookupHash("x", "s")
		require.ErrorIs(t, err, ErrInvalidConfig)
		_, err = nilRing.LookupHashes("x", "s")
		require.ErrorIs(t, err, ErrInvalidConfig)
	})
}

func TestKeyRingLookupHashes(t *testing.T) {
	keyV1 := []byte("11111111111111111111111111111111")
	keyV2 := []byte("22222222222222222222222222222222")

	ring, err := NewKeyRing(KeyRingConfig{
		ActiveKeyID: "v2",
		Keys:        map[string][]byte{"v2": keyV2, "v1": keyV1},
		Salt:        testSalt,
		InfoPrefix:  "lookup/",
	})
	require.NoError(t, err)

	activeHash, err := ring.LookupHash("token-123", "id")
	require.NoError(t, err)
	allHashes, err := ring.LookupHashes("token-123", "id")
	require.NoError(t, err)
	require.Len(t, allHashes, 2)
	require.Equal(t, activeHash, allHashes[0])

	c1, ok := ring.CipherByID("v1")
	require.True(t, ok)
	v1Hash, err := c1.LookupHash("token-123", "id")
	require.NoError(t, err)
	require.Equal(t, v1Hash, allHashes[1])
}

func TestKeyRingConcurrentUseIsRaceFree(t *testing.T) {
	keyV1 := []byte("11111111111111111111111111111111")
	keyV2 := []byte("22222222222222222222222222222222")

	legacy, err := NewCipher(Config{MasterKey: keyV1, Salt: testSalt, InfoPrefix: "conc/"})
	require.NoError(t, err)
	v1CT, err := legacy.EncryptString("legacy", "shared")
	require.NoError(t, err)

	ring, err := NewKeyRing(KeyRingConfig{
		ActiveKeyID: "v2",
		Keys:        map[string][]byte{"v2": keyV2, "v1": keyV1},
		Salt:        testSalt,
		InfoPrefix:  "conc/",
	})
	require.NoError(t, err)

	const goroutines = 16
	var wg sync.WaitGroup
	wg.Add(goroutines)
	errCh := make(chan error, goroutines)
	for g := 0; g < goroutines; g++ {
		go func(id int) {
			defer wg.Done()
			scope := "worker-" + strconv.Itoa(id)
			for i := 0; i < 30; i++ {
				ct, encErr := ring.EncryptString("payload", scope)
				if encErr != nil {
					errCh <- encErr
					return
				}
				pt, decErr := ring.DecryptString(ct, scope)
				if decErr != nil || pt != "payload" {
					errCh <- errors.New("v2 round-trip failed")
					return
				}
				oldPT, oldErr := ring.DecryptString(v1CT, "shared")
				if oldErr != nil || oldPT != "legacy" {
					errCh <- errors.New("v1 concurrent decrypt failed")
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent keyring use failed: %v", e)
	}
}

func TestLogThrottleAtomic(t *testing.T) {
	var throttle LogThrottle
	var allowed atomic.Int32
	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			if throttle.Allow("same-key", time.Minute) {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), allowed.Load())
	require.True(t, throttle.Allow("other-key", time.Minute))
	require.True(t, throttle.Allow("same-key", 0))
}

func TestKeyRingZeroClearsAndDisablesUse(t *testing.T) {
	ring, err := NewKeyRing(KeyRingConfig{
		ActiveKeyID: "v2",
		Keys: map[string][]byte{
			"v2": []byte("22222222222222222222222222222222"),
			"v1": []byte("11111111111111111111111111111111"),
		},
		Salt:       testSalt,
		InfoPrefix: "zero/",
	})
	require.NoError(t, err)

	ct, err := ring.EncryptString("secret", "scope")
	require.NoError(t, err)
	v1PRK := ring.ciphers["v1"].prk
	v2PRK := ring.ciphers["v2"].prk

	ring.Zero()

	for _, b := range v1PRK {
		require.Zero(t, b)
	}
	for _, b := range v2PRK {
		require.Zero(t, b)
	}
	require.Empty(t, ring.ActiveKeyID())
	_, err = ring.EncryptString("secret", "scope")
	require.ErrorIs(t, err, ErrInvalidConfig)
	_, err = ring.DecryptString(ct, "scope")
	require.ErrorIs(t, err, ErrInvalidConfig)

	// Nil receivers are safe no-ops.
	var nilCipher *Cipher
	var nilRing *KeyRing
	nilCipher.Zero()
	nilRing.Zero()
}
