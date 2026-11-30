package scim

import (
	"bytes"
	"encoding/json"
	"strings"
)

// projection holds the attributes and excludedAttributes query parameters
// of RFC 7644 section 3.9. Its keys are lowercased attribute names; a nil
// value selects the whole attribute, otherwise the named sub-attributes.
type projection struct {
	attrs   map[string]map[string]bool
	exclude bool
}

// alwaysReturned is the minimum set of RFC 7644 section 3.9: id is
// returned "always" (RFC 7643 section 3.1), and the example there keeps
// schemas as well.
var alwaysReturned = map[string]bool{"id": true, "schemas": true}

// parseProjection reads the comma-separated attributes and
// excludedAttributes lists. ok is false when both are set, which RFC 7644
// section 3.9 calls mutually exclusive.
func parseProjection(include, exclude string, schema Schema) (p projection, ok bool) {
	switch {
	case include != "" && exclude != "":
		return projection{}, false
	case include != "":
		return projection{attrs: parseAttributeList(include, schema)}, true
	case exclude != "":
		return projection{attrs: parseAttributeList(exclude, schema), exclude: true}, true
	}
	return projection{}, true
}

// parseAttributeList reads a comma-separated list in the attribute notation
// of RFC 7644 section 3.10. Attributes of other schemas are skipped, since
// resources have none.
func parseAttributeList(raw string, schema Schema) map[string]map[string]bool {
	attrs := map[string]map[string]bool{}
	prefix := strings.ToLower(string(schema)) + ":"
	for _, name := range strings.Split(raw, ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		name = strings.TrimPrefix(name, prefix)
		if name == "" || strings.HasPrefix(name, "urn:") {
			continue
		}
		attr, sub, hasSub := strings.Cut(name, ".")
		if !hasSub {
			attrs[attr] = nil
			continue
		}
		subs, seen := attrs[attr]
		if seen && subs == nil {
			continue // the whole attribute was named already
		}
		if subs == nil {
			subs = map[string]bool{}
			attrs[attr] = subs
		}
		subs[sub] = true
	}
	return attrs
}

func (p projection) empty() bool {
	return p.attrs == nil
}

// apply returns resource limited to the projection, or resource itself when
// there is none.
func (p projection) apply(resource any) (any, error) {
	if p.empty() {
		return resource, nil
	}
	raw, err := json.Marshal(resource)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}

	for key, value := range obj {
		lower := strings.ToLower(key)
		if alwaysReturned[lower] {
			continue
		}
		subs, named := p.attrs[lower]
		switch {
		case p.exclude && named && subs == nil:
			delete(obj, key)
		case p.exclude && named:
			obj[key] = filterSubAttributes(value, subs, false)
		case !p.exclude && !named:
			delete(obj, key)
		case !p.exclude && subs != nil:
			obj[key] = filterSubAttributes(value, subs, true)
		}
	}
	return obj, nil
}

// filterSubAttributes keeps (or drops) the named sub-attributes of a complex
// value, or of each value of a multi-valued one.
func filterSubAttributes(value any, subs map[string]bool, keep bool) any {
	switch v := value.(type) {
	case map[string]any:
		for k := range v {
			if subs[strings.ToLower(k)] != keep {
				delete(v, k)
			}
		}
	case []any:
		for _, item := range v {
			filterSubAttributes(item, subs, keep)
		}
	}
	return value
}
