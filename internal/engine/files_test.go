package engine

import (
	"strings"
	"testing"

	"github.com/ItsMariusBC/Conveyarr/internal/debridlink"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"..": "_", ".": "_", "": "_", "a/b": "a_b", `c:\x`: "c__x", "Film. ": "Film", "Amélie (2001)": "Amélie (2001)", "a\x00b": "a_b",
	} {
		if got := CleanName(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	long := CleanName(strings.Repeat("é", 200) + ".mkv")
	if len(long) > 230 || !strings.HasSuffix(long, "é.mkv") {
		t.Errorf("long name badly cut: %d bytes, %q", len(long), long[len(long)-10:])
	}
}

func TestPlanFiles(t *testing.T) {
	const big = 1 << 30
	plan := func(fs ...debridlink.File) map[string]bool {
		out := map[string]bool{}
		for _, f := range planFiles(fs, []string{"exe", "txt"}, true) {
			out[f.Path] = !f.Skip
		}
		return out
	}
	check := func(name string, got, want map[string]bool) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
			return
		}
		for k, v := range want {
			if g, ok := got[k]; !ok || g != v {
				t.Errorf("%s: got %v, want %v", name, got, want)
			}
		}
	}
	check("shared root, junk and samples",
		plan(debridlink.File{Path: "Rel/film.mkv", Size: big}, debridlink.File{Path: "Rel/Sample/film-sample.mkv", Size: 1 << 20},
			debridlink.File{Path: "Rel/Subs/fr.srt", Size: 9}, debridlink.File{Path: "Rel/READ.TXT", Size: 9}, debridlink.File{Path: "Rel/setup.exe", Size: 9}),
		map[string]bool{"film.mkv": true, "Sample/film-sample.mkv": false, "Subs/fr.srt": true, "READ.TXT": false, "setup.exe": false})
	check("a lone sample is kept", plan(debridlink.File{Path: "sample.mkv", Size: 1 << 20}), map[string]bool{"sample.mkv": true})
	check("no shared root", plan(debridlink.File{Path: "a/x.mkv", Size: big}, debridlink.File{Path: "b/x.mkv", Size: big}),
		map[string]bool{"a/x.mkv": true, "b/x.mkv": true})
	check("traversal", plan(debridlink.File{Path: "../../etc/cron.d/x.mkv", Size: big}), map[string]bool{"_/etc/cron.d/x.mkv": true})
	check("same name twice", plan(debridlink.File{Path: "A.mkv", Size: big}, debridlink.File{Path: "a.mkv", Size: big}),
		map[string]bool{"A.mkv": true, "a_.mkv": true})
}
