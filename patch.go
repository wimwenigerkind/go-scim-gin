package scim

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// PatchOp https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2
type PatchOp string

const (
	// PatchOpAdd https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2.1
	PatchOpAdd PatchOp = "add"

	// PatchOpRemove https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2.2
	PatchOpRemove PatchOp = "remove"

	// PatchOpReplace https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2.3
	PatchOpReplace PatchOp = "replace"
)

// PatchOperation is one validated operation of a PATCH request.
// https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2
type PatchOperation struct {
	// Op is lowercased: clients such as Entra ID send "Replace".
	Op PatchOp

	// Path is always set. An add or replace without a path is split into
	// one operation per attribute of its value, so providers see one form.
	Path *PatchPath

	// Value is the operation's raw JSON value. It stays raw because its
	// shape depends on the target attribute. A remove may carry one too:
	// Entra ID without aadOptscim062020 sends the members to remove as
	// value instead of in a path filter.
	Value json.RawMessage
}

// PatchPath https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2
//
//	PATH = attrPath / valuePath [subAttr]
//
// "emails[type eq \"work\"].value" becomes Attribute "emails", Filter
// type eq "work" and SubAttribute "value".
type PatchPath struct {
	// Schema is set for an attribute of another schema than the resource's,
	// such as the enterprise extension. A core attribute written fully
	// qualified is reduced to its short name.
	Schema Schema

	// Attribute keeps the client's spelling, but attribute names are case
	// insensitive: compare it with strings.EqualFold.
	Attribute string

	// Filter selects values of a multi-valued attribute.
	Filter *Filter

	SubAttribute string
}

// patchError carries the scimType a failed PATCH request is answered with.
type patchError struct {
	scimType ScimType
	msg      string
}

func patchErrorf(scimType ScimType, format string, args ...any) *patchError {
	return &patchError{scimType: scimType, msg: fmt.Sprintf(format, args...)}
}

type patchRequest struct {
	Schemas    []Schema `json:"schemas"`
	Operations []struct {
		Op    string          `json:"op"`
		Path  string          `json:"path"`
		Value json.RawMessage `json:"value"`
	} `json:"Operations"`
}

// parsePatchRequest validates a PATCH body for a resource of the given
// schema.
func parsePatchRequest(req patchRequest, schema Schema) ([]PatchOperation, *patchError) {
	if !containsSchema(req.Schemas, SchemaPatchOp) {
		return nil, patchErrorf(ScimTypeInvalidSyntax, "schemas must contain %s", SchemaPatchOp)
	}
	if len(req.Operations) == 0 {
		return nil, patchErrorf(ScimTypeInvalidSyntax, "Operations must contain at least one operation")
	}

	var ops []PatchOperation
	for i, raw := range req.Operations {
		op := PatchOp(strings.ToLower(raw.Op))
		hasValue := len(raw.Value) > 0 && !bytes.Equal(bytes.TrimSpace(raw.Value), []byte("null"))

		switch op {
		case PatchOpAdd, PatchOpReplace:
			if !hasValue {
				return nil, patchErrorf(ScimTypeInvalidSyntax, "operation %d: %s requires a value", i, op)
			}
			if raw.Path == "" {
				expanded, perr := expandPatchValue(i, op, raw.Value, schema)
				if perr != nil {
					return nil, perr
				}
				ops = append(ops, expanded...)
				continue
			}
		case PatchOpRemove:
			// https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2.2
			if raw.Path == "" {
				return nil, patchErrorf(ScimTypeNoTarget, "operation %d: remove requires a path", i)
			}
		default:
			return nil, patchErrorf(ScimTypeInvalidSyntax, "operation %d: unknown op %q", i, raw.Op)
		}

		var value json.RawMessage
		if hasValue {
			value = raw.Value
		}
		pathOp, perr := newPatchOperation(i, op, raw.Path, value, schema)
		if perr != nil {
			return nil, perr
		}
		ops = append(ops, pathOp)
	}
	return ops, nil
}

