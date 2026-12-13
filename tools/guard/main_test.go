package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Fixtures are assembled from fragments at runtime so that this file never
// contains a forbidden word or an old identifier literally.
func fx(parts ...string) string { return strings.Join(parts, "") }

func testLists() (words, names map[string]bool) {
	words = map[string]bool{
		HashWord(fx("trusted", "tool")): true,
		HashWord(fx("td", "tt")):        true,
	}
	names = map[string]bool{
		HashName(fx("Follow", "ByToken")): true,
		HashName(fx("f", "bRequest")):     true,
	}
	return
}

func write(t *testing.T, dir, rel string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func scan(t *testing.T, dir string, extra ...string) []Hit {
	t.Helper()
	w, n := testLists()
	hits, err := Scan(dir, w, n, extra...)
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func TestGuardFlagsHashedTokens(t *testing.T) {
	dir := t.TempDir()
	src := "const x = \"" + fx("Follow", "ByToken") + "\"\nsee " + fx("Trusted", "Tool") + " docs\nok_text\n"
	write(t, dir, "a.go", []byte(src))
	hits := scan(t, dir)
	if len(hits) != 2 {
		t.Fatalf("want 2 hits, got %v", hits)
	}
	if hits[0].Line != 1 || hits[0].Kind != "name" || hits[1].Line != 2 || hits[1].Kind != "word" {
		t.Fatalf("wrong hits: %+v", hits)
	}
	clean := t.TempDir()
	write(t, clean, "b.go", []byte("var subscribeTarget = 1\n"))
	if h := scan(t, clean); len(h) != 0 {
		t.Fatalf("want 0 hits, got %v", h)
	}
}

func TestWordsMatchAsCaseInsensitiveSubstring(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", []byte("x := \"pre"+fx("TD", "tt")+"2suffix\"\nnothing here\n"))
	hits := scan(t, dir)
	if len(hits) != 1 || hits[0].Kind != "word" || hits[0].Line != 1 {
		t.Fatalf("want one word hit on line 1, got %v", hits)
	}
}

func TestNamesMatchWholeIdentifierCaseSensitive(t *testing.T) {
	n := fx("Follow", "ByToken")
	cases := map[string]bool{
		"x." + n + "(1)":       true,
		n + "_ext := 1":        false, // longer identifier
		"My" + n + "X := 1":    false, // embedded in a longer identifier
		strings.ToLower(n):     false, // case-sensitive
		"// " + n + " is old":  true,
		"v2" + n:               false,
		n + "2":                false,
		"subscribe" + "Target": false,
	}
	for line, want := range cases {
		dir := t.TempDir()
		write(t, dir, "a.go", []byte(line+"\n"))
		got := len(scan(t, dir)) > 0
		if got != want {
			t.Errorf("line %q: hit=%v want %v", line, got, want)
		}
	}
}

func TestBinaryFilesAsciiAndUTF16(t *testing.T) {
	word := fx("trusted", "tool")
	ascii := append([]byte{0, 1, 2, 'M', 'Z', 0, 0}, []byte("xx "+word+" yy")...)
	var u16 []byte
	u16 = append(u16, 0, 0, 0xff)
	for _, c := range []byte("pad " + fx("Follow", "ByToken")) {
		u16 = append(u16, c, 0)
	}
	u16 = append(u16, 0, 0)
	dir := t.TempDir()
	write(t, dir, "a.bin", ascii)
	write(t, dir, "b.bin", u16)
	write(t, dir, "c.bin", []byte{0, 1, 2, 3, 'o', 'k', 0, 0})
	hits := scan(t, dir)
	if len(hits) != 2 {
		t.Fatalf("want 2 hits, got %v", hits)
	}
	if hits[0].Kind != "word" || hits[1].Kind != "name" {
		t.Fatalf("unexpected kinds: %+v", hits)
	}
	// odd alignment of the UTF-16 stream
	odd := append([]byte{0x7f}, u16...)
	dir2 := t.TempDir()
	write(t, dir2, "d.bin", odd)
	if h := scan(t, dir2); len(h) != 1 || h[0].Kind != "name" {
		t.Fatalf("odd-aligned utf16: %v", h)
	}
}

func TestExclusionsAndExtra(t *testing.T) {
	dir := t.TempDir()
	bad := []byte(fx("trusted", "tool") + "\n")
	write(t, dir, ".git/config", bad)
	write(t, dir, "node_modules/x/index.js", bad)
	write(t, dir, "frontend/node_modules/x.js", bad)
	write(t, dir, "frontend/dist/app.js", bad)
	write(t, dir, "build/bin/app.txt", bad)
	if h := scan(t, dir); len(h) != 0 {
		t.Fatalf("excluded paths must not be scanned: %v", h)
	}
	// near-misses are NOT excluded
	write(t, dir, "build/other/app.txt", bad)
	write(t, dir, "frontend/src/app.js", bad)
	if h := scan(t, dir); len(h) != 2 {
		t.Fatalf("want 2 hits outside exclusions, got %v", h)
	}
	// extra path inside an excluded dir is still scanned (CI passes the exe)
	dir2 := t.TempDir()
	exe := write(t, dir2, "build/bin/tool.exe", append([]byte{0, 0}, bad...))
	h := scan(t, dir2, exe)
	if len(h) != 1 || h[0].File != exe {
		t.Fatalf("extra file must be scanned: %v", h)
	}
}

