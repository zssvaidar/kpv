package manifests

import "strings"

// parseRequirements reads requirements.txt as pip does for what it reports:
// lines ending in \ are joined to the next (a comment line never is), a #
// at the start or after whitespace starts a comment, and each requirement's
// leading PEP 508 name is reported normalized as PEP 503 says. A line that is
// an option, a URL or a path is one UnsupportedLine finding and is neither
// followed nor reported.
func parseRequirements(text string) ([]Dependency, []Finding) {
	var dependencies []Dependency
	var findings []Finding
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		first := i + 1
		line := strings.TrimSuffix(lines[i], "\r")
		for !startsComment(line) && strings.HasSuffix(line, `\`) && i+1 < len(lines) {
			i++
			line = strings.TrimSuffix(line, `\`) + strings.TrimSuffix(lines[i], "\r")
		}
		line = strings.TrimSuffix(line, `\`)
		line = strings.TrimSpace(stripComment(line))
		if line == "" {
			continue
		}
		name, ok := requirementName(line)
		if !ok {
			findings = append(findings, Finding{Kind: UnsupportedLine, Line: first})
			continue
		}
		dependencies = append(dependencies, Dependency{Name: normalizePython(name)})
	}
	return dependencies, findings
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\f' || c == '\v' }

// startsComment is pip's COMMENT_RE matched at the start: optional
// whitespace, then #.
func startsComment(line string) bool {
	return strings.HasPrefix(strings.TrimLeft(line, " \t\f\v"), "#")
}

// stripComment removes a # at the start or after whitespace, and the rest.
func stripComment(line string) string {
	for i := 0; i < len(line); i++ {
		if line[i] == '#' && (i == 0 || isSpace(line[i-1])) {
			return line[:i]
		}
	}
	return line
}

func isNameChar(c byte, edge bool) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	case edge:
		return false
	}
	return c == '.' || c == '-' || c == '_'
}

// archives are the endings pip takes a bare name for a file by.
var archives = []string{".whl", ".zip", ".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz", ".tar.xz", ".txz"}

// requirementName is the leading PEP 508 name of a requirement line, which
// must be followed by the end, whitespace, extras, a version, a marker or
// "@ url". An option (-r, --index-url, ...), a URL or a path is not one.
func requirementName(line string) (string, bool) {
	if !isNameChar(line[0], true) {
		return "", false
	}
	end := 1
	for end < len(line) && isNameChar(line[end], false) {
		end++
	}
	for end > 1 && !isNameChar(line[end-1], true) {
		end--
	}
	name := line[:end]
	if end < len(line) && !strings.ContainsRune(" \t\f\v[(<>=!~;@", rune(line[end])) {
		return "", false
	}
	lower := strings.ToLower(name)
	for _, archive := range archives {
		if strings.HasSuffix(lower, archive) {
			return "", false
		}
	}
	return name, true
}

// normalizePython is PEP 503's normalization: lower case, each run of -, _
// and . one -.
func normalizePython(name string) string {
	var out strings.Builder
	run := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '-' || c == '_' || c == '.' {
			if !run {
				out.WriteByte('-')
			}
			run = true
			continue
		}
		run = false
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out.WriteByte(c)
	}
	return out.String()
}
