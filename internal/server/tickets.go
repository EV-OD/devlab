package server

import (
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
)

// Ticket is one lab task. The file tasks/<dir>/TASK.md starts with a small
// header between "---" lines:
//
//	id: 01
//	title: First deploy of the notes API
//	summary: One sentence for the list.
//	runs_on: amd1, cloudflare
//	asked_by: Dana, platform lead
//	minutes: 60
type Ticket struct {
	ID       string   `json:"id"`
	Slug     string   `json:"slug"` // directory name, used in URLs
	Title    string   `json:"title"`
	Summary  string   `json:"summary"`
	RunsOn   []string `json:"runsOn"`
	AskedBy  string   `json:"askedBy"`
	Minutes  int      `json:"minutes"`
	Markdown string   `json:"markdown,omitempty"`
}

// parseFrontmatter splits "---\nkey: value\n---\nbody". Without a header the
// whole input is the body.
func parseFrontmatter(src string) (map[string]string, string) {
	meta := map[string]string{}
	src = strings.ReplaceAll(src, "\r\n", "\n")
	if !strings.HasPrefix(src, "---\n") {
		return meta, src
	}
	rest := src[4:]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		return meta, src
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		k, v, ok := strings.Cut(line, ":")
		if ok {
			meta[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return meta, strings.TrimLeft(rest[end+5:], "\n")
}

func loadTickets(fsys fs.FS) ([]Ticket, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, err
	}
	var out []Ticket
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(fsys, path.Join(e.Name(), "TASK.md"))
		if err != nil {
			continue
		}
		meta, body := parseFrontmatter(string(b))
		t := Ticket{
			ID:       orDefault(meta["id"], leadingNumber(e.Name())),
			Slug:     e.Name(),
			Title:    orDefault(meta["title"], e.Name()),
			Summary:  meta["summary"],
			AskedBy:  meta["asked_by"],
			Markdown: body,
		}
		t.Minutes, _ = strconv.Atoi(meta["minutes"])
		for _, p := range strings.Split(meta["runs_on"], ",") {
			if p = strings.TrimSpace(p); p != "" {
				t.RunsOn = append(t.RunsOn, p)
			}
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func leadingNumber(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
