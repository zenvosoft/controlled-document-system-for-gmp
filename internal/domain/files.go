package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/store"
)

// Upload is a file sent by a browser.
type Upload struct {
	Name string
	Data []byte
}

// contentType recognises the few kinds of file that are accepted by their
// content, because the name and type sent by a browser prove nothing. The
// second result tells whether a browser may show the file itself.
func contentType(data []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf", true
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg", true
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return "application/octet-stream", false // Word, Excel and other office files
	case utf8.Valid(data) && !bytes.ContainsRune(data, 0):
		return "text/plain; charset=utf-8", true
	}
	return "", false
}

func (s *Service) filePath(sum string) string { return filepath.Join(s.dir, sum) }

// keep writes a file under the name of its checksum. The same content is
// stored once. The file is on disk before the record refers to it.
func (s *Service) keep(u Upload) (sum string, err error) {
	if kind, _ := contentType(u.Data); kind == "" {
		return "", fault.Invalid("file", "This kind of file is not accepted. Use PDF, PNG, JPEG, text or an office file.")
	}
	h := sha256.Sum256(u.Data)
	sum = hex.EncodeToString(h[:])
	if old, err := os.ReadFile(s.filePath(sum)); err == nil && bytes.Equal(old, u.Data) {
		return sum, nil
	}
	tmp, err := os.CreateTemp(s.dir, "incoming-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // does nothing after the rename
	_, err = tmp.Write(u.Data)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.filePath(sum))
	}
	return sum, err
}

// readFile returns a stored file after checking that it is unchanged.
func (s *Service) readFile(sum string) ([]byte, error) {
	data, err := os.ReadFile(s.filePath(sum))
	if err != nil {
		return nil, fault.Invalid("", "The file is missing in the data folder. Restore it from the backup.")
	}
	if h := sha256.Sum256(data); hex.EncodeToString(h[:]) != sum {
		return nil, fault.Invalid("", "The file was changed outside this program and is not shown. Restore it from the backup.")
	}
	return data, nil
}

// contentSum is the checksum over everything a signature covers.
func contentSum(doc Document, v Version) string {
	h := sha256.New()
	for _, part := range []string{doc.Number, fmt.Sprint(v.Number), v.Title, v.Reason, v.Changes, v.Body, v.FileSum, fmt.Sprint(v.Reading)} {
		_, _ = io.WriteString(h, fmt.Sprintf("%d:%s\n", len(part), part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// File returns the attachment of a version. inline tells whether a browser
// may show it.
func (s *Service) File(u Viewer, version int64) (name, kind string, data []byte, inline bool, err error) {
	var v Version
	err = s.db.View(func(tx *store.Tx) error {
		_, x, err := s.visible(tx, u, version)
		v = x
		return err
	})
	if err != nil {
		return
	}
	if v.FileSum == "" {
		err = store.ErrNotFound
		return
	}
	if data, err = s.readFile(v.FileSum); err != nil {
		return
	}
	kind, inline = contentType(data)
	return v.FileName, kind, data, inline, nil
}

// Damage is a version whose content no longer matches its signatures.
type Damage struct {
	Doc     Document
	Version Version
	Problem string
}

// Integrity compares every signed version with its checksum and every file
// with its name.
func (s *Service) Integrity() (checked int, bad []Damage, err error) {
	var files []file
	err = s.db.View(func(tx *store.Tx) error {
		files = s.files(tx)
		return nil
	})
	for _, f := range files {
		for _, v := range f.Versions {
			if v.ContentSum == "" && v.FileSum == "" {
				continue
			}
			checked++
			if v.ContentSum != "" && contentSum(f.Doc, v) != v.ContentSum {
				bad = append(bad, Damage{f.Doc, v, "The text differs from what was signed."})
			}
			if v.FileSum != "" {
				if _, ferr := s.readFile(v.FileSum); ferr != nil {
					bad = append(bad, Damage{f.Doc, v, ferr.Error()})
				}
			}
		}
	}
	return checked, bad, err
}

// cleanName makes a file name safe to store and to send.
func cleanName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"|?*;`, r) {
			return '_'
		}
		return r
	}, name[strings.LastIndex(name, "/")+1:])
	if r := []rune(name); len(r) > 100 {
		name = string(r[len(r)-100:])
	}
	if strings.Trim(name, ". ") == "" {
		return "file"
	}
	return name
}
