package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// options are the settings from settings.conf, overridden by the flags given
// before the command. The zero value is the most restrictive.
type options struct {
	GPU        bool // gpu, --gpu: pass the host's GPUs through
	Display    bool // display, --display: share the host's Wayland display
	NoFirewall bool // firewall = false, --no-firewall: unrestricted network access
}

// set changes the option named key in settings.conf to value.
func (o *options) set(key, value string) error {
	var err error
	switch key {
	case "gpu":
		o.GPU, err = parseBool(value)
	case "display":
		o.Display, err = parseBool(value)
	case "firewall":
		var on bool
		on, err = parseBool(value)
		o.NoFirewall = err == nil && !on
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

func parseBool(value string) (bool, error) {
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("want true or false, not %q", value)
}

// comment matches a comment in settings.conf. The # has to come first or after
// a space, so that values can contain one.
var comment = regexp.MustCompile(`(^|\s)#.*`)

// parseSettings parses settings.conf, which is at path. Anything it doesn't
// understand is an error, so a typo can't silently change what is shared.
func parseSettings(path string, data []byte) (options, error) {
	var opts options
	seen := make(map[string]bool)
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(comment.ReplaceAllString(line, ""))
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		var err error
		switch {
		case !ok:
			err = errors.New("want key = value")
		case seen[key]:
			err = fmt.Errorf("%s is set twice", key)
		default:
			err = opts.set(key, value)
		}
		if err != nil {
			return options{}, fmt.Errorf("%s:%d: %w", path, i+1, err)
		}
		seen[key] = true
	}
	return opts, nil
}

// parseOptions splits the flags off the front of args and applies them to
// opts. Everything from the command on is left alone, since shell passes its
// args through to bash.
func parseOptions(opts options, args []string) (options, []string) {
	for ; len(args) > 0; args = args[1:] {
		switch args[0] {
		case "--gpu":
			opts.GPU = true
		case "--no-gpu":
			opts.GPU = false
		case "--display":
			opts.Display = true
		case "--no-display":
			opts.Display = false
		case "--firewall":
			opts.NoFirewall = false
		case "--no-firewall":
			opts.NoFirewall = true
		default:
			return opts, args
		}
	}
	return opts, args
}
