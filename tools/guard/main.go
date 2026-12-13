// Command guard scans the repository (and optionally extra files such as the
// built executable) for forbidden words and retired identifier names.
//
// Neither list is stored in plain text. They live as SHA-256 hashes in two
// embedded files next to this source:
//
//	words.sha256  one "<length>:<hex>" line per forbidden word. The hash is
//	              taken over the lowercase word. The length is stored so the
//	              scanner knows which window sizes to hash. Words match as
//	              case-insensitive substrings anywhere.
//	names.sha256  one "<hex>" line per retired identifier. The hash is taken
//	              over the exact identifier. Names match only as a whole
//	              identifier ([A-Za-z0-9_]+ run), case-sensitive.
//
// The hash files are regenerated from a private plain-text list kept outside
// the repository:
//
//	go run ./tools/guard -gen <private-list>
//
// The private list has two sections, "[words]" and "[names]", one entry per
// line; "#" starts a comment. This program embeds no entry itself.
//
// Output is "file:line: forbidden word" or "file:line: forbidden name". The
// matched text is never printed, so CI logs do not leak it. Line is 0 for
// hits in binary files and in file names. Text files are scanned as ASCII.
// Binary files (a NUL byte in the first 8 KiB) are scanned as raw bytes, and
// again as UTF-16LE at both byte alignments, which is how Windows executables
// store many strings. Identifier runs need no separate minimum-length rule
// for binaries: a word or name is only found inside an alphanumeric run.
//
// Usage:
//
//	go run ./tools/guard [-root dir] [extra files or dirs...]
//	go run ./tools/guard -gen <private-list> [-out dir]
package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

//go:embed words.sha256
var embeddedWords string

//go:embed names.sha256
var embeddedNames string

// Hit is one finding. Kind is "word" or "name".
type Hit struct {
	File string
	Line int
	Kind string
}

func (h Hit) String() string {
	return fmt.Sprintf("%s:%d: forbidden %s", h.File, h.Line, h.Kind)
}

// HashWord returns the list key for a forbidden word: "<length>:<sha256 hex of lowercase word>".
func HashWord(w string) string {
	w = strings.ToLower(w)
	sum := sha256.Sum256([]byte(w))
	return strconv.Itoa(len(w)) + ":" + hex.EncodeToString(sum[:])
}

// HashName returns the list key for a retired identifier: sha256 hex of the exact text.
func HashName(n string) string {
	sum := sha256.Sum256([]byte(n))
	return hex.EncodeToString(sum[:])
}

// ParseList reads hash-file text (one key per line, "#" comments) into a set.
func ParseList(s string) map[string]bool {
	m := map[string]bool{}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		m[l] = true
	}
	return m
}

// LoadLists returns the embedded word and name hash sets.
func LoadLists() (words, names map[string]bool, err error) {
	words, names = ParseList(embeddedWords), ParseList(embeddedNames)
	if len(words) == 0 || len(names) == 0 {
		return nil, nil, fmt.Errorf("embedded hash lists are empty; run -gen")
	}
	return words, names, nil
}

// Generate turns the private plain-text list into the contents of the two hash files.
func Generate(src string) (wordsOut, namesOut string, err error) {
	var ws, ns []string
	section := ""
	for i, l := range strings.Split(src, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		switch l {
		case "[words]":
			section = "words"
		case "[names]":
			section = "names"
		default:
			switch section {
			case "words":
				ws = append(ws, HashWord(l))
			case "names":
				ns = append(ns, HashName(l))
			default:
				return "", "", fmt.Errorf("line %d is outside a [words] or [names] section", i+1)
			}
		}
	}
	sort.Strings(ws)
	sort.Strings(ns)
	return "# <length>:<sha256 of lowercase word>; substring, case-insensitive. See main.go.\n" + strings.Join(ws, "\n") + "\n",
		"# <sha256 of exact identifier>; whole identifier, case-sensitive. See main.go.\n" + strings.Join(ns, "\n") + "\n", nil
}

type matcher struct {
	words map[int]map[[32]byte]struct{}
	lens  []int
	names map[[32]byte]struct{}
}

func newMatcher(words, names map[string]bool) (*matcher, error) {
	m := &matcher{words: map[int]map[[32]byte]struct{}{}, names: map[[32]byte]struct{}{}}
	for k := range words {
		ls, hs, ok := strings.Cut(k, ":")
		n, err := strconv.Atoi(ls)
		if !ok || err != nil || n < 1 {
			return nil, fmt.Errorf("bad word key %q", k)
		}
		var h [32]byte
		if b, err := hex.DecodeString(hs); err != nil || len(b) != 32 {
			return nil, fmt.Errorf("bad word key %q", k)
		} else {
			copy(h[:], b)
		}
		if m.words[n] == nil {
			m.words[n] = map[[32]byte]struct{}{}
			m.lens = append(m.lens, n)
		}
		m.words[n][h] = struct{}{}
	}
	sort.Ints(m.lens)
	for k := range names {
		b, err := hex.DecodeString(k)
		if err != nil || len(b) != 32 {
			return nil, fmt.Errorf("bad name key %q", k)
		}
		var h [32]byte
		copy(h[:], b)
		m.names[h] = struct{}{}
	}
	return m, nil
}

