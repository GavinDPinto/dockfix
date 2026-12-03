package dockerfile

import "strings"

// ImageRef is a parsed image reference such as
// "docker.io/library/node:20-alpine@sha256:...".
type ImageRef struct {
	Raw    string
	Name   string // everything before the tag/digest
	Tag    string
	Digest string
}

// ParseImageRef splits an image reference into name, tag and digest.
func ParseImageRef(s string) ImageRef {
	r := ImageRef{Raw: s, Name: s}
	if i := strings.Index(r.Name, "@"); i >= 0 {
		r.Digest = r.Name[i+1:]
		r.Name = r.Name[:i]
	}
	if i := strings.LastIndex(r.Name, ":"); i >= 0 && i > strings.LastIndex(r.Name, "/") {
		r.Tag = r.Name[i+1:]
		r.Name = r.Name[:i]
	}
	return r
}

// Repo returns the last path component of the image name, e.g. "node" for
// "docker.io/library/node".
func (r ImageRef) Repo() string {
	name := strings.ToLower(r.Name)
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}
	return name
}

// IsScratch reports whether the image is the empty "scratch" image.
func (r ImageRef) IsScratch() bool { return strings.EqualFold(r.Name, "scratch") }

// String returns the reference in canonical name[:tag][@digest] form.
func (r ImageRef) String() string {
	s := r.Name
	if r.Tag != "" {
		s += ":" + r.Tag
	}
	if r.Digest != "" {
		s += "@" + r.Digest
	}
	return s
}

// Contains reports whether the lower-cased name or tag contains sub.
func (r ImageRef) Contains(sub string) bool {
	return strings.Contains(strings.ToLower(r.Name), sub) || strings.Contains(strings.ToLower(r.Tag), sub)
}
