package factile

import (
	"context"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/factile/factile/pkg/vfs"
)

const ReferenceBase = "https://factile.com/r/#"
const DesktopScheme = "factile-open://"

type Reference struct {
	Bundle, Path, ID, Git, Cloud, Ref, Revision, Section string
}

type ReferenceLinks struct {
	URL        string `json:"url"`
	WithSource string `json:"with_source,omitempty"`
	Permalink  string `json:"permalink,omitempty"`
}

var gitLocation = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*\.[a-zA-Z]+(/[a-zA-Z0-9_][a-zA-Z0-9._-]*){2,}$`)
var cloudLocation = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,98}[a-z0-9])?/[a-z0-9]([a-z0-9-]{0,98}[a-z0-9])?$`)
var selectorText = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./:-]{0,255}$`)

func IsReference(s string) bool {
	return strings.HasPrefix(s, "#") || strings.HasPrefix(s, ReferenceBase) || strings.HasPrefix(s, DesktopScheme)
}

func validSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.EqualFold(s, ".git") && !strings.EqualFold(s, ".factile") &&
		utf8.ValidString(s) && !strings.ContainsAny(s, "/\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func ParseReference(raw string) (Reference, error) {
	invalid := NewError(ErrInvalidPath, "Invalid Factile reference. Expected https://factile.com/r/#bundle/path or #bundle/path.")
	if !IsReference(raw) || len(raw) > 8192 {
		return Reference{}, invalid
	}
	switch {
	case strings.HasPrefix(raw, ReferenceBase):
		raw = strings.TrimPrefix(raw, ReferenceBase)
	case strings.HasPrefix(raw, DesktopScheme):
		raw = strings.TrimPrefix(raw, DesktopScheme)
	default:
		raw = raw[1:]
	}
	if strings.Contains(raw, "#") {
		return Reference{}, invalid
	}
	p, q, _ := strings.Cut(raw, "?")
	parts := strings.Split(p, "/")
	for i, part := range parts {
		value, err := url.PathUnescape(part)
		if err != nil || !validSegment(value) {
			return Reference{}, invalid
		}
		parts[i] = value
	}
	if last := len(parts) - 1; last > 0 {
		parts[last] = strings.TrimSuffix(parts[last], ".md")
		if !validSegment(parts[last]) || strings.HasSuffix(parts[last], ".md") {
			return Reference{}, invalid
		}
	}
	ref := Reference{Bundle: parts[0], Path: "/" + strings.Join(parts[1:], "/")}
	opts, err := url.ParseQuery(q)
	if err != nil {
		return Reference{}, invalid
	}
	for key, values := range opts {
		if len(values) != 1 || values[0] == "" || !utf8.ValidString(values[0]) || strings.IndexFunc(values[0], unicode.IsControl) >= 0 {
			return Reference{}, invalid
		}
		v := values[0]
		switch key {
		case "id":
			if !vfs.BundleID.MatchString(v) {
				return Reference{}, invalid
			}
			ref.ID = v
		case "git":
			if !gitLocation.MatchString(v) {
				return Reference{}, invalid
			}
			ref.Git = v
		case "cloud":
			if !cloudLocation.MatchString(v) {
				return Reference{}, invalid
			}
			ref.Cloud = v
		case "section":
			if !validSegment(v) {
				return Reference{}, invalid
			}
			ref.Section = v
		case "rev", "ref":
			if !selectorText.MatchString(v) || strings.Contains(v, "..") || ref.Ref != "" || ref.Revision != "" {
				return Reference{}, invalid
			}
			if key == "ref" {
				ref.Ref = v
			} else {
				ref.Revision = v
			}
		default:
			return Reference{}, invalid
		}
	}
	return ref, nil
}

func (ref Reference) URL() string {
	parts := strings.Split(strings.TrimSuffix(ref.Bundle+ref.Path, "/"), "/")
	for i, part := range parts {
		parts[i] = url.QueryEscape(part)
		parts[i] = strings.ReplaceAll(parts[i], "+", "%20")
	}
	s := ReferenceBase + strings.Join(parts, "/")
	q := url.Values{}
	for key, value := range map[string]string{"id": ref.ID, "section": ref.Section, "git": ref.Git, "cloud": ref.Cloud, "ref": ref.Ref, "rev": ref.Revision} {
		if value != "" {
			q.Set(key, value)
		}
	}
	if len(q) > 0 {
		s += "?" + strings.ReplaceAll(q.Encode(), "%2F", "/")
	}
	return s
}

func referenceBundle(m vfs.Mount) *vfs.BundleConfig {
	if m.SourcePath == "" {
		return nil
	}
	if manifest, err := vfs.LoadManifest(m.SourcePath); err == nil && manifest.Bundle != nil {
		return manifest.Bundle
	}
	if m.Kind == vfs.SourceKindFactile {
		return &vfs.BundleConfig{Name: path.Base(m.Source)}
	}
	return nil
}

// Links are always relative to the owning bundle, regardless of where it is mounted.
func (w *LocalWorkspace) Links(ctx context.Context, inputPath, section string) (ReferenceLinks, error) {
	mounts, t, err := w.resolveReadable(ctx, inputPath)
	if err != nil {
		return ReferenceLinks{}, err
	}
	if t.Path == "/" {
		t.Mount, _ = mountByPath(mounts, "/")
	} else if !t.Exists {
		return ReferenceLinks{}, errorf(ErrConceptNotFound, "Missing reference target: %s", inputPath)
	}
	b := referenceBundle(t.Mount)
	if b == nil || !validSegment(b.Name) {
		return ReferenceLinks{}, NewError(ErrInvalidBundle, "A reference needs a named bundle with a portable name.")
	}
	ref := Reference{Bundle: b.Name, ID: b.ID, Path: "/" + t.ConceptID, Section: section}
	links := ReferenceLinks{URL: ref.URL()}
	if _, err := ParseReference(links.URL); err != nil {
		return ReferenceLinks{}, err
	}
	git, cloud, rev := referenceSource(ctx, t)
	if git != "" || cloud != "" {
		src := ref
		src.Git = git
		src.Cloud = cloud
		links.WithSource = src.URL()
	}
	if rev != "" {
		ref.Revision = rev
		links.Permalink = ref.URL()
	}
	return links, nil
}

func (links ReferenceLinks) Select(source, pin bool) (string, error) {
	value := links.URL
	if source {
		if links.WithSource == "" {
			return "", NewError(ErrUnsupportedSource, "No portable Git or hosted source is available.")
		}
		value = links.WithSource
	}
	if pin {
		if links.Permalink == "" {
			return "", NewError(ErrRevisionNotAvailable, "No exact source revision matches the current content.")
		}
		r, _ := ParseReference(value)
		pinned, _ := ParseReference(links.Permalink)
		r.Revision = pinned.Revision
		value = r.URL()
	}
	return value, nil
}
