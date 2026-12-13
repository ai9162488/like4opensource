package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// maxImportFile is the largest account list PickImportFile reads.
const maxImportFile = 5 << 20

var (
	errImportTooBig   = errors.New("The file is larger than 5 MB. Split it into smaller files.")
	errImportNotText  = errors.New("This file is not a text file. Use a .txt or .csv file.")
	errImportOpen     = errors.New("Could not open the file.")
	errImportNoPicker = errors.New("Could not open the file picker.")
)

// PickImportFile shows the system file picker for a .txt / .csv account list
// and returns the file's text ("" when the user cancels). Files over 5 MB
// and binary files are refused; UTF-16 files (Excel's "Unicode text") are
// converted.
func (a *App) PickImportFile() (string, error) {
	u := a.currentUI()
	if u == nil {
		return "", errImportNoPicker
	}
	path, err := u.OpenFile("Import accounts", "Account lists (*.txt, *.csv)", "*.txt;*.csv")
	if err != nil {
		return "", errImportNoPicker
	}
	if path == "" {
		return "", nil
	}
	return readImportFile(path)
}

// readImportFile reads at most maxImportFile bytes of text from path.
func readImportFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errImportOpen
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxImportFile+1))
	if err != nil {
		return "", errImportOpen
	}
	if len(b) > maxImportFile {
		return "", errImportTooBig
	}
	return decodeImportText(b)
}

// decodeImportText turns file bytes into text: UTF-16 with a byte order
// mark is converted, a UTF-8 mark is dropped, and NUL bytes mean binary.
func decodeImportText(b []byte) (string, error) {
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return utf16Text(b[2:], false), nil
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		return utf16Text(b[2:], true), nil
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	if bytes.IndexByte(b, 0) >= 0 {
		return "", errImportNotText
	}
	if !utf8.Valid(b) {
		// Old ANSI exports: keep what can be read; secrets are ASCII.
		return strings.ToValidUTF8(string(b), "�"), nil
	}
	return string(b), nil
}

func utf16Text(b []byte, bigEndian bool) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if bigEndian {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		} else {
			u = append(u, uint16(b[i+1])<<8|uint16(b[i]))
		}
	}
	return string(utf16.Decode(u))
}
