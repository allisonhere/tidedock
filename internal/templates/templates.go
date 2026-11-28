// Package templates is the app-template library: ready-made container
// definitions (image, ports, volumes, environment) that open WhatTheDock's
// create form prefilled, so deploying a common service is "pick, adjust,
// confirm".
//
// Templates come from two places: a small built-in set, and an optional
// templates.json next to the settings file in Portainer's template format
// (version 2, container templates only), so an existing Portainer template
// list can be reused as is. Stack templates (types 2 and 3) and Windows-only
// entries are skipped and counted.
package templates

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EnvVar is one environment variable a template sets. Value may be empty: the
// create form then shows `NAME=` for the user to fill in (used for secrets,
// which built-in templates never pre-fill).
type EnvVar struct {
	Name  string
	Value string
	Label string
}

// Template describes one deployable container.
type Template struct {
	Title       string
	Description string
	Category    string
	Image       string
	Command     string
	Restart     string
	Note        string
	// Ports are "host:container" or "host:container/proto".
	Ports []string
	// Mounts are "source:target" or "source:target:ro"; a source with no path
	// separator is a named volume.
	Mounts []string
	Env    []EnvVar
}

// ContainerName is the template's title as a container name: lower-case,
// with anything Docker would reject replaced by '-'.
func (t Template) ContainerName() string { return slug(t.Title) }

func slug(s string) string {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '.':
			b.WriteRune(r)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// Filter returns the templates whose title, category, description, or image
// contain every whitespace-separated word of query (case-insensitive). An empty
// query returns all of them.
func Filter(all []Template, query string) []Template {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return all
	}
	var out []Template
	for _, t := range all {
		haystack := strings.ToLower(t.Title + " " + t.Category + " " + t.Description + " " + t.Image)
		match := true
		for _, w := range words {
			if !strings.Contains(haystack, w) {
				match = false
				break
			}
		}
		if match {
			out = append(out, t)
		}
	}
	return out
}

// Path is where the optional user template file lives: templates.json in the
// same directory as the settings file. Empty when there is no settings path.
func Path(settingsPath string) string {
	if strings.TrimSpace(settingsPath) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settingsPath), "templates.json")
}

// Load returns the built-in templates followed by any from the user's
// templates.json, how many entries of that file were skipped (unsupported
// type or unusable), and an error for a file that exists but cannot be read.
// The built-ins are returned even when err is non-nil. A missing file is not
// an error.
func Load(settingsPath string) (all []Template, skipped int, err error) {
	all = Builtin()
	path := Path(settingsPath)
	if path == "" {
		return all, 0, nil
	}
	data, readErr := os.ReadFile(path)
	if errors.Is(readErr, os.ErrNotExist) {
		return all, 0, nil
	}
	if readErr != nil {
		return all, 0, fmt.Errorf("templates: %w", readErr)
	}
	user, skipped, parseErr := ParsePortainer(data)
	if parseErr != nil {
		return all, 0, fmt.Errorf("templates: %s: %w", path, parseErr)
	}
	return append(all, user...), skipped, nil
}

type portainerTemplate struct {
	Type        int      `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Categories  []string `json:"categories"`
	Image       string   `json:"image"`
	Command     string   `json:"command"`
	Platform    string   `json:"platform"`
	Note        string   `json:"note"`
	Restart     string   `json:"restart_policy"`
	Ports       []string `json:"ports"`
	Env         []struct {
		Name    string `json:"name"`
		Label   string `json:"label"`
		Default string `json:"default"`
	} `json:"env"`
	Volumes []struct {
		Container string `json:"container"`
		Bind      string `json:"bind"`
		ReadOnly  bool   `json:"readonly"`
	} `json:"volumes"`
}

// ParsePortainer reads Portainer's template JSON: either the version-2 object
// {"templates":[…]} or a bare array (version 1). It keeps container templates
// (type 1, or no type) and returns how many entries it had to skip.
func ParsePortainer(data []byte) (out []Template, skipped int, err error) {
	var raw []json.RawMessage
	var wrapped struct {
		Templates []json.RawMessage `json:"templates"`
	}
	if json.Unmarshal(data, &wrapped) == nil && wrapped.Templates != nil {
		raw = wrapped.Templates
	} else if err := json.Unmarshal(data, &raw); err != nil {
		return nil, 0, errors.New("not a Portainer template file (expected {\"templates\": […]} or an array)")
	}
	for _, item := range raw {
		var p portainerTemplate
		if json.Unmarshal(item, &p) != nil {
			skipped++
			continue
		}
		if (p.Type != 0 && p.Type != 1) || strings.EqualFold(p.Platform, "windows") ||
			strings.TrimSpace(p.Title) == "" || strings.TrimSpace(p.Image) == "" {
			skipped++
			continue
		}
		t := Template{
			Title:       strings.TrimSpace(p.Title),
			Description: strings.TrimSpace(p.Description),
			Image:       strings.TrimSpace(p.Image),
			Command:     strings.TrimSpace(p.Command),
			Restart:     strings.TrimSpace(p.Restart),
			Note:        strings.TrimSpace(p.Note),
		}
		if len(p.Categories) > 0 {
			t.Category = strings.TrimSpace(p.Categories[0])
		}
		for _, port := range p.Ports {
			if port = strings.TrimSpace(port); port != "" {
				t.Ports = append(t.Ports, normalizePort(port))
			}
		}
		for _, e := range p.Env {
			if strings.TrimSpace(e.Name) != "" {
				t.Env = append(t.Env, EnvVar{Name: strings.TrimSpace(e.Name), Value: e.Default, Label: e.Label})
			}
		}
		for _, v := range p.Volumes {
			container := strings.TrimSpace(v.Container)
			if container == "" {
				continue
			}
			source := strings.TrimSpace(v.Bind)
			if source == "" {
				source = slug(t.Title) + "-" + slug(filepath.Base(container))
			}
			mount := source + ":" + container
			if v.ReadOnly {
				mount += ":ro"
			}
			t.Mounts = append(t.Mounts, mount)
		}
		out = append(out, t)
	}
	return out, skipped, nil
}

// normalizePort turns Portainer's container-only "80/tcp" (or "80") into the
// create form's "80:80/tcp"; a "host:container" entry is kept.
func normalizePort(port string) string {
	if strings.Contains(port, ":") {
		return port
	}
	number, proto, hasProto := strings.Cut(port, "/")
	out := number + ":" + number
	if hasProto {
		out += "/" + proto
	}
	return out
}
