package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickImportFile(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Content comes back as is; the picker offers .txt and .csv only.
	h.ui.pickPath = write("list.txt", []byte("line one\r\nline two\n"))
	got, err := h.app.PickImportFile()
	if err != nil || got != "line one\r\nline two\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	if h.ui.pickArgs[2] != "*.txt;*.csv" {
		t.Errorf("filter = %q", h.ui.pickArgs[2])
	}

	// Cancel: no text, no error.
	h.ui.pickPath = ""
	if got, err := h.app.PickImportFile(); got != "" || err != nil {
		t.Errorf("cancel = %q, %v", got, err)
	}

	// Exactly 5 MB is read; one byte more is refused.
	h.ui.pickPath = write("max.txt", []byte(strings.Repeat("a", maxImportFile)))
	if got, err := h.app.PickImportFile(); err != nil || len(got) != maxImportFile {
		t.Errorf("5 MB file: len %d, %v", len(got), err)
	}
	h.ui.pickPath = write("big.txt", []byte(strings.Repeat("a", maxImportFile+1)))
	if got, err := h.app.PickImportFile(); !errors.Is(err, errImportTooBig) || got != "" {
		t.Errorf("big file = %d bytes, %v", len(got), err)
	}

	// UTF-16 LE / BE with a byte order mark are converted; UTF-8 BOM dropped.
	h.ui.pickPath = write("u16le.txt", []byte{0xFF, 0xFE, 'E', 0, 'A', 0, 'A', 0, '\n', 0})
	if got, err := h.app.PickImportFile(); err != nil || got != "EAA\n" {
		t.Errorf("utf-16 le = %q, %v", got, err)
	}
	h.ui.pickPath = write("u16be.txt", []byte{0xFE, 0xFF, 0, 'x', 0, '|', 0, 'y'})
	if got, err := h.app.PickImportFile(); err != nil || got != "x|y" {
		t.Errorf("utf-16 be = %q, %v", got, err)
	}
	h.ui.pickPath = write("bom.txt", []byte{0xEF, 0xBB, 0xBF, 'o', 'k'})
	if got, err := h.app.PickImportFile(); err != nil || got != "ok" {
		t.Errorf("utf-8 bom = %q, %v", got, err)
	}

	// Binary files are refused.
	h.ui.pickPath = write("img.csv", []byte{0x89, 'P', 'N', 'G', 0, 0, 1})
	if _, err := h.app.PickImportFile(); !errors.Is(err, errImportNotText) {
		t.Errorf("binary err = %v", err)
	}

	// A missing file and a picker failure give plain messages.
	h.ui.pickPath = filepath.Join(dir, "gone.txt")
	if _, err := h.app.PickImportFile(); !errors.Is(err, errImportOpen) {
		t.Errorf("missing err = %v", err)
	}
	h.ui.pickPath, h.ui.pickErr = "", errors.New("dialog broke")
	if _, err := h.app.PickImportFile(); !errors.Is(err, errImportNoPicker) {
		t.Errorf("picker err = %v", err)
	}
}