// expandPatchValue splits an add or replace without a path into one
// operation per attribute. https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2.1
// defines the value as attributes of the resource, nested by complex
// attribute and by extension schema URN. Entra ID with aadOptscim062020
// writes the keys as paths instead ("name.givenName", or an extension URN
// followed by the attribute), which parsePatchPath reads as well.
func expandPatchValue(i int, op PatchOp, value json.RawMessage, schema Schema) ([]PatchOperation, *patchError) {
	members, err := objectMembers(value)
	if err != nil {
		return nil, patchErrorf(ScimTypeInvalidSyntax, "operation %d: %s without a path requires an object value", i, op)
	}
	if len(members) == 0 {
		return nil, patchErrorf(ScimTypeInvalidSyntax, "operation %d: %s without a path requires at least one attribute", i, op)
	}

	var ops []PatchOperation
	for _, m := range members {
		if isSchemaURN(m.key, schema) {
			if strings.EqualFold(m.key, string(schema)) {
				nested, perr := expandPatchValue(i, op, m.value, schema)
				if perr != nil {
					return nil, perr
				}
				ops = append(ops, nested...)
				continue
			}
			extension, err := objectMembers(m.value)
			if err != nil {
				return nil, patchErrorf(ScimTypeInvalidSyntax, "operation %d: value of %s must be an object", i, m.key)
			}
			for _, e := range extension {
				pathOp, perr := newPatchOperation(i, op, m.key+":"+e.key, e.value, schema)
				if perr != nil {
					return nil, perr
				}
				ops = append(ops, pathOp)
			}
			continue
		}

		pathOp, perr := newPatchOperation(i, op, m.key, m.value, schema)
		if perr != nil {
			return nil, perr
		}
		ops = append(ops, pathOp)
	}
	return ops, nil
}

func newPatchOperation(i int, op PatchOp, rawPath string, value json.RawMessage, schema Schema) (PatchOperation, *patchError) {
	path, err := parsePatchPath(rawPath, schema)
	if err != nil {
		return PatchOperation{}, patchErrorf(ScimTypeInvalidPath, "operation %d: %v", i, err)
	}
	// https://www.rfc-editor.org/rfc/rfc7643#section-3.1: id and meta are
	// readOnly. schemas is not: RFC 7644 section 3.5.2 lets PATCH change it.
	if path.Schema == "" && (strings.EqualFold(path.Attribute, "id") || strings.EqualFold(path.Attribute, "meta")) {
		return PatchOperation{}, patchErrorf(ScimTypeMutability, "operation %d: %s is read-only", i, path.Attribute)
	}

	// An attribute set to null inside a value object is unassigned
	// (RFC 7643 section 2.5), which is what remove does.
	if op != PatchOpRemove && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		op, value = PatchOpRemove, nil
	}
	// https://www.rfc-editor.org/rfc/rfc7644#section-3.5.2.2
	if op == PatchOpRemove && isRequiredTarget(path) {
		return PatchOperation{}, patchErrorf(ScimTypeMutability, "operation %d: %s is required", i, path.Attribute)
	}
	if op != PatchOpRemove {
		switch {
		case isBooleanTarget(path):
			value = coerceBoolean(value)
		case path.Schema == "" && path.SubAttribute == "":
			value = coerceNestedPrimary(value)
		}
	}
	return PatchOperation{Op: op, Path: path, Value: value}, nil
}

// isRequiredTarget reports userName, the one required attribute of the core
// User schema.
func isRequiredTarget(path *PatchPath) bool {
	return path.Schema == "" && path.Filter == nil && path.SubAttribute == "" &&
		strings.EqualFold(path.Attribute, "userName")
}

// isBooleanTarget reports the boolean attributes of the core User schema:
// active, and primary of the multi-valued attributes.
func isBooleanTarget(path *PatchPath) bool {
	if path.Schema != "" {
		return false
	}
	if path.SubAttribute != "" {
		return strings.EqualFold(path.SubAttribute, "primary")
	}
	return path.Filter == nil && strings.EqualFold(path.Attribute, "active")
}

// coerceBoolean turns the strings "True" and "False" into JSON booleans.
// Entra ID sends them without aadOptscim062020, and the flag is ignored by
// provision on demand, so providers would otherwise see both forms.
func coerceBoolean(value json.RawMessage) json.RawMessage {
	var s string
	if json.Unmarshal(value, &s) != nil {
		return value
	}
	switch strings.ToLower(s) {
	case "true":
		return json.RawMessage("true")
	case "false":
		return json.RawMessage("false")
	}
	return value
}

// coerceNestedPrimary applies coerceBoolean to the primary sub-attribute
// inside a value, as in {"path":"roles","value":[{"primary":"True"}]}. The
// value is only rewritten when something was coerced.
func coerceNestedPrimary(value json.RawMessage) json.RawMessage {
	var items []map[string]json.RawMessage
	single := false
	if json.Unmarshal(value, &items) != nil {
		var item map[string]json.RawMessage
		if json.Unmarshal(value, &item) != nil {
			return value
		}
		items, single = []map[string]json.RawMessage{item}, true
	}

	changed := false
	for _, item := range items {
		for k, v := range item {
			if !strings.EqualFold(k, "primary") {
				continue
			}
			if coerced := coerceBoolean(v); !bytes.Equal(coerced, v) {
				item[k] = coerced
				changed = true
			}
		}
	}
	if !changed {
		return value
	}

	var out any = items
	if single {
		out = items[0]
	}
	coerced, err := json.Marshal(out)
	if err != nil {
		return value
	}
	return coerced
}

