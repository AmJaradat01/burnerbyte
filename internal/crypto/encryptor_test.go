package crypto

import (
	"strings"
	"testing"
)

func TestSealedShape(t *testing.T) {
	enc, err := NewEncryptor(strings.Repeat("ab", 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, 32, 54, 64, 100} {
		out, err := enc.Encrypt(strings.Repeat("x", n))
		if err != nil {
			t.Fatal(err)
		}
		if len(out) != SealedHexLen(n) || !LooksSealed(out, n) {
			t.Fatalf("plaintext of %d bytes: sealed to %d chars, SealedHexLen = %d, LooksSealed = %v",
				n, len(out), SealedHexLen(n), LooksSealed(out, n))
		}
	}
	if SealedHexLen(64) != 184 {
		t.Fatalf("SealedHexLen(64) = %d, want 184", SealedHexLen(64))
	}
	sealed := strings.Repeat("0a", 92)
	for _, s := range []string{
		strings.Repeat("0a", 32), // a 64-char hex secret
		sealed[:183],             // one short
		sealed + "0",             // one long
		strings.ToUpper(sealed),  // uppercase hex is never produced
		"g" + sealed[1:],         // not hex
		"whsec_" + sealed[6:],    // prefixed
	} {
		if LooksSealed(s, 64) {
			t.Fatalf("%q (len %d) taken for a sealed 64-byte value", s, len(s))
		}
	}
	if !LooksSealed(sealed, 64) {
		t.Fatal("a 184-char lowercase hex value is not taken for a sealed 64-byte value")
	}
}
