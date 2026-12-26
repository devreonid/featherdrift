package save

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

var testXXTEAKey = [4]uint32{0x01020304, 0x05060708, 0x090a0b0c, 0x0d0e0f10}

func TestParseSaveBlockXXTEAKey(t *testing.T) {
	if _, ok, err := ParseSaveBlockXXTEAKey(""); err != nil || ok {
		t.Fatalf("expected empty key to return ok=false, err=nil; got ok=%v err=%v", ok, err)
	}
	if _, _, err := ParseSaveBlockXXTEAKey("deadbeef"); err == nil {
		t.Fatalf("expected short key to return error")
	}
	k, ok, err := ParseSaveBlockXXTEAKey("04030201080706050c0b0a09100f0e0d")
	if err != nil || !ok || k != testXXTEAKey {
		t.Fatalf("unexpected parsed key: got %v ok=%v err=%v", k, ok, err)
	}
}

func TestJenkinsLookup2AndXXTEARoundTrip(t *testing.T) {
	if got := jenkinsLookup2([]byte("hello world"), saveHashInitVal); got != jenkinsLookup2([]byte("hello world"), saveHashInitVal) {
		t.Fatalf("jenkinsLookup2 not deterministic")
	}
	if got1, got2 := jenkinsLookup2([]byte("a"), saveHashInitVal), jenkinsLookup2([]byte("b"), saveHashInitVal); got1 == got2 {
		t.Fatalf("jenkinsLookup2 collision on trivial inputs")
	}

	plain := []byte("0123456789abcdef")
	enc := xxteaEncrypt(plain, testXXTEAKey)
	if bytes.Equal(enc, plain) {
		t.Fatalf("expected encrypted bytes to differ from plaintext")
	}
	dec := xxteaDecrypt(enc, testXXTEAKey)
	if !bytes.Equal(dec, plain) {
		t.Fatalf("xxtea round-trip mismatch: got %q want %q", dec, plain)
	}
}

func TestEncodeDecodeFriendSaveBlock(t *testing.T) {
	now := int64(1798191058)
	scores := [5]int{28100, 26200, 24300, 25400, 23500}
	encoded, err := EncodeFriendSaveBlock(testXXTEAKey, "dummy-team-1-leader", now, scores)
	if err != nil {
		t.Fatalf("EncodeFriendSaveBlock failed: %v", err)
	}

	xmlBytes, err := DecodeFriendSaveBlock(testXXTEAKey, encoded)
	if err != nil {
		t.Fatalf("DecodeFriendSaveBlock failed: %v", err)
	}
	if len(xmlBytes) == 0 || xmlBytes[len(xmlBytes)-1] != 0 {
		t.Fatalf("expected trailing NUL byte for CXGSXmlReader, got %v", xmlBytes)
	}

	xmlStr := string(xmlBytes)
	for _, want := range []string{
		`<Save iVersion="16"`,
		`CNebulaPublicKey="dummy-team-1-leader"`,
		`uLastWeeklyEventActivation="1798191058"`,
		`iLastWeeklyTotalScore="127500"`,
		`iCurrentWeeklyEventHighScores0="28100"`,
		`iCurrentWeeklyEventHighScores4="23500"`,
	} {
		if !strings.Contains(xmlStr, want) {
			t.Fatalf("decoded XML missing %q: %s", want, xmlStr)
		}
	}
}

func TestBuildRivalWeeklySave(t *testing.T) {
	now := time.Unix(1798191058, 0).UTC()
	for id := range builtInRivals {
		val, ok := BuildRivalWeeklySave(testXXTEAKey, id, now)
		if !ok || val == "" {
			t.Fatalf("expected BuildRivalWeeklySave(%q) to succeed", id)
		}
		if _, err := DecodeFriendSaveBlock(testXXTEAKey, val); err != nil {
			t.Fatalf("BuildRivalWeeklySave(%q) produced invalid SaveBlock: %v", id, err)
		}
	}

	if _, ok := BuildRivalWeeklySave(testXXTEAKey, "unknown-rival-id", now); ok {
		t.Fatalf("expected unknown rival id to return false")
	}
}
