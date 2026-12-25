package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseSettings(t *testing.T) {
	for _, tc := range []struct {
		text    string
		want    options
		wantErr string
	}{
		{"", options{}, ""},
		{"# gpu = true\n\n  gpu=true # yes\nfirewall = false", options{GPU: true, NoFirewall: true}, ""},
		{"display = true\r\nfirewall = true\r\n", options{Display: true}, ""},
		{"gpu = true\nfirewal = false", options{}, `f:2: unknown setting "firewal"`},
		{"gpu = true\n\ngpu = false", options{}, "f:3: gpu is set twice"},
		{"firewall = no", options{}, `f:1: firewall: want true or false, not "no"`},
		{"firewall =", options{}, `f:1: firewall: want true or false, not ""`},
		{"gpu = true#", options{}, `f:1: gpu: want true or false, not "true#"`},
		{"gpu", options{}, "f:1: want key = value"},
	} {
		got, err := parseSettings("f", []byte(tc.text))
		gotErr := ""
		if err != nil {
			gotErr = err.Error()
		}
		if !reflect.DeepEqual(got, tc.want) || gotErr != tc.wantErr {
			t.Errorf("parseSettings(%q) = %+v, %q; want %+v, %q", tc.text, got, gotErr, tc.want, tc.wantErr)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	// The first run creates every file, with nothing shared and the firewall on.
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Options, options{}) {
		t.Errorf("default options = %+v, want none", c.Options)
	}

	// Later runs keep your changes and only create what is missing.
	settings := filepath.Join(configHome, "claude-sandbox", "settings.conf")
	allowlist := filepath.Join(configHome, "claude-sandbox", "allowlist")
	if err := os.WriteFile(settings, []byte("gpu = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(allowlist); err != nil {
		t.Fatal(err)
	}
	c, err = loadConfig()
	if err != nil || !c.Options.GPU || len(c.Files["allowlist"]) == 0 {
		t.Errorf("after editing: options = %+v, allowlist of %d bytes, %v", c.Options, len(c.Files["allowlist"]), err)
	}

	// A malformed or unreadable file is an error, naming the file.
	if err := os.WriteFile(settings, []byte("firewall = flase\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), settings+":1:") {
		t.Errorf("malformed settings.conf: error = %v", err)
	}
	os.Remove(settings)
	if err := os.Symlink("nowhere", settings); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), settings) {
		t.Errorf("unreadable settings.conf: error = %v", err)
	}
}