type objectMember struct {
	key   string
	value json.RawMessage
}

// objectMembers returns the members of a JSON object in document order, so
// that "name" followed by "name.givenName" is applied in that order.
func objectMembers(raw json.RawMessage) ([]objectMember, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("not an object")
	}
	var members []objectMember
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		members = append(members, objectMember{key: tok.(string), value: value})
	}
	return members, nil
}

// isSchemaURN reports whether s names a schema rather than an attribute in
// one: the resource's own schema, or a URN whose second to last segment is a
// version, like "urn:ietf:params:scim:schemas:extension:enterprise:2.0:User".
func isSchemaURN(s string, schema Schema) bool {
	if strings.EqualFold(s, string(schema)) {
		return true
	}
	if len(s) < 4 || !strings.EqualFold(s[:4], "urn:") || strings.ContainsRune(s, '[') {
		return false
	}
	segments := strings.Split(s, ":")
	if len(segments) < 3 {
		return false
	}
	version := segments[len(segments)-2]
	return version != "" && strings.Trim(version, "0123456789.") == ""
}

func parsePatchPath(raw string, schema Schema) (*PatchPath, error) {
	path := &PatchPath{}
	rest := raw

	// A schema URN contains dots ("2.0") and colons, so it is split off at
	// the last colon before any value filter.
	if len(rest) >= 4 && strings.EqualFold(rest[:4], "urn:") {
		if isSchemaURN(rest, schema) {
			return nil, fmt.Errorf("path %q names a schema, not an attribute", raw)
		}
		head := rest
		if b := strings.IndexByte(rest, '['); b >= 0 {
			head = rest[:b]
		}
		c := strings.LastIndexByte(head, ':')
		if !strings.EqualFold(rest[:c], string(schema)) {
			path.Schema = Schema(rest[:c])
		}
		rest = rest[c+1:]
	}

	if b := strings.IndexByte(rest, '['); b >= 0 {
		end, err := closingBracket(rest, b)
		if err != nil {
			return nil, fmt.Errorf("path %q: %w", raw, err)
		}
		tokens, err := tokenize(rest[b+1 : end])
		if err != nil {
			return nil, fmt.Errorf("path %q: %w", raw, err)
		}
		filter, err := parse(tokens)
		if err != nil {
			return nil, fmt.Errorf("path %q: %w", raw, err)
		}
		path.Attribute = rest[:b]
		path.Filter = &filter

		switch after := rest[end+1:]; {
		case after == "":
		case after[0] == '.':
			path.SubAttribute = after[1:]
		default:
			return nil, fmt.Errorf("path %q: unexpected %q after ]", raw, after)
		}
	} else {
		path.Attribute, path.SubAttribute, _ = strings.Cut(rest, ".")
		if strings.HasSuffix(rest, ".") {
			return nil, fmt.Errorf("path %q: missing sub-attribute after the dot", raw)
		}
	}

	if !isAttrName(path.Attribute) {
		return nil, fmt.Errorf("path %q: invalid attribute name %q", raw, path.Attribute)
	}
	if path.SubAttribute != "" && !isAttrName(path.SubAttribute) {
		return nil, fmt.Errorf("path %q: invalid sub-attribute name %q", raw, path.SubAttribute)
	}
	return path, nil
}

// closingBracket returns the index of the "]" matching the "[" at open,
// skipping brackets inside string literals of the filter.
func closingBracket(s string, open int) (int, error) {
	inString := false
	for i := open + 1; i < len(s); i++ {
		switch c := s[i]; {
		case inString && c == '\\':
			i++
		case c == '"':
			inString = !inString
		case !inString && c == ']':
			return i, nil
		}
	}
	return 0, fmt.Errorf("missing ]")
}

// https://www.rfc-editor.org/rfc/rfc7644#section-3.4.2.2:
// ATTRNAME = ALPHA *(nameChar), nameChar = "-" / "_" / DIGIT / ALPHA
func isAttrName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if i == 0 && !alpha {
			return false
		}
		digit := c >= '0' && c <= '9'
		if !alpha && !digit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func containsSchema(schemas []Schema, want Schema) bool {
	for _, s := range schemas {
		if strings.EqualFold(string(s), string(want)) {
			return true
		}
	}
	return false
}
