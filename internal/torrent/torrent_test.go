package torrent

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

const hash = "08ada5a7a6183aae1e09d831df6748d566095a10"

func TestParseMagnet(t *testing.T) {
	v2 := "1220caf1e1c30e81cb361b9ee167c4aa64228a7fa4fa9f6105232b28ad099f3a302e"
	for name, c := range map[string]struct{ in, hash, name string }{
		"hex":        {"magnet:?xt=urn:btih:08ADA5A7A6183AAE1E09D831DF6748D566095A10&dn=Sintel+2010", hash, "Sintel 2010"},
		"base32":     {"magnet:?xt=urn:btih:BCW2LJ5GDA5K4HQJ3AY56Z2I2VTASWQQ", hash, ""},
		"hybrid":     {"magnet:?xt=urn:btmh:" + v2 + "&xt=urn:btih:" + hash, hash, ""},
		"v2 only":    {"magnet:?xt=urn:btmh:" + v2, v2[4:], ""},
		"numbered":   {"magnet:?xt.1=urn:btih:" + hash, hash, ""},
		"upper case": {"MAGNET:?xt=URN:BTIH:" + hash, hash, ""},
		"html":       {"magnet:?xt=urn:btih:" + hash + "&amp;dn=Sintel", hash, ""},
		"semicolon":  {"magnet:?xt=urn:btih:" + hash + "&dn=Sintel;2010", hash, ""},
		"percent":    {"magnet:?xt=urn:btih:" + hash + "&dn=100% Loup", hash, ""},
	} {
		m, err := ParseMagnet(c.in)
		if err != nil || m.Hash != c.hash || m.Name != c.name {
			t.Errorf("%s: got %+v, %v", name, m, err)
		}
	}
	for _, bad := range []string{"", "http://x", "magnet:?dn=x", "magnet:?xt=urn:btih:zz"} {
		if _, err := ParseMagnet(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseFile(t *testing.T) {
	info := "d5:filesld6:lengthi5e4:pathl1:aeed4:pathl1:be6:lengthi7eee4:name4:Demo12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1ee"
	data := []byte("d8:announce3:foo4:info" + info + "e")
	sum := sha1.Sum([]byte(info))
	m, err := ParseFile(data)
	if err != nil || m.Hash != hex.EncodeToString(sum[:]) || m.Name != "Demo" || m.Size != 12 || !m.Private {
		t.Fatalf("got %+v, %v", m, err)
	}
}

func TestAmbiguousMagnet(t *testing.T) {
	if _, err := NormalizeHash(strings.Repeat("A", 26) + "======"); err == nil {
		t.Error("accepted a short base32 digest")
	}
	v2 := strings.Repeat("c", 64)
	for _, xt := range []string{
		"urn:btih:" + hash + "&xt.1=urn:btih:" + strings.Repeat("a", 40),
		"urn:btmh:1220" + v2 + "&xt=urn:btmh:1220" + strings.Repeat("a", 64),
		"urn:btih:" + v2,
		"urn:btih:" + hash + "&xt=urn:btmh:1220" + hash,
	} {
		if _, err := ParseMagnet("magnet:?xt=" + xt); err == nil {
			t.Errorf("accepted %s", xt)
		}
	}
	m, err := ParseMagnet("magnet:?xt=urn:btih:" + hash + "&xt.1=urn:btih:BCW2LJ5GDA5K4HQJ3AY56Z2I2VTASWQQ")
	if err != nil || m.Hash != hash {
		t.Errorf("equivalent hashes: %+v, %v", m, err)
	}
}

const pieces = "12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa"
const tree = "9:file treed3:dird1:ad0:d6:lengthi3e11:pieces root32:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaee1:bd0:d6:lengthi0eeeee"

func TestInvalidFile(t *testing.T) {
	for _, fields := range []string{
		"", "6:lengthi-5e4:name1:x" + pieces, "6:lengthi03e4:name1:x" + pieces,
		"6:lengthi3e4:name1:x4:name1:y" + pieces,
		"6:lengthi3e4:name1:x12:piece lengthi1e6:piecesi1e",
		"6:lengthi3e4:name1:x12:piece lengthi1e6:pieces1:a",
		"6:lengthi16385e4:name1:x" + pieces, "5:filesle6:lengthi3e4:name1:x" + pieces,
		"5:filesld6:lengthi9223372036854775807e4:pathl1:aeed6:lengthi2e4:pathl1:beee4:name1:x" + pieces,
		"5:filesld6:lengthi3eee4:name1:x" + pieces,
		"12:meta versioni2e4:name1:x12:piece lengthi16384e",
		tree + "12:meta versioni3e4:name1:x12:piece lengthi16384e",
		tree + "12:meta versioni2e4:name1:x12:piece lengthi12345e",
	} {
		if _, err := ParseFile([]byte("d4:infod" + fields + "ee")); err == nil {
			t.Errorf("accepted %q", fields)
		}
	}
	if _, err := ParseFile([]byte("d4:infod6:lengthi3e4:name1:x" + pieces + "e4:infod6:lengthi3e4:name1:y" + pieces + "ee")); err == nil {
		t.Error("accepted two descriptions")
	}
}

// Real torrents are not always tidy, and other clients accept these.
func TestUntidyFile(t *testing.T) {
	info := "d6:lengthi3e4:name1:x" + pieces + "e"
	sum := sha1.Sum([]byte(info))
	for _, file := range []string{
		"d4:info" + info + "8:announce3:fooe", "d4:info" + info + "e\n", "d5:extrad1:bi1e1:ai2ee4:info" + info + "e",
	} {
		if m, err := ParseFile([]byte(file)); err != nil || m.Hash != hex.EncodeToString(sum[:]) {
			t.Errorf("%q: %+v, %v", file, m, err)
		}
	}
	for _, fields := range []string{
		"5:filesld6:lengthi3e4:pathl0:1:aeee4:name1:x" + pieces, "6:lengthi3e4:name0:" + pieces, "4:name1:x6:lengthi3e" + pieces,
	} {
		if m, err := ParseFile([]byte("d4:infod" + fields + "ee")); err != nil || m.Size != 3 {
			t.Errorf("%q: %+v, %v", fields, m, err)
		}
	}
}

func TestV2File(t *testing.T) {
	info := "d" + tree + "12:meta versioni2e4:name1:x12:piece lengthi16384ee"
	m, err := ParseFile([]byte("d4:info" + info + "e"))
	sum := sha256.Sum256([]byte(info))
	if err != nil || m.Size != 3 || m.Hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("v2: %+v, %v", m, err)
	}

	files := "5:filesld6:lengthi3e4:pathl3:dir1:aeed4:attr1:p6:lengthi16381e4:pathl4:.pad5:16381eed6:lengthi0e4:pathl3:dir1:beee"
	info = "d" + tree + files + "12:meta versioni2e4:name1:x" + pieces + "e"
	m, err = ParseFile([]byte("d4:info" + info + "e"))
	v1 := sha1.Sum([]byte(info))
	sum = sha256.Sum256([]byte(info))
	if err != nil || m.Size != 3 || m.Hash != hex.EncodeToString(v1[:]) || m.HashV2 != hex.EncodeToString(sum[:]) {
		t.Fatalf("hybrid: %+v, %v", m, err)
	}
}

func FuzzParseFile(f *testing.F) {
	f.Add([]byte("d4:infod6:lengthi3e4:name1:a" + pieces + "ee"))
	f.Add([]byte("d4:infod4:name99999999999:aee"))
	f.Add([]byte("lllllllllllll"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if m, err := ParseFile(b); err == nil && (m.Size < 0 || len(m.Hash) != 40 && len(m.Hash) != 64) {
			t.Fatalf("invalid metadata: %+v", m)
		}
	})
}