func isIdent(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// run checks one identifier run; returns whether a word and/or a name matched.
func (m *matcher) run(r []byte, low *[]byte) (word, name bool) {
	if _, ok := m.names[sha256.Sum256(r)]; ok {
		name = true
	}
	if len(m.lens) == 0 || len(r) < m.lens[0] {
		return
	}
	b := append((*low)[:0], r...)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	*low = b
	for _, n := range m.lens {
		set := m.words[n]
		for i := 0; i+n <= len(b); i++ {
			if _, ok := set[sha256.Sum256(b[i:i+n])]; ok {
				return true, name
			}
		}
	}
	return
}

// scanData walks data and reports each (line, kind) once. With perLine false
// every hit is reported on line 0 and each kind at most once.
func (m *matcher) scanData(data []byte, perLine bool, emit func(line int, kind string)) {
	var low []byte
	line := 1
	seen := map[[2]int]bool{}
	report := func(l int, kind string, k int) {
		if !perLine {
			l = 0
		}
		if key := [2]int{l, k}; !seen[key] {
			seen[key] = true
			emit(l, kind)
		}
	}
	for i := 0; i < len(data); {
		if data[i] == '\n' {
			line++
			i++
			continue
		}
		if !isIdent(data[i]) {
			i++
			continue
		}
		j := i
		for j < len(data) && isIdent(data[j]) {
			j++
		}
		w, n := m.run(data[i:j], &low)
		if w {
			report(line, "word", 0)
		}
		if n {
			report(line, "name", 1)
		}
		i = j
	}
}

func (m *matcher) scanFile(path, nameText string, emit func(Hit)) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// file name itself
	m.scanData([]byte(filepath.ToSlash(nameText)), false, func(l int, k string) { emit(Hit{path, 0, k}) })
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	if bytes.IndexByte(head, 0) < 0 {
		m.scanData(data, true, func(l int, k string) { emit(Hit{path, l, k}) })
		return nil
	}
	seen := map[string]bool{}
	once := func(l int, k string) {
		if !seen[k] {
			seen[k] = true
			emit(Hit{path, 0, k})
		}
	}
	m.scanData(data, false, once)
	for align := 0; align < 2; align++ {
		buf := make([]byte, 0, len(data)/2+1)
		for i := align; i+1 < len(data); i += 2 {
			if data[i+1] == 0 && data[i] > 0 && data[i] < 128 {
				buf = append(buf, data[i])
			} else {
				buf = append(buf, 0)
			}
		}
		m.scanData(buf, false, once)
	}
	return nil
}

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	// Git-ignored scratch area of the development workflow (plans, reports);
	// never part of a checkout, so CI does not see it either.
	".superpowers": true,
}

func skipRel(rel string) bool {
	return rel == "frontend/dist" || rel == "build/bin"
}

// Scan walks root (skipping .git folders and files, node_modules,
// frontend/dist, build/bin) and
// also scans every extra file or directory without exclusions. words holds
// HashWord keys, names holds HashName keys.
func Scan(root string, words, names map[string]bool, extra ...string) ([]Hit, error) {
	m, err := newMatcher(words, names)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	emit := func(h Hit) { hits = append(hits, h) }
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (skipDirs[d.Name()] || skipRel(rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		// In a worktree or submodule .git is a file pointing at the real git
		// folder (a local path): it is never part of the repository.
		if d.Name() == ".git" {
			return nil
		}
		return m.scanFile(p, rel, emit)
	})
	if err != nil {
		return hits, err
	}
	for _, x := range extra {
		err := filepath.WalkDir(x, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			return m.scanFile(p, relExtra(x, p), emit)
		})
		if err != nil {
			return hits, err
		}
	}
	return hits, nil
}

func main() {
	root := flag.String("root", ".", "directory to scan")
	gen := flag.String("gen", "", "generate the hash files from this private plain-text list, then exit")
	out := flag.String("out", filepath.Join("tools", "guard"), "output directory for -gen")
	flag.Parse()

	if *gen != "" {
		src, err := os.ReadFile(*gen)
		if err != nil {
			fmt.Fprintln(os.Stderr, "guard:", err)
			os.Exit(2)
		}
		w, n, err := Generate(string(src))
		if err != nil {
			fmt.Fprintln(os.Stderr, "guard:", err)
			os.Exit(2)
		}
		if err := os.WriteFile(filepath.Join(*out, "words.sha256"), []byte(w), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "guard:", err)
			os.Exit(2)
		}
		if err := os.WriteFile(filepath.Join(*out, "names.sha256"), []byte(n), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "guard:", err)
			os.Exit(2)
		}
		fmt.Printf("guard: wrote %d word hashes and %d name hashes to %s\n", len(ParseList(w)), len(ParseList(n)), *out)
		return
	}

	words, names, err := LoadLists()
	if err != nil {
		fmt.Fprintln(os.Stderr, "guard:", err)
		os.Exit(2)
	}
	hits, err := Scan(*root, words, names, flag.Args()...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "guard:", err)
		os.Exit(2)
	}
	for _, h := range hits {
		fmt.Println(h)
	}
	if len(hits) > 0 {
		fmt.Fprintf(os.Stderr, "guard: %d hit(s)\n", len(hits))
		os.Exit(1)
	}
	fmt.Println("guard: clean")
}

// relExtra is the part of p worth scanning as a file name: p relative to the
// extra path x (just the base name when x is a file itself).
func relExtra(x, p string) string {
	if r, err := filepath.Rel(x, p); err == nil && r != "." {
		return r
	}
	return filepath.Base(p)
}