func TestGitFileOfWorktreeSkipped(t *testing.T) {
	dir := t.TempDir()
	bad := []byte("gitdir: D:/x/" + fx("trusted", "tool") + "/.git/worktrees/a\n")
	write(t, dir, ".git", bad)
	write(t, dir, "sub/module/.git", bad)
	if h := scan(t, dir); len(h) != 0 {
		t.Fatalf(".git files must not be scanned: %v", h)
	}
	// A file merely ending in .git is still scanned.
	write(t, dir, "notes.git", bad)
	if h := scan(t, dir); len(h) != 1 {
		t.Fatalf("want 1 hit in notes.git, got %v", h)
	}
}

func TestFileNamesAreScanned(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "sub/"+fx("Follow", "ByToken")+".go", []byte("package x\n"))
	h := scan(t, dir)
	if len(h) != 1 || h[0].Kind != "name" || h[0].Line != 0 {
		t.Fatalf("file name hit expected: %v", h)
	}
}

func TestHitStringNeverContainsToken(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.txt", []byte("a "+fx("trusted", "tool")+"\n"))
	h := scan(t, dir)
	if len(h) != 1 {
		t.Fatal(h)
	}
	s := h[0].String()
	if strings.Contains(strings.ToLower(s), fx("trusted", "tool")) || !strings.Contains(s, ":1:") || !strings.Contains(s, "word") {
		t.Fatalf("bad output %q", s)
	}
}

func TestEmbeddedListsLoadAndDetect(t *testing.T) {
	w, n, err := LoadLists()
	if err != nil {
		t.Fatal(err)
	}
	if len(w) != 7 || len(n) != 33 {
		t.Fatalf("unexpected list sizes: words=%d names=%d", len(w), len(n))
	}
	frags := [][]string{
		{"td", "tt"}, {"trao", "doi", "tuong", "tac"}, {"we", "like"}, {"trusted", "tool"},
		{"max", "care"}, {"min", "software"}, {"go", "like"},
	}
	for _, f := range frags {
		dir := t.TempDir()
		write(t, dir, "a.txt", []byte("zz"+strings.ToUpper(fx(f...))+"zz\n"))
		hits, err := Scan(dir, w, n)
		if err != nil || len(hits) != 1 || hits[0].Kind != "word" {
			t.Errorf("embedded word %v not detected: %v %v", f, hits, err)
		}
	}
	names := [][]string{
		{"Follow", "ByToken"}, {"Share", "Wall"}, {"Get", "fb_dtsg"}, {"Do", "Job"},
		{"f", "bRequest"}, {"j", "object"}, {"Get", "Jobsv2"}, {"Fb", "TokenFb4a"},
	}
	for _, f := range names {
		dir := t.TempDir()
		write(t, dir, "a.go", []byte("x := "+fx(f...)+"()\n"))
		hits, err := Scan(dir, w, n)
		if err != nil || len(hits) != 1 || hits[0].Kind != "name" {
			t.Errorf("embedded name %v not detected: %v %v", f, hits, err)
		}
	}
}

func TestGenerateMatchesHashFunctions(t *testing.T) {
	src := "# comment\n[words]\n" + fx("Trusted", "Tool") + "\n\n[names]\n" + fx("Follow", "ByToken") + "\n"
	wOut, nOut, err := Generate(src)
	if err != nil {
		t.Fatal(err)
	}
	w, n := ParseList(wOut), ParseList(nOut)
	if len(w) != 1 || !w[HashWord(fx("trusted", "tool"))] {
		t.Fatalf("words: %v", w)
	}
	if len(n) != 1 || !n[HashName(fx("Follow", "ByToken"))] {
		t.Fatalf("names: %v", n)
	}
	if strings.Contains(strings.ToLower(wOut+nOut), fx("trusted", "tool")) {
		t.Fatal("generated output leaks the plain word")
	}
	if _, _, err := Generate("stray line before any section\n"); err == nil {
		t.Fatal("expected error for line outside a section")
	}
}

func TestAbsolutePathPrefixIsNotScanned(t *testing.T) {
	// The checkout directory itself may legitimately be named after a
	// forbidden word; only paths inside the scanned root count.
	dir := filepath.Join(t.TempDir(), fx("trusted", "tool")+"-checkout")
	write(t, dir, "ok.txt", []byte("fine\n"))
	if h := scan(t, dir); len(h) != 0 {
		t.Fatalf("root path must not be scanned: %v", h)
	}
	exe := write(t, filepath.Join(t.TempDir(), fx("trusted", "tool")), "tool.exe", []byte{0, 'o', 'k'})
	if h := scan(t, dir, exe); len(h) != 0 {
		t.Fatalf("extra file's parent dirs must not be scanned: %v", h)
	}
}
