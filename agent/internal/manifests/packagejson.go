package manifests

import (
	"bytes"
	"encoding/json"
)

// parsePackageJSON reads the keys of dependencies and devDependencies, in
// file order and exactly as written; every other section is skipped. ok is
// false for invalid JSON, a top level that is not an object, or one of the
// two sections that is not an object of strings. As JSON.parse, which npm
// uses, a section given twice is the last one.
func parsePackageJSON(data []byte) ([]Dependency, bool) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if !json.Valid(data) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	type section struct {
		name  string
		names []string
	}
	var sections []section
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		key, _ := token.(string)
		if key != SectionDependencies && key != SectionDevDependencies {
			var skip json.RawMessage
			if err := decoder.Decode(&skip); err != nil {
				return nil, false
			}
			continue
		}
		names, ok := objectOfStrings(decoder)
		if !ok {
			return nil, false
		}
		kept := sections[:0]
		for _, earlier := range sections {
			if earlier.name != key {
				kept = append(kept, earlier)
			}
		}
		sections = append(kept, section{name: key, names: names})
	}
	var out []Dependency
	for _, section := range sections {
		for _, name := range section.names {
			out = append(out, Dependency{Name: name, Section: section.name})
		}
	}
	return out, true
}

// objectOfStrings reads the next value, which must be an object whose every
// value is a string, and answers its keys in order.
func objectOfStrings(decoder *json.Decoder) ([]string, bool) {
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	var names []string
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		name, _ := token.(string)
		value, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		if _, ok := value.(string); !ok {
			return nil, false
		}
		names = append(names, name)
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, false
	}
	return names, true
}
