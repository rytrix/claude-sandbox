package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

// configFS holds the default config files. They only serve to populate the
// config directory, which is where they are read from at runtime. Files ending
// in .tmpl are rendered with templateData (e.g. {{.Subnet}}) and used without
// the suffix.
//
//go:embed config
var configFS embed.FS

// templateData holds the values the .tmpl files can use.
var templateData = struct{ Subnet string }{subnet}

// configNames returns the names of the config files.
func configNames() []string {
	entries, err := configFS.ReadDir("config")
	if err != nil {
		panic(err) // can't happen, the directory is embedded
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// populateConfig creates the config files that are missing from dir, with
// their defaults. Existing files are never changed.
func populateConfig(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range configNames() {
		data, err := configFS.ReadFile("config/" + name)
		if err != nil {
			return err
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		if err = errors.Join(err, f.Close()); err != nil {
			os.Remove(path) // or the next run would take it for yours
			return err
		}
	}
	return nil
}

// loadFiles returns the config files in dir by name, with templates rendered.
func loadFiles(dir string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	for _, name := range configNames() {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if base, ok := strings.CutSuffix(name, ".tmpl"); ok {
			name = base
			if data, err = render(path, data); err != nil {
				return nil, err
			}
		}
		files[name] = data
	}
	return files, nil
}

func render(name string, text []byte) ([]byte, error) {
	t, err := template.New(name).Option("missingkey=error").Parse(string(text))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, templateData); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// filesHash returns a short hash of the named files, used to tell whether an
// image (or the proxy container) was built from the current files.
func filesHash(files map[string][]byte, names []string) string {
	h := sha256.New()
	for _, name := range names {
		fmt.Fprintf(h, "%s %d\n", name, len(files[name]))
		h.Write(files[name])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
