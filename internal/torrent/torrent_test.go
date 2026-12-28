package torrent

import (
	"crypto/sha1"
	"encoding/hex"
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
	info := "d5:filesld6:lengthi5e4:pathl1:aeed6:lengthi7e4:pathl1:beee4:name4:Demo12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaa7:privatei1ee"
	data := []byte("d8:announce3:foo4:info" + info + "e")
	sum := sha1.Sum([]byte(info))
	m, err := ParseFile(data)
	if err != nil || m.Hash != hex.EncodeToString(sum[:]) || m.Name != "Demo" || m.Size != 12 || !m.Private {
		t.Fatalf("got %+v, %v", m, err)
	}
}

func FuzzParseFile(f *testing.F) {
	f.Add([]byte("d4:infod4:name1:a6:pieces0:ee"))
	f.Add([]byte("d4:infod4:name99999999999:aee"))
	f.Add([]byte("lllllllllllll"))
	f.Fuzz(func(t *testing.T, b []byte) { ParseFile(b) })
}
